package engine

import (
	"cmp"
	"context"
	"errors"
	"math"
	"sync"
	"time"

	"github.com/txehq/OpenClash/office/internal/backend"
	"github.com/txehq/OpenClash/office/internal/officelog"
	"github.com/txehq/OpenClash/office/internal/store"
)

// Something outside can change an engineer's gate or network after the daemon has set them: a restart
// of the network, or somebody who flushes a firewall table. So every worker looks at them from time to
// time, whatever the state of its engineer is, and a guard beside it at the gate alone. Each looks at
// its own engineer only, and a read that hangs holds up nobody else.
//
//   - More access than was decided: it is closed at once.
//   - Less, or a part is missing: it is made again, for this engineer only. The core's process is not
//     touched when it is as it was checked.
//   - No answer says nothing, so a look is repeated unreadAfter times before it counts.
//
// A repair that fails or does not last is tried again after a pause, never at once.

// unreadAfter is how many looks in a row may get no answer. The next ones come after sureAfter.
const unreadAfter = 3

// The looks are spread over the time between two of them, and only readsAtOnce are made at the same time.
// One that takes longer than readFor does not count any more, so those that hang keep nobody else out.
const (
	readsAtOnce = 16
	readFor     = time.Second
)

const (
	outsideClosed   = "closed_after_outside_change"
	outsideRepaired = "repaired_after_outside_change"
	outsideUnread   = "network_unreadable"

	netChanged = "something outside changed this network"
	netUnread  = "the network cannot be read"
)

// reading makes a look when there is a place for it. Waiting for one is no answer that is missing.
func (e *Engine) reading(ctx context.Context, look func()) {
	select {
	case e.reads <- struct{}{}:
	case <-ctx.Done():
		return
	}
	free := sync.OnceFunc(func() { <-e.reads })
	defer free()
	defer time.AfterFunc(readFor, free).Stop()
	look()
}

// share is which part of a time the engineer waits, so that not all look at once: neighbouring slots are
// far apart, and any number of them is spread evenly.
func share(of time.Duration, slot int, plus float64) time.Duration {
	_, part := math.Modf(float64(slot)*0.618034 + plus)
	return time.Duration(part * float64(of))
}

// soon is the pause before a look that got no answer is repeated.
func (w *worker) soon() time.Duration {
	return min(sureAfter+share(sureAfter, w.gate.a.Slot, 0), w.e.CheckEvery)
}

// guard closes again what something outside has opened. It runs beside the worker, which can be busy
// for long with something that hangs.
func (w *worker) guard() {
	e := w.e
	said, unread, pause := "", 0, share(e.CheckEvery, w.gate.a.Slot, 0.5)
	for {
		select {
		case <-time.After(pause):
		case <-w.ended:
			return
		case <-e.ctx.Done():
			return
		}
		pause = e.CheckEvery
		p := eng(e, w.id)
		epoch, want, done := w.gate.last()
		if p == nil || p.Alloc.Reserved || want == backend.Open || !done { // or it is being closed anyway
			continue
		}
		var access backend.Access
		var err error
		e.reading(e.ctx, func() { access, err = e.accessOf(e.ctx, p) })
		if now, _ := w.gate.now(); now != epoch || e.ctx.Err() != nil {
			continue
		}
		why := netChanged
		if err != nil {
			if unread++; unread < unreadAfter {
				pause = w.soon()
				continue
			}
			why = netUnread
		}
		unread = 0
		if err == nil && access > want {
			e.access.lost()
		}
		if err == nil && access <= want {
			said = ""
			w.setOutside(0, "")
			continue
		}
		if err = w.gate.again(e.ctx, epoch); errors.Is(err, errNewer) || e.ctx.Err() != nil {
			continue
		}
		if why == netUnread { // the worker says that
			if err == nil {
				why = ""
			}
			w.setOutside(0, why)
			continue
		}
		w.told(0, &said, p, outsideClosed, why, err)
	}
}

