package engine

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/txehq/OpenClash/office/internal/backend"
	"github.com/txehq/OpenClash/office/internal/numbering"
)

const (
	gateLimit = 10 * time.Second // for one call that opens or closes
	gateEvery = time.Second      // between two tries to close
)

// errNewer: something newer was decided, so what was being done does not count any more.
var errNewer = errors.New("something newer was decided")

// gate is the switch of one engineer, with three positions: open, portal only, blocked. Closing
// is going down to one of the last two, and never goes up. It knows nothing of states, operations or other parts, but
// that nothing opens while nobody knows which office allow-list is in force.
//
// Every decision to close or open gives it a new epoch. Whoever wants to open must name the
// epoch they started from, and the router's part asks again in its own lock whether that
// decision is still the last one. So work that was overtaken cannot open the gate, however late
// its call takes effect. Its lock is never held during a call.
//
// Closing is a decision, not a call: close returns at once, and one goroutine repeats the call
// until it has worked or a newer decision is to open. There is never a second call that closes.
// One that hangs serves each later decision for the same position as well, when it takes effect at
// last. After one for a lower position it must change nothing: it might go up by then.
type gate struct {
	e *Engine
	a numbering.Alloc

	mu      sync.Mutex
	epoch   int
	want    backend.Access // the last decision
	closing bool           // the goroutine that closes is there
	stop    func()         // cancels its call
	done    bool           // the router has it
	err     error          // why it does not have it yet
	void    bool           // the engineer is gone, and the slot may be someone else's
	changed chan struct{}  // closed at the next change of the above
}

func (g *gate) now() (epoch int, shut bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.epoch, g.want != backend.Open
}

// decide starts a new epoch. The caller holds mu.
func (g *gate) decide(want backend.Access) int {
	g.epoch++
	g.want, g.done, g.err = want, false, nil
	if g.stop != nil {
		g.stop() // it asks again at once
	}
	g.tell()
	return g.epoch
}

func (g *gate) tell() {
	if g.changed != nil {
		close(g.changed)
		g.changed = nil
	}
}

// next is closed when something changes. The caller holds mu.
func (g *gate) next() chan struct{} {
	if g.changed == nil {
		g.changed = make(chan struct{})
	}
	return g.changed
}

// close decides that no more than to passes from now on, whatever else is going on. Where less was
// allowed already, it stays so.
func (g *gate) close(to backend.Access) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.closeNow(to)
}

// closeNow is close for a caller that holds mu.
func (g *gate) closeNow(to backend.Access) int {
	epoch := g.decide(min(to, g.want))
	if g.void || g.closing {
		return epoch
	}
	g.closing = true
	g.e.wg.Add(1)
	go func() { defer g.e.wg.Done(); g.keepClosing() }()
	return epoch
}

// closeFrom is close for someone who watches since epoch. It does nothing after a newer decision.
func (g *gate) closeFrom(epoch int) (int, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.epoch != epoch || g.want != backend.Open {
		return epoch, false
	}
	return g.closeNow(backend.PortalOnly), true
}

// end is for an engineer who was deleted: a call that is still on its way changes nothing, and
// none follows.
func (g *gate) end() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.void = true
	g.decide(backend.Blocked)
}

func (g *gate) keepClosing() {
	for {
		g.mu.Lock()
		epoch, to := g.epoch, g.want
		if to == backend.Open || g.void || g.done {
			g.closing = false
			g.mu.Unlock()
			return
		}
		newer := g.next()
		ctx, cancel := context.WithCancel(context.WithoutCancel(g.e.ctx)) // also while the daemon stops
		g.stop = cancel
		g.mu.Unlock()
		// the last call for someone who had the slot before may still hang
		turn := g.e.turn("close", g.a.Instance)
		select {
		case turn <- struct{}{}:
		default:
			select {
			case turn <- struct{}{}:
			case <-newer:
				cancel()
				continue
			case <-g.e.ctx.Done():
				cancel()
				g.leave()
				return
			}
		}
		err := g.set(ctx, to, func() bool {
			g.mu.Lock()
			defer g.mu.Unlock()
			return g.want == to && !g.void
		})
		<-turn
		cancel()
		g.mu.Lock()
		if g.epoch != epoch { // it may have been opened since, so this says nothing
			g.mu.Unlock()
			continue
		}
		g.done, g.err = err == nil, err
		g.tell()
		changed := g.next()
		g.mu.Unlock()
		if err == nil {
			continue
		}
		g.e.Logger.Error("a network could not be closed", "slot", g.a.Slot, "error", g.e.scrub(err.Error()))
		if g.e.rest(changed, min(gateEvery, g.e.RetryEvery)); g.e.ctx.Err() != nil {
			g.leave()
			return
		}
	}
}

// leave is for the closing goroutine when the daemon stops.
func (g *gate) leave() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.closing = false
}

func (g *gate) set(ctx context.Context, access backend.Access, current func() bool) error {
	ctx, cancel := context.WithTimeout(ctx, min(gateLimit, g.e.StepTimeout))
	defer cancel()
	return g.e.Backends.Gate.Set(ctx, g.a, access, current)
}

// closeAt closes for someone who started from epoch, and waits for the result of a try. It
// returns the epoch to go on from. When closing fails it goes on being tried. A call that hangs
// counts as failed after the time for two: one that had begun before, and its own.
func (g *gate) closeAt(ctx context.Context, epoch int, to backend.Access) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*min(gateLimit, g.e.StepTimeout))
	defer cancel()
	g.mu.Lock()
	if g.epoch == epoch && g.want > to {
		epoch = g.closeNow(to)
	}
	g.mu.Unlock()
	for {
		g.mu.Lock()
		now, done, err, changed := g.epoch, g.done, g.err, g.next()
		g.mu.Unlock()
		switch {
		case now != epoch:
			return epoch, errNewer
		case done || err != nil:
			return epoch, err
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return epoch, context.Cause(ctx)
		}
	}
}

// renewAt carries out the last decision to close once more, for someone who started from epoch:
// the network was created anew, and a new one is blocked.
func (g *gate) renewAt(ctx context.Context, epoch int) (int, error) {
	g.mu.Lock()
	if g.epoch == epoch && g.want != backend.Open {
		epoch = g.closeNow(g.want)
	}
	g.mu.Unlock()
	return g.closeAt(ctx, epoch, backend.PortalOnly)
}

// openAt opens for someone who started from epoch, unless something newer was decided. It returns
// backend.ErrStale when only the office allow-list stood in the way.
func (g *gate) openAt(ctx context.Context, epoch int) (int, error) {
	g.mu.Lock()
	if g.epoch != epoch {
		g.mu.Unlock()
		return epoch, errNewer
	}
	epoch = g.decide(backend.Open)
	g.mu.Unlock()
	err := g.set(ctx, backend.Open, func() bool {
		now, _ := g.now()
		return now == epoch && g.e.access.inForce()
	})
	if now, _ := g.now(); now != epoch && errors.Is(err, backend.ErrStale) {
		err = errNewer
	}
	return epoch, err
}
