package engine

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/txehq/OpenClash/office/internal/backend"
	"github.com/txehq/OpenClash/office/internal/officelog"
	"github.com/txehq/OpenClash/office/internal/store"
)

// Something outside can change an engineer's gate or network after the daemon has set them: a restart
// of the network, or somebody who flushes a firewall table. So every worker looks at them from time to
// time, whatever the state of its engineer is. Each looks at its own only, and a read that hangs holds
// up nobody else.
//
//   - More access than was decided: it is closed at once.
//   - Less, or a part is missing: it is made again, for this engineer only. The core's process is not
//     touched when it is as it was checked.
//   - No answer says nothing, so a look is repeated unreadAfter times before it counts.
//
// A repair that fails or does not last is tried again after a pause, never at once.

// unreadAfter is how many looks in a row may get no answer. The next ones come after sureAfter.
const unreadAfter = 3

const (
	outsideClosed   = "closed_after_outside_change"
	outsideRepaired = "repaired_after_outside_change"

	netChanged = "something outside changed this network"
	netUnread  = "the network cannot be read"
)

// settled is the last decision, when it is the one of epoch and the router has it.
func (g *gate) settled(epoch int) (want backend.Access, ok bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.want, g.epoch == epoch && (g.want == backend.Open || g.done)
}

func (w *worker) lookOutside(ctx context.Context, p *store.Engineer) {
	e := w.e
	w.look = time.Now().Add(e.CheckEvery)
	want, ok := w.gate.settled(w.at)
	// under numbers that are only reserved there is nothing of ours, and until an open network was
	// compared with what is stored, serve does that
	if !ok || p.Alloc.Reserved || want == backend.Open && w.calm != w.at {
		return
	}
	access, complete, accessErr, netErr := w.readNet(ctx, p)
	if _, ok := w.gate.settled(w.at); !ok || context.Cause(ctx) != nil {
		return // something newer was decided meanwhile
	}
	keeps := p.State == store.Online || p.State == store.Stopped || p.State == store.Suspended
	less := accessErr == nil && access < want || netErr == nil && !complete
	switch {
	case accessErr == nil && access > want:
		w.unread = 0
		w.closeAgain(ctx, p, netChanged)
	case less && want == backend.Open:
		w.unread = 0
		w.setFault(netChanged)
		_ = w.repair(ctx, p)
	case less && keeps && p.State != store.Online: // for who is online and closed the next try does it
		w.unread = 0
		err := w.mend(ctx, p)
		if context.Cause(ctx) == nil && !errors.Is(err, errNewer) {
			w.told(p, outsideRepaired, netChanged, err)
		}
	case less: // the next try, or the operation that goes on, does it
	case errors.Join(accessErr, netErr) != nil:
		if w.unread++; w.unread < unreadAfter {
			w.look = time.Now().Add(min(sureAfter, e.CheckEvery))
			return
		}
		if err := errors.Join(accessErr, netErr); want == backend.Open {
			w.torn = true
			_ = w.fault(ctx, netUnread, err)
			w.tell(p, outsideClosed, err)
		} else if accessErr != nil {
			w.closeAgain(ctx, p, netUnread)
		}
	default:
		w.unread, w.said = 0, ""
		w.setOutside("")
	}
}

func (w *worker) readNet(ctx context.Context, p *store.Engineer) (access backend.Access, complete bool, accessErr, netErr error) {
	var both sync.WaitGroup
	both.Go(func() { access, accessErr = w.e.accessOf(ctx, p) })
	both.Go(func() {
		complete, netErr = look(w.e, ctx, readLimit, "Network", p.Alloc.Instance, w.e.Backends.Network.Inspect, p.Alloc)
	})
	both.Wait()
	return access, complete, accessErr, netErr
}

// closeAgain carries out the last decision to close once more.
func (w *worker) closeAgain(ctx context.Context, p *store.Engineer, why string) {
	calm := w.calm == w.at
	var err error
	if w.at, err = w.gate.renewAt(ctx, w.at); errors.Is(err, errNewer) || context.Cause(ctx) != nil {
		return
	}
	if err == nil && calm { // or the worker cuts off by every means
		w.calm = w.at
	}
	w.told(p, outsideClosed, why, err)
}

// mend makes the network complete again, and gives who is cut off the access they should have.
func (w *worker) mend(ctx context.Context, p *store.Engineer) error {
	calm := w.calm == w.at
	err := w.network(ctx, p)
	if err == nil {
		var complete bool
		if complete, err = look(w.e, ctx, readLimit, "Network", p.Alloc.Instance, w.e.Backends.Network.Inspect, p.Alloc); err == nil && !complete {
			err = refuse(http.StatusInternalServerError, "failed", "the network is not complete after it was made again")
		}
	}
	if err == nil {
		w.e.access.lost() // it may have gone with the table
		if calm {
			w.calm = w.at
		}
	}
	return err
}

// repair brings back the network of someone online while their core goes on running. The gate is closed
// meanwhile: an incomplete network may lead anywhere.
func (w *worker) repair(ctx context.Context, p *store.Engineer) error {
	w.torn = true
	_, err := w.shut(ctx)
	if err == nil {
		err = w.mend(ctx, p)
	}
	if err == nil {
		err = w.open(ctx, p)
	}
	if err != nil {
		if err = w.fault(ctx, netChanged+", and it could not be repaired", err); context.Cause(ctx) == nil && !errors.Is(err, errNewer) {
			w.tell(p, outsideRepaired, err)
		}
		return err
	}
	w.torn = false
	w.setFault("")
	w.rested()
	w.tell(p, outsideRepaired, nil)
	return nil
}

// intact says that the core is the one that was checked, with what it had loaded then.
func (w *worker) intact(ctx context.Context, p *store.Engineer) bool {
	if w.core == "" {
		return false
	}
	run, err := w.alive(ctx, p, w.core)
	return err == nil && run.Config == w.conf
}

// told is tell for who is cut off: the page shows it for as long as it lasts.
func (w *worker) told(p *store.Engineer, action, why string, err error) {
	if w.tell(p, action, err); err != nil {
		w.setOutside(why)
	} else {
		w.setOutside("")
	}
}

// tell logs what was found and done. In the 90-day log it is one entry for each result, until a look
// finds everything in order again.
func (w *worker) tell(p *store.Engineer, action string, err error) {
	result, text := store.Done, ""
	if err != nil {
		result, text = store.Failed, w.e.scrub(err.Error())
	}
	w.e.Logger.Warn(netChanged, "engineer", w.id, "action", action, "result", result, "error", text)
	if now := action + " " + result; w.said != now {
		w.said = now
		w.e.record(officelog.Entry{Who: p.Name, WhoID: p.ID, By: "system", Action: action, Result: result})
	}
}

// setOutside is what the page says of someone who is cut off.
func (w *worker) setOutside(text string) {
	write := func() error {
		if p := eng(w.e, w.id); p == nil || p.Outside == text {
			return nil
		}
		return w.change(func(p *store.Engineer) { p.Outside = text })
	}
	if err := write(); err != nil || w.owed != nil {
		w.owe(write, err)
	}
}