// lookOutside is the worker's part: less than was decided, and an open network nobody can read.
func (w *worker) lookOutside(ctx context.Context, p *store.Engineer) {
	e := w.e
	// from the end on: a repair can take long, and jobs must have room between two of them
	pause := e.CheckEvery
	defer func() { w.look = time.Now().Add(pause) }()
	epoch, want, done := w.gate.last()
	open := want == backend.Open
	// under numbers that are only reserved there is nothing of ours, and until an open network was
	// compared with what is stored, serve does that
	if epoch != w.at || p.Alloc.Reserved || !open && !done || open && w.calm != w.at {
		return
	}
	access, complete, accessErr, netErr := w.readNet(ctx, p)
	if now, _ := w.gate.now(); now != w.at || context.Cause(ctx) != nil {
		return // something newer was decided meanwhile
	}
	less := accessErr == nil && access < want || netErr == nil && !complete
	err := errors.Join(accessErr, netErr)
	kept := open || p.State == store.Stopped || p.State == store.Suspended // or there need not be a network
	if less && kept {
		e.access.lost()
	}
	switch {
	case less && open:
		w.unread = 0
		_ = w.fault(ctx, netChanged, errors.New("the network is not as it was made"))
		w.torn = true
		if w.intact(ctx, p) { // or the worker begins at the beginning
			_ = w.repair(ctx, p)
		} else {
			w.torn, w.tried = false, -1 // at once
		}
	case less && kept && p.State != store.Online:
		w.unread = 0
		err := w.mend(ctx, p)
		if context.Cause(ctx) == nil && !errors.Is(err, errNewer) {
			w.told(1, &w.said, p, outsideRepaired, netChanged, err)
		}
	case less: // the next try, or the operation that goes on, does it
	case err != nil:
		if w.unread++; w.unread < unreadAfter {
			pause = w.soon()
			return
		}
		if open {
			w.unread = 0
			_ = w.fault(ctx, netUnread, err)
			w.torn = true
			w.tell(&w.said, p, outsideClosed, nil)
		} else {
			w.told(1, &w.said, p, outsideUnread, netUnread, err)
		}
	default:
		w.unread, w.said = 0, ""
		w.setOutside(1, "")
	}
}

func (w *worker) readNet(ctx context.Context, p *store.Engineer) (access backend.Access, complete bool, accessErr, netErr error) {
	var both sync.WaitGroup
	both.Go(func() { w.e.reading(ctx, func() { access, accessErr = w.e.accessOf(ctx, p) }) })
	both.Go(func() { w.e.reading(ctx, func() { complete, netErr = w.e.complete(ctx, p) }) })
	both.Wait()
	return access, complete, accessErr, netErr
}

func (e *Engine) complete(ctx context.Context, p *store.Engineer) (bool, error) {
	return look(e, ctx, readLimit, "Network", p.Alloc.Instance, e.Backends.Network.Inspect, p.Alloc)
}

// mend makes the network complete again, and gives who is cut off the access they should have.
func (w *worker) mend(ctx context.Context, p *store.Engineer) error {
	calm := w.calm == w.at
	err := w.network(ctx, p, true)
	if err == nil && calm {
		w.calm = w.at
	}
	return err
}

// repair brings back the network of someone online while their core goes on running. The gate is
// closed: an incomplete network may lead anywhere. The caller has made sure that the core is intact.
func (w *worker) repair(ctx context.Context, p *store.Engineer) error {
	_, err := w.shut(ctx)
	if err == nil {
		err = w.mend(ctx, p)
	}
	if err == nil {
		err = w.open(ctx, p)
	}
	if err != nil {
		err = w.fault(ctx, netChanged+", and it could not be repaired", err)
		if w.torn = true; context.Cause(ctx) == nil && !errors.Is(err, errNewer) {
			w.tell(&w.said, p, outsideRepaired, err)
		}
		return err
	}
	w.torn = false
	w.setFault("")
	w.rested()
	w.tell(&w.said, p, outsideRepaired, nil)
	return nil
}

// intact says that the core is the one that was checked, with the profile and the rules it had then.
func (w *worker) intact(ctx context.Context, p *store.Engineer) bool {
	if w.core == "" || w.conf == "" {
		return false
	}
	run, err := w.alive(ctx, p, w.core)
	return err == nil && run.Config == w.conf && w.inForce(ctx, p) == nil
}

// told is tell for who is cut off: the page shows it for as long as it lasts.
func (w *worker) told(part int, said *string, p *store.Engineer, action, why string, err error) {
	if w.tell(said, p, action, err); err == nil {
		why = ""
	}
	w.setOutside(part, why)
}

// tell logs what was found and done. In the 90-day log it is one entry for each result, until a look
// finds everything in order again.
func (w *worker) tell(said *string, p *store.Engineer, action string, err error) {
	result, text := store.Done, ""
	if err != nil {
		result, text = store.Failed, w.e.scrub(err.Error())
	}
	w.e.Logger.Warn("a network was not as it was decided", "engineer", w.id, "action", action, "result", result, "error", text)
	if now := action + " " + result; *said != now {
		*said = now
		w.e.record(officelog.Entry{Who: p.Name, WhoID: p.ID, By: "system", Action: action, Result: result})
	}
}

// setOutside keeps what guard (0) and the worker (1) could not put right for someone who is cut off.
// It is not stored: the next look finds it again.
func (w *worker) setOutside(part int, text string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.outside[part] = text
}

// Outside says what is wrong with the network of someone who is cut off, or "".
func (e *Engine) Outside(id string) string {
	w := e.worker(id)
	if w == nil {
		return ""
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return cmp.Or(w.outside[0], w.outside[1])
}
