package engine

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/txehq/OpenClash/office/internal/backend"
	"github.com/txehq/OpenClash/office/internal/numbering"
	"github.com/txehq/OpenClash/office/internal/rules"
	"github.com/txehq/OpenClash/office/internal/secret"
	"github.com/txehq/OpenClash/office/internal/store"
)

var errDown = refuse(http.StatusConflict, "instance_down", "the instance has stopped or was started again")

// worker is the only one that touches an engineer's instance, network, Wi-Fi password and rules,
// and the only one that opens their gate. It compares what is wanted, which is the stored
// state, with what is there, and takes one step at a time. Others change what is wanted and wake
// it, or give it a job. They never wait for it with a lock.
//
// What it does next is decided in turn, from nothing but the store and the few fields below. A
// start of the daemon, a failure, and a step that was cut off all end there: look again.
type worker struct {
	e      *Engine
	id     string
	gate   *gate
	wake   chan struct{}
	ended  chan struct{} // closed when the engineer is gone
	looked func()        // tells Start that it is known whether the engineer may stay open

	mu      sync.Mutex
	cancel  context.CancelCauseFunc // of what is being done; nil while it waits
	jobs    []*job
	gone    bool
	outside [2]string // see setOutside

	// only its own goroutine uses these
	at     int          // the gate's epoch when the turn began, or that of its own last decision
	calm   int          // the epoch in which everything was as wanted
	tried  int          // the epoch in which that failed
	due    time.Time    // when to try again, if nothing newer comes
	made   bool         // the network is known to exist
	core   string       // the process that was started, and then checked
	conf   string       // what it had loaded when it was last found good
	next   time.Time    // when to look at the core again
	doubt  bool         // it did not answer the last time
	look   time.Time    // when to look at the gate and the network again
	unread int          // looks at them in a row that got no answer
	torn   bool         // only they have to be repaired, and not the core
	said   string       // what the log has of that
	wifi   time.Time    // when to try again to give the controller a new password
	found  string       // the operation the last process left running
	mine   string       // the operation and attempt this process has begun
	link   secret.Text  // the new subscription link of the operation that runs
	owed   func() error // a write that the disk did not take
}

// job is something to do for an engineer that is no operation of their own.
type job struct {
	do    func(context.Context, *worker, *store.Engineer) (string, error)
	whole bool // it brings everything into order itself
	begun bool
	done  chan result
}

type result struct {
	msg string
	err error
}

const skipped = "skipped: stopped, suspended, deleted or changed meanwhile"

func (e *Engine) addWorker(p *store.Engineer) *worker {
	w := &worker{e: e, id: p.ID, gate: &gate{e: e, a: p.Alloc, want: backend.Open}, wake: make(chan struct{}, 1), ended: make(chan struct{}), looked: func() {}, calm: -1, tried: -1, look: time.Now().Add(share(e.CheckEvery, p.Alloc.Slot, 0))}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.workers[p.ID] = w
	return w
}

func (e *Engine) worker(id string) *worker {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.workers[id]
}

func (w *worker) start() {
	w.e.wg.Go(w.guard)
	w.e.wg.Add(1)
	go func() {
		defer w.e.wg.Done()
		for w.e.ctx.Err() == nil {
			pause, gone := w.turn()
			if gone {
				return
			}
			if pause != 0 {
				w.e.rest(w.wake, pause)
			}
		}
	}()
}

// again makes the worker look again. What it is doing is cancelled when stop is set.
func (w *worker) again(stop bool) {
	w.mu.Lock()
	if stop && w.cancel != nil {
		w.cancel(errNewer)
	}
	w.mu.Unlock()
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

// shutTo is what an engineer may reach while they have no internet. Who was suspended or deleted,
// or was never set up, doesn't reach the portal either.
func shutTo(p *store.Engineer) backend.Access {
	if p != nil && (p.State == store.Online || p.State == store.Stopped) {
		return backend.PortalOnly
	}
	return backend.Blocked
}

// redo cuts the engineer off at once and makes the worker begin anew.
func (w *worker) redo() {
	w.gate.close(shutTo(eng(w.e, w.id)))
	w.again(true)
}

// turn does one thing and says how long to wait before the next; negative is until it is woken.
func (w *worker) turn() (pause time.Duration, gone bool) {
	e := w.e
	ctx, cancel := context.WithCancelCause(e.ctx)
	defer cancel(nil)
	w.mu.Lock()
	w.cancel = cancel
	w.mu.Unlock()
	defer func() { w.mu.Lock(); w.cancel = nil; w.mu.Unlock() }()

	// The epoch first and the store after it: whatever is decided after this line closes the gate
	// or cancels ctx, and whatever was decided before it is in the store.
	w.at, _ = w.gate.now()
	if w.owed != nil {
		if err := w.owed(); err != nil && !errors.Is(err, errGone) {
			// nothing else is done until the disk works, but the network is watched
			if p := eng(e, w.id); p != nil && time.Until(w.look) <= 0 {
				w.lookOutside(ctx, p)
			}
			if _, shut := w.gate.now(); shut || w.core == "" {
				return e.RetryEvery, false
			}
			if p := eng(e, w.id); p != nil && time.Until(w.next) <= 0 {
				w.watch(ctx, p)
			}
			return min(e.RetryEvery, max(time.Until(w.next), 1)), false
		}
		w.owed = nil
	}
	s := e.Store.Get()
	p := s.Engineers[w.id]
	if p == nil {
		w.leave()
		return 0, true
	}
	if p.Keeping != "" && p.State != store.Deleting && w.settleLink(ctx, p) == nil {
		return 0, false
	}
	var op *store.Op
	if list := running(s, w.id); len(list) > 0 {
		op = list[0]
	}
	// before anything that could keep it waiting: many jobs, or a core that fails again and again.
	if time.Until(w.look) <= 0 && (op == nil || kinds[op.Kind].light || kinds[op.Kind].gentle) {
		w.lookOutside(ctx, p)
		return 0, false
	}
	w.mu.Lock()
	var j *job
	if len(w.jobs) > 0 {
		j = w.jobs[0]
	}
	w.mu.Unlock()
	late := time.Duration(0) // until the next try
	if w.tried == w.at {
		late = time.Until(w.due)
	}
	_, shut := w.gate.now()
	// a reload begins with an engineer for whom all is well, or who is cut off anyway
	first := op == nil || kinds[op.Kind].light || kinds[op.Kind].gentle && !shut
	if w.calm != w.at && late <= 0 && first && (j == nil || !j.whole || !shut) {
		if err := w.upkeep(ctx, p); err == nil {
			w.rested()
		} else if context.Cause(ctx) == nil && !errors.Is(err, errNewer) {
			w.later()
		}
		if op == nil && j == nil || context.Cause(ctx) != nil {
			return 0, false
		}
		// one try is enough before what was asked for
		if p = eng(e, w.id); p == nil {
			return 0, false
		}
	}
	// before the next job, so that many of them cannot keep it waiting
	watched := w.calm == w.at && p.State == store.Online
	if watched && time.Until(w.next) <= 0 && (op == nil || kinds[op.Kind].light || kinds[op.Kind].gentle) {
		w.watch(ctx, p)
		return 0, false
	}
	switch {
	case op != nil:
		return w.run(ctx, op), false
	case j != nil:
		w.runJob(ctx, j, p)
		return 0, false
	}
	pause = max(late, 1)
	switch {
	case watched:
		pause = max(time.Until(w.next), 1)
	case w.calm == w.at:
		pause = -1
	}
	if p.WiFiPending && (p.State == store.Online || p.State == store.Stopped) {
		if time.Until(w.wifi) <= 0 {
			w.lateWiFi(ctx, p)
			return 0, false
		}
		if wait := max(time.Until(w.wifi), 1); pause < 0 || wait < pause {
			pause = wait
		}
	}
	if wait := max(time.Until(w.look), 1); pause < 0 || wait < pause {
		pause = wait
	}
	return pause, false
}

// lateWiFi tries once more to give the controller a new password: until it has it, the one that was
// replaced still works. The limit is short, because nothing else is done for the engineer meanwhile.
func (w *worker) lateWiFi(ctx context.Context, p *store.Engineer) {
	w.wifi = time.Now().Add(w.e.RetryEvery)
	short, cancel := context.WithTimeout(ctx, readLimit)
	defer cancel()
	if _, err := w.attended(short, "replace_wifi"); err != nil && context.Cause(ctx) == nil {
		w.e.Logger.Warn("the Wi-Fi controller does not have the new password yet", "engineer", w.id, "error", w.e.scrub(err.Error()))
	}
}

func (w *worker) later() { w.tried, w.due = w.at, time.Now().Add(w.e.RetryEvery) }

// settle remembers that everything is as wanted.
func (w *worker) settle() {
	if w.made {
		w.rested()
	}
}

func (w *worker) rested() { w.calm, w.next, w.doubt = w.at, time.Now().Add(w.e.CheckEvery), false }

// watch looks at the core of someone who is online and for whom all was well. One that has died,
// was replaced or twice does not answer closes the gate, and the worker begins anew.
func (w *worker) watch(ctx context.Context, p *store.Engineer) {
	run, err := look(w.e, ctx, readLimit, "Inspect", p.Alloc.Instance, w.e.Backends.Instances.Inspect, p.Alloc)
	sure := err == nil && (run.Process != w.core || run.Config != w.conf)
	if sure {
		err = refuse(http.StatusConflict, "instance_down", "the instance has stopped, was started again or runs another configuration")
	} else if err == nil {
		err = w.e.healthy(ctx, readLimit, p)
	}
	switch {
	case context.Cause(ctx) != nil:
	case err == nil:
		w.rested()
	case !sure && !w.doubt:
		w.doubt, w.next = true, time.Now().Add(min(sureAfter, w.e.CheckEvery))
	default:
		_ = w.fault(ctx, "the instance does not run as it should", err)
		w.tried = -1 // at once
	}
}

// leave ends the worker of an engineer who was deleted.
func (w *worker) leave() {
	w.gate.end()
	close(w.ended)
	w.e.mu.Lock()
	delete(w.e.workers, w.id)
	w.e.mu.Unlock()
	w.mu.Lock()
	w.gone = true
	for _, j := range w.jobs {
		j.done <- result{msg: skipped}
	}
	w.jobs = nil
	w.mu.Unlock()
}

// ---- jobs ----

// ask gives the engineer's worker a job and waits for the result, but not longer than limit. A
// job that has not begun by then is taken back. One that has is cut off, and nobody knows what it
// has done: the gate closes and the worker begins anew. begun says whether anything was touched.
func (e *Engine) ask(id string, limit time.Duration, j *job) (begun bool, r result) {
	j.done = make(chan result, 1)
	w := e.worker(id)
	if w == nil {
		return false, result{msg: skipped}
	}
	w.mu.Lock()
	if w.gone {
		w.mu.Unlock()
		return false, result{msg: skipped}
	}
	w.jobs = append(w.jobs, j)
	w.mu.Unlock()
	w.again(false)
	timer := time.NewTimer(limit)
	defer timer.Stop()
	select {
	case r := <-j.done:
		return true, r
	case <-e.ctx.Done():
		return true, result{err: errShutdown}
	case <-timer.C:
	}
	w.mu.Lock()
	if !j.begun {
		w.jobs = slices.DeleteFunc(w.jobs, func(o *job) bool { return o == j })
		w.mu.Unlock()
		return false, result{err: refuse(http.StatusConflict, "busy", "another change of this engineer takes too long")}
	}
	w.mu.Unlock()
	select {
	case r := <-j.done:
		return true, r
	default:
		w.redo()
		return true, result{err: context.DeadlineExceeded}
	}
}

func (w *worker) runJob(ctx context.Context, j *job, p *store.Engineer) {
	w.mu.Lock()
	if len(w.jobs) == 0 || w.jobs[0] != j { // it was taken back
		w.mu.Unlock()
		return
	}
	j.begun, w.jobs = true, w.jobs[1:]
	w.mu.Unlock()
	msg, err := j.do(ctx, w, p)
	j.done <- result{msg, err}
}

// ---- what is wanted and what is there ----

// upkeep makes what is there what the stored state says.
func (w *worker) upkeep(ctx context.Context, p *store.Engineer) error {
	switch p.State {
	case store.Online:
		return w.serve(ctx, p)
	case store.SetupIncomplete: // no profile has passed its checks, so the core may not run either
		_, err := w.cutOff(ctx, p)
		return err
	}
	_, err := w.cutOff(ctx, p)
	if !w.made && p.State != store.Deleting && context.Cause(ctx) == nil { // a reboot removes it
		no := w.network(ctx, p, p.Opened != nil)
		w.made = no == nil
		err = errors.Join(err, no)
	}
	return err
}

var toServe = []string{"create_network", "block", "start_instance", "apply_rules", "follow", "check_exit", "open_network"}

// serve brings an online engineer back. When this process has not closed their gate yet, and
// everything is exactly as recorded, they stay untouched and only the exit is checked.
func (w *worker) serve(ctx context.Context, p *store.Engineer) error {
	if _, shut := w.gate.now(); !shut {
		why := w.e.mismatch(ctx, p)
		if err := context.Cause(ctx); err != nil {
			return err
		}
		if why == "" || why == otherConfig && reloading(w.e.Store.Get(), w.id) {
			w.made = true
			w.looked()
			w.core, w.conf = p.Opened.Process, p.Opened.Config
			if why == "" {
				return w.recheck(ctx, p)
			}
			// the last process ended in a reload: the working profile first, and then the reload again
			if err := w.restore(ctx); err == nil || context.Cause(ctx) != nil {
				return err
			}
		}
		w.e.Logger.Info("blocked until it is checked", "engineer", w.id, "reason", why)
		_, err := w.shut(ctx)
		w.looked()
		if errors.Is(err, errNewer) {
			return err
		}
	}
	if w.torn && w.intact(ctx, p) {
		return w.repair(ctx, p)
	}
	if err := context.Cause(ctx); err != nil {
		return err
	}
	w.torn = false
	_, err := w.steps(ctx, "reconcile", toServe)
	return err
}

// steps takes an online engineer through all the steps to an open network, or leaves them closed
// with a fault.
func (w *worker) steps(ctx context.Context, what string, names []string) (notes string, err error) {
	for _, name := range names {
		msg, err := w.step(ctx, name)
		if err != nil {
			if err := w.fault(ctx, what+" failed at "+name, err); errors.Is(err, errNewer) || errors.Is(err, errShutdown) {
				return "", err
			}
			return "", refuse(http.StatusInternalServerError, "failed", "%s: %s", name, w.e.explain(err, "step", name, "engineer", w.id))
		}
		if msg != "" && notes != "" {
			msg = "; " + msg
		}
		notes += msg
	}
	w.setFault("")
	w.settle()
	return notes, nil
}

// alive looks at the core and asks it twice before it says that it does not answer.
func (w *worker) alive(ctx context.Context, p *store.Engineer, core string) (run backend.Running, err error) {
	for try := range 2 {
		if try > 0 {
			select {
			case <-time.After(min(sureAfter, w.e.CheckEvery)):
			case <-ctx.Done():
				return run, context.Cause(ctx)
			}
		}
		run, err = look(w.e, ctx, readLimit, "Inspect", p.Alloc.Instance, w.e.Backends.Instances.Inspect, p.Alloc)
		if err == nil && (run.Process == "" || run.Process != core) {
			return run, errDown
		}
		if err == nil {
			err = w.e.healthy(ctx, readLimit, p)
		}
		if err == nil || context.Cause(ctx) != nil {
			return run, err
		}
	}
	return run, err
}

// attended is a step that leaves the network open, such as those of a reload. The network is open, and the step may take long or wait for its
// turn, so the core is watched meanwhile. One that is gone closes the gate at once, and the step
// has failed.
func (w *worker) attended(ctx context.Context, name string) (string, error) {
	epoch, shut := w.gate.now()
	p := eng(w.e, w.id)
	if p == nil || shut || epoch != w.at || w.core == "" {
		return w.step(ctx, name)
	}
	inner, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	closed := make(chan error, 1)
	core := w.core
	go func() {
		defer close(closed)
		for {
			select {
			case <-time.After(w.e.CheckEvery):
			case <-inner.Done():
				return
			}
			if now, _ := w.gate.now(); now != epoch { // such as for a restart
				return
			}
			_, err := w.alive(inner, p, core)
			if inner.Err() != nil {
				return
			}
			if err != nil {
				if _, did := w.gate.closeFrom(epoch); did {
					closed <- err
					cancel(err)
				}
				return
			}
		}
	}()
	msg, err := w.step(inner, name)
	cancel(nil)
	if broke := <-closed; broke != nil && context.Cause(ctx) == nil {
		if now, _ := w.gate.now(); now == epoch+1 {
			w.at = now
			return "", broke
		}
		return "", errNewer
	}
	return msg, err
}

// reload is a reload of this engineer as a part of Reload All.
func (w *worker) reload(ctx context.Context) (notes string, err error) {
	for _, name := range kinds["reload"].steps {
		msg, err := w.attended(ctx, name)
		if err != nil {
			text, err := w.back(ctx, name, w.e.explain(err, "step", name, "engineer", w.id), err)
			if err != nil {
				return "", err
			}
			return "", refuse(http.StatusInternalServerError, "failed", "%s: %s", name, text)
		}
		if msg != "" && notes != "" {
			msg = "; " + msg
		}
		notes += msg
	}
	w.setFault("")
	w.settle()
	return notes, nil
}

// restore loads the working profile again while the network is open.
func (w *worker) restore(ctx context.Context) error {
	for _, name := range []string{"restore_profile", "follow", "check_profile", "open_network"} {
		if _, err := w.attended(ctx, name); err != nil {
			w.e.Logger.Warn("the last working profile could not be loaded again", "engineer", w.id, "step", name, "error", w.e.scrub(err.Error()))
			return err
		}
	}
	return nil
}

// back is for a reload that failed at a step. The engineer keeps or gets back the last working
// profile, if possible with the network open all the time. It returns what to tell the
// administrator, or an error when something newer came.
func (w *worker) back(ctx context.Context, name, text string, why error) (string, error) {
	newer := func(err error) bool {
		return context.Cause(ctx) != nil || errors.Is(err, errNewer) || errors.Is(err, errShutdown)
	}
	p := eng(w.e, w.id)
	if newer(why) || p == nil {
		return "", errors.Join(context.Cause(ctx), errNewer)
	}
	w.e.Logger.Warn("reload failed", "engineer", w.id, "step", name, "reason", text)
	if w.link == "" { // or the profile in use is no older than before
		if err := w.change(func(p *store.Engineer) { p.Warning = "profile_refresh_failed" }); err != nil {
			w.e.Logger.Warn("the warning could not be written", "engineer", w.id, "error", w.e.scrub(err.Error()))
		}
	}
	stayed := "; the network stayed open, but new connections may have failed for a moment"
	if name == "prepare_profile" {
		stayed = "; the network was not interrupted"
	}
	if _, shut := w.gate.now(); !shut {
		run, err := w.alive(ctx, p, w.core)
		// A new profile may be the same as the working one, and then only the checks tell whether all
		// is well. Before it was loaded nothing can have changed.
		if err == nil && run.Config != "" && run.Config == w.conf && (name == "prepare_profile" || w.checkProfile(ctx, p) == nil) {
			w.setFault("") // it may have been closed when the reload began
			w.rested()
			return text + stayed, nil
		}
		if err == nil {
			err = w.restore(ctx)
		}
		if newer(err) {
			return "", errors.Join(context.Cause(ctx), errNewer)
		}
		if err == nil {
			w.setFault("")
			w.rested()
			return text + "; the last working profile is back" + stayed, nil
		}
		if _, err := w.shut(ctx); errors.Is(err, errNewer) {
			return "", err
		}
	}
	_, err := w.steps(ctx, "recovery after a reload", toServe)
	switch {
	case newer(err):
		return "", errors.Join(context.Cause(ctx), errNewer)
	case err != nil:
		return text + "; the network is blocked, because the last working profile could not be restored either: " + w.e.explain(err), nil
	}
	return text + "; the network was interrupted, and is open again on the last working profile", nil
}

func (w *worker) recheck(ctx context.Context, p *store.Engineer) error {
	if err := w.exit(ctx, p); err != nil {
		return w.fault(ctx, "recheck failed at check_exit", err)
	}
	return nil
}

// network makes the network there. It must be complete, and what is asked of it later must have an
// answer now, or it would be opened and then closed for want of one. expected says that it was there. One that is new is blocked, so who may reach the portal gets that.
func (w *worker) network(ctx context.Context, p *store.Engineer, expected bool) error {
	there := false
	if expected {
		there, _ = w.e.complete(ctx, p)
	}
	err := do(w.e, ctx, w.e.Backends.Network.Ensure, p.Alloc)
	if err == nil && !there {
		var complete bool
		if complete, err = w.e.complete(ctx, p); err == nil && !complete {
			err = refuse(http.StatusInternalServerError, "failed", "the network is not complete after it was made")
		}
		if expected { // something outside took it away, and perhaps changed the allow-list too
			w.e.access.lost()
		}
	}
	if _, shut := w.gate.now(); !shut || err != nil {
		return err
	}
	access, err := w.e.accessOf(ctx, p)
	if err == nil && access == backend.Blocked && shutTo(p) != backend.Blocked {
		w.at, err = w.gate.renewAt(ctx, w.at)
	}
	return err
}

// shut closes the gate and waits for the result of a try; it is repeated until it works.
func (w *worker) shut(ctx context.Context) (string, error) {
	var err error
	w.at, err = w.gate.closeAt(ctx, w.at, shutTo(eng(w.e, w.id)))
	if err == nil || errors.Is(err, errNewer) {
		return "", err
	}
	// the office allow-list does not go through the core
	return "; the network may still be open: this is repeated until it works", err
}

// shutOff closes the gate after a failure. When that does not work, the core is stopped: a
// stopped core has no way to the internet.
func (w *worker) shutOff(ctx context.Context) {
	if _, err := w.shut(ctx); err != nil && !errors.Is(err, errNewer) && context.Cause(ctx) == nil {
		if err := w.stop(ctx); err != nil {
			w.e.Logger.Error("nor could the instance be stopped", "engineer", w.id, "error", w.e.scrub(err.Error()))
		}
	}
}

// stop stops the core. What was never made is not ours to stop.
func (w *worker) stop(ctx context.Context) error {
	p := eng(w.e, w.id)
	if p == nil || p.Alloc.Reserved {
		return nil
	}
	return do(w.e, ctx, w.e.Backends.Instances.Stop, p.Alloc)
}

// cutOff takes a person who is stopped, suspended, being deleted or not set up yet offline by every means, each
// tried whatever became of the others. The text says what may still work.
func (w *worker) cutOff(ctx context.Context, p *store.Engineer) (note string, err error) {
	note, err = w.shut(ctx)
	if errors.Is(err, errNewer) {
		return "", err
	}
	stopped := w.stop(ctx)
	var wifi error
	switch p.State {
	case store.Suspended:
		wifi = do(w.e, ctx, w.e.Backends.WiFi.Disable, wifiUser(p))
	case store.Deleting:
		wifi = do(w.e, ctx, w.e.Backends.WiFi.Delete, wifiUser(p))
	}
	if wifi != nil {
		note += "; the Wi-Fi password may still work"
	}
	if err = errors.Join(err, stopped, wifi); err != nil && context.Cause(ctx) == nil {
		w.e.Logger.Error("not cut off completely", "engineer", w.id, "error", w.e.scrub(err.Error()))
	}
	return note, err
}

// fault is for an online engineer for whom something failed: the gate closes, the page says why,
// and the worker tries again later. Something newer is no fault.
func (w *worker) fault(ctx context.Context, text string, err error) error {
	w.torn = false // whoever knows that only the network is to be repaired says so afterwards
	if cause := context.Cause(ctx); cause != nil || errors.Is(err, errNewer) {
		return errors.Join(cause, err)
	}
	w.e.Logger.Warn("blocked", "engineer", w.id, "reason", text+": "+w.e.explain(err, "engineer", w.id))
	w.shutOff(ctx)
	w.setFault(text)
	w.later()
	return err
}

// setFault records why an online engineer has no internet, or that all is well. When the disk is
// full it is written later, before the worker does anything else.
func (w *worker) setFault(text string) {
	write := func() error {
		if p := eng(w.e, w.id); p == nil || p.Fault == text || p.State != store.Online {
			return nil
		}
		return w.change(func(p *store.Engineer) {
			if p.State == store.Online {
				p.Fault = text
			}
		})
	}
	// also when an earlier one is still to be written: this one comes after it
	if err := write(); err != nil || w.owed != nil {
		w.owe(write, err)
	}
}

// owe remembers a write that failed. It is repeated before the worker does anything else, after
// those that failed before it.
func (w *worker) owe(write func() error, err error) {
	if err != nil {
		w.e.Logger.Error("the state could not be written", "error", w.e.scrub(err.Error()))
	}
	before := w.owed
	w.owed = func() error {
		if before != nil {
			if err := before(); err != nil && !errors.Is(err, errGone) {
				return err
			}
		}
		return write()
	}
}

func (w *worker) change(fn func(*store.Engineer)) error {
	return w.e.Store.Update(func(s *store.State) error {
		if p := s.Engineers[w.id]; p != nil {
			fn(p)
		}
		return nil
	})
}

// ---- operations ----

// run carries out an operation until it is done or fails. When something newer comes or the
// daemon stops, it just returns: the next turn, or the next process, sees what is left.
func (w *worker) run(ctx context.Context, op *store.Op) (pause time.Duration) {
	e, k := w.e, kinds[op.Kind]
	e.Hook("run " + op.Kind)
	if attempt := fmt.Sprintf("%s/%d", op.ID, op.Attempt); w.mine != attempt {
		if op.ID == w.found || slices.ContainsFunc(op.Steps, func(st store.Step) bool { return st.State != store.Pending }) {
			err := e.updateOp(op.ID, func(_ *store.State, o *store.Op) { again(o) })
			if err != nil && !errors.Is(err, errGone) {
				return e.RetryEvery // nothing was begun, so it can wait for the disk
			}
			if op = e.Store.Get().Ops[op.ID]; op == nil {
				return 0
			}
		}
		w.mine = attempt
	}
	w.link = op.Link
	defer func() {
		if w.link = ""; k.gentle { // after an interruption the core may be on its way back to the last profile
			w.mine = ""
		}
	}()
	if !k.light && !k.gentle {
		w.calm, w.tried = -1, -1
	}
	const unwritten = "the state could not be written"
	for i, st := range op.Steps {
		if st.State == store.Done {
			continue
		}
		if err := e.updateOp(op.ID, func(_ *store.State, o *store.Op) { o.Steps[i].State = store.Running }); err != nil {
			w.end(ctx, op, i, unwritten, err)
			return 0
		}
		step := w.step
		if k.gentle || k.light {
			step = w.attended
		}
		msg, err := step(ctx, st.Name)
		if context.Cause(ctx) != nil || errors.Is(err, errNewer) {
			return 0
		}
		if err != nil {
			w.end(ctx, op, i, e.explain(err, "operation", op.Kind, "step", st.Name, "engineer", w.id), err)
			return 0
		}
		if i < len(op.Steps)-1 {
			err = e.updateOp(op.ID, func(_ *store.State, o *store.Op) { o.Steps[i].State, o.Steps[i].Message = store.Done, msg })
		} else {
			err = e.finish(op.ID, func(s *store.State, o *store.Op) {
				o.Steps[i].State, o.Steps[i].Message, o.State = store.Done, msg, store.Done
				if op.Kind == "delete" { // the slot is free in the same write that says so
					delete(s.Engineers, w.id)
					for id, other := range s.Ops {
						if other.Engineer == w.id && id != op.ID {
							delete(s.Ops, id)
						}
					}
					return
				}
				p := s.Engineers[w.id]
				if k.after != "" {
					p.State = k.after
				}
				if k.serves {
					p.Fault = ""
				}
			})
		}
		if err != nil {
			w.end(ctx, op, i, unwritten, err)
			return 0
		}
	}
	if !k.light && !k.trial { // after a trial the next turn cuts off by every means again
		w.settle()
	}
	return 0
}

// end is for an operation that failed at step i. Whoever asked for it must find the person cut
// off when it says so.
func (w *worker) end(ctx context.Context, op *store.Op, i int, text string, why error) {
	if errors.Is(why, errGone) {
		return
	}
	k, p := kinds[op.Kind], eng(w.e, w.id)
	if p == nil {
		return
	}
	var left error
	gentle := k.gentle // it cuts off, reports and repeats by itself
	if gentle {
		var err error
		if text, err = w.back(ctx, op.Steps[i].Name, text, why); err != nil {
			return
		}
	} else if k.serves {
		w.shutOff(ctx)
	}
	if op.Kind == replaceWiFi {
		text += "; the old password still works, and this is repeated until the new one does"
		w.wifi = time.Now().Add(w.e.RetryEvery)
	}
	if k.during != "" || k.trial {
		var note string
		note, left = w.cutOff(ctx, p)
		text += note
	}
	if context.Cause(ctx) != nil {
		return
	}
	write := func() error {
		return w.e.finish(op.ID, func(s *store.State, o *store.Op) {
			o.Steps[i].State, o.Steps[i].Message, o.State = store.Failed, text, store.Failed
			if k.blocked {
				o.State = store.Blocked
			}
			if p := s.Engineers[w.id]; p != nil && k.serves && !gentle && p.State == store.Online {
				p.Fault = op.Kind + " failed at " + o.Steps[i].Name
			}
		})
	}
	if err := write(); err != nil && !errors.Is(err, errGone) {
		w.owe(write, err)
	}
	switch {
	case (k.during != "" || k.trial) && left == nil:
		w.settle()
	case k.during != "" || k.trial || k.serves && !gentle && p.State == store.Online:
		w.later()
	}
}

func wifiUser(p *store.Engineer) backend.WiFiUser {
	return backend.WiFiUser{ID: p.ID, Name: p.Name, VLAN: p.Alloc.VLAN, Password: p.WiFiPassword}
}

// step takes one step. The engineer is read again each time: the record may have changed since
// the last one.
func (w *worker) step(ctx context.Context, name string) (msg string, err error) {
	e, p := w.e, eng(w.e, w.id)
	if p == nil {
		return "", errNewer
	}
	e.Hook("before step " + name)
	defer func() {
		// a part that ignores the cancellation must not look successful
		if cause := context.Cause(ctx); cause != nil {
			err = cause
		}
		e.Hook("after step " + name)
	}()
	b, a := e.Backends, p.Alloc
	fetch := func(ctx context.Context, link secret.Text) error { return b.Profiles.Prepare(ctx, a, link) }
	switch name {
	case "create_instance":
		if err := e.claim(ctx, a); err != nil {
			return "", err
		}
		a.Reserved = false
		return "", do(e, ctx, b.Instances.Ensure, a)
	case "import_profile": // the first one: there is no other to go back to
		if err := do(e, ctx, fetch, p.Subscription); err != nil {
			return "", err
		}
		return "", do(e, ctx, b.Profiles.Keep, a)
	case "prepare_profile":
		if err := w.settleLink(ctx, p); err != nil { // Keep must not find another profile than it was for
			return "", err
		}
		link := w.link
		if link == "" {
			link = eng(e, w.id).Subscription
		}
		return "", e.heavy(ctx, func(ctx context.Context) error { return do(e, ctx, fetch, link) })
	case "load_profile":
		return w.load(ctx, p)
	case "restore_profile":
		return "", w.loadInto(ctx, p, backend.Working)
	case "check_profile":
		return "", w.checkProfile(ctx, p)
	case "keep_profile":
		return "", w.keep(ctx, p)
	case "create_network":
		return "", w.network(ctx, p, w.made || p.Opened != nil)
	case "create_wifi":
		return "", w.ensureWiFi(ctx, p)
	case "replace_wifi":
		if p.State == store.Suspended {
			return "the new password works once the person is resumed", nil
		}
		return "", w.ensureWiFi(ctx, p)
	case "disable_wifi":
		return "", do(e, ctx, b.WiFi.Disable, wifiUser(p))
	case "delete_wifi":
		return "", do(e, ctx, b.WiFi.Delete, wifiUser(p))
	case "start_instance":
		return w.startOn(ctx, p, b.Instances.Start)
	case "stop_instance":
		return "", w.stop(ctx)
	case "apply_rules":
		personal, err := e.Store.LoadRules(w.id)
		if err != nil {
			return "", err
		}
		return "", e.applyRules(ctx, p, e.companyFor(w.id), personal.Rules)
	case "follow", "follow_now":
		return w.follow(ctx, p, name == "follow_now")
	case "check_exit":
		ip, err := look(e, ctx, e.StepTimeout, "ExitIP", a.Instance, b.Profiles.ExitIP, a)
		if err != nil {
			return "", err
		}
		return "", w.change(func(p *store.Engineer) { p.ExitIP = ip })
	case "open_network":
		return "", w.open(ctx, p)
	case "block":
		return w.shut(ctx)
	case "end_sessions":
		e.Sessions.EndAll(w.id)
		return "", nil
	case "erase":
		if !a.Reserved { // what was never made is somebody else's
			if err := do(e, ctx, b.Instances.Remove, a); err != nil {
				return "", err
			}
			if err := do(e, ctx, b.Network.Remove, a); err != nil {
				return "", err
			}
		}
		if err := e.Store.DeleteRules(w.id); err != nil {
			return "", err
		}
		// the name stays until the slot is free, for the log and the page
		return "", w.change(func(p *store.Engineer) {
			p.Email, p.Issuer, p.Subject, p.Subscription, p.Keeping, p.WiFiPassword, p.ExitIP = "", "", "", "", "", "", ""
		})
	case "release_slot":
		return fmt.Sprintf("slot %d is free", a.Slot), nil
	}
	return "", fmt.Errorf("unknown step %s", name)
}

// startOn starts the core behind a closed gate. All checks that follow are of this process.
func (w *worker) startOn(ctx context.Context, p *store.Engineer, start func(context.Context, numbering.Alloc) error) (string, error) {
	// never behind an open gate: a stop before this may still be trying to close it
	if note, err := w.shut(ctx); err != nil {
		return note, err
	}
	e := w.e
	// and something outside may have opened it since
	if access, err := e.accessOf(ctx, p); err != nil || access > shutTo(p) {
		if w.at, err = w.gate.renewAt(ctx, w.at); err != nil {
			return "", err
		}
	}
	if err := e.heavy(ctx, func(ctx context.Context) error { return do(e, ctx, start, p.Alloc) }); err != nil {
		return "", err
	}
	now, err := look(e, ctx, e.StepTimeout, "Inspect", p.Alloc.Instance, e.Backends.Instances.Inspect, p.Alloc)
	w.core = now.Process
	return "", err
}

// load puts the new profile into the running core. When the core has to restart for it, or the
// engineer is cut off anyway, the gate closes first.
func (w *worker) load(ctx context.Context, p *store.Engineer) (string, error) {
	_, shut := w.gate.now()
	if !shut {
		if err := w.loadInto(ctx, p, backend.New); !errors.Is(err, backend.ErrRestart) {
			return "", err
		}
	}
	if note, err := w.startOn(ctx, p, func(ctx context.Context, a numbering.Alloc) error {
		return w.e.Backends.Instances.Restart(ctx, a, backend.New)
	}); err != nil {
		return note, err
	}
	_, err := w.step(ctx, "apply_rules")
	if shut {
		return "", err
	}
	return "the core was started again, so the network was interrupted", err
}

// keep makes the profile that was checked the working one. A new link goes with it: that it is about
// to be kept is written first, so that after a crash in between settleLink brings them together.
func (w *worker) keep(ctx context.Context, p *store.Engineer) error {
	link := w.link
	if link != "" {
		if err := w.change(func(p *store.Engineer) { p.Keeping = link }); err != nil {
			return err
		}
	}
	if err := do(w.e, ctx, w.e.Backends.Profiles.Keep, p.Alloc); err != nil {
		if link != "" {
			write := func() error { return w.change(func(p *store.Engineer) { p.Keeping = "" }) }
			if no := write(); no != nil {
				w.owe(write, no)
			}
		}
		return err
	}
	if err := w.change(func(p *store.Engineer) { kept(p, link) }); err != nil {
		w.e.Logger.Warn("that the profile was kept could not be written", "engineer", w.id, "error", w.e.scrub(err.Error()))
	}
	return nil
}

func kept(p *store.Engineer, link secret.Text) {
	p.Warning, p.Keeping = "", ""
	if link != "" {
		p.Subscription = link
	}
}

// settleLink finishes a keep whose end was not written. The new profile has passed its checks, and
// nothing was prepared since, so it is kept again and its link with it.
func (w *worker) settleLink(ctx context.Context, p *store.Engineer) error {
	link := p.Keeping
	if link == "" {
		return nil
	}
	err := do(w.e, ctx, w.e.Backends.Profiles.Keep, p.Alloc)
	if cause := context.Cause(ctx); cause != nil {
		return cause
	}
	if err != nil {
		w.e.Logger.Warn("a profile could not be kept; the old link stays", "engineer", w.id, "error", w.e.scrub(err.Error()))
		return w.change(func(p *store.Engineer) { p.Keeping = "" })
	}
	return w.change(func(p *store.Engineer) { kept(p, link) })
}

// ensureWiFi gives the controller the stored password. Only then can it be shown.
func (w *worker) ensureWiFi(ctx context.Context, p *store.Engineer) error {
	if err := do(w.e, ctx, w.e.Backends.WiFi.Ensure, wifiUser(p)); err != nil || !p.WiFiPending {
		return err
	}
	return w.change(func(now *store.Engineer) {
		if now.WiFiPassword == p.WiFiPassword {
			now.WiFiPending = false
		}
	})
}

// loadInto changes the profile of the running core. The rules go in with it.
func (w *worker) loadInto(ctx context.Context, p *store.Engineer, v backend.Version) error {
	personal, err := w.e.Store.LoadRules(w.id)
	if err != nil {
		return err
	}
	set := ruleSet(w.e.companyFor(w.id), personal.Rules)
	if err := w.e.heavy(ctx, func(ctx context.Context) error {
		return do(w.e, ctx, func(ctx context.Context, s rules.Set) error {
			return w.e.Backends.Instances.Load(ctx, p.Alloc, v, s)
		}, set)
	}); err != nil {
		return err
	}
	return w.e.patient(ctx, func() error { return w.e.healthy(ctx, readLimit, p) })
}

// patient repeats a look that failed, for a short time: a core refuses new connections while it
// applies a profile, and that says nothing about the profile.
func (e *Engine) patient(ctx context.Context, look func() error) error {
	for end := time.Now().Add(e.PauseLimit); ; {
		err := look()
		if err == nil || !time.Now().Before(end) {
			return err
		}
		select {
		case <-time.After(e.PauseLimit / 10):
		case <-ctx.Done():
			return context.Cause(ctx)
		}
	}
}

// checkProfile checks what was loaded: the same core answers, with the stored rules, and reaches
// the internet by name.
func (w *worker) checkProfile(ctx context.Context, p *store.Engineer) error {
	e := w.e
	run, err := w.checked(ctx, p)
	if err != nil {
		return err
	}
	if run.Config == "" {
		return refuse(http.StatusInternalServerError, "failed", "it is not known what the core has loaded")
	}
	if err := e.patient(ctx, func() error { return e.healthy(ctx, readLimit, p) }); err != nil {
		return err
	}
	if err := w.inForce(ctx, p); err != nil {
		return err
	}
	if err := e.patient(ctx, func() error { return w.exit(ctx, p) }); err != nil {
		return err
	}
	// it may have been replaced meanwhile, and the answers were those of another
	now, err := w.checked(ctx, p)
	if err == nil && now.Config != run.Config {
		err = refuse(http.StatusConflict, "failed", "the core was given another configuration meanwhile")
	}
	return err
}

// inForce returns nil when the core has the stored rules.
func (w *worker) inForce(ctx context.Context, p *store.Engineer) error {
	e := w.e
	personal, err := e.Store.LoadRules(w.id)
	if err != nil {
		return err
	}
	return e.patient(ctx, func() error {
		same, err := look(e, ctx, readLimit, "InForce", p.Alloc.Instance, func(ctx context.Context, want rules.Set) (bool, error) {
			return e.Backends.Rules.InForce(ctx, p.Alloc, want)
		}, ruleSet(e.companyFor(w.id), personal.Rules))
		if err == nil && !same {
			err = refuse(http.StatusInternalServerError, "failed", "the core does not have the stored rules in force")
		}
		return err
	})
}

// exit asks for the exit address. It is only for the page: a full disk is no reason to cut off.
func (w *worker) exit(ctx context.Context, p *store.Engineer) error {
	ip, err := look(w.e, ctx, w.e.StepTimeout, "ExitIP", p.Alloc.Instance, w.e.Backends.Profiles.ExitIP, p.Alloc)
	if err != nil {
		return err
	}
	if err := w.change(func(p *store.Engineer) { p.ExitIP = ip }); err != nil {
		w.e.Logger.Warn("the exit address could not be written", "engineer", w.id, "error", w.e.scrub(err.Error()))
	}
	return nil
}

// open opens the gate for the core that was checked. It looks at the core right before, and again
// right after: the call may take long, and the core may be replaced meanwhile.
func (w *worker) open(ctx context.Context, p *store.Engineer) error {
	e := w.e
	if _, shut := w.gate.now(); !shut { // a reload without an interruption
		run, err := w.checked(ctx, p)
		if err != nil {
			return err
		}
		w.conf = run.Config
		write := func() error { return w.opened(run) }
		if err := write(); err != nil { // no reason to cut anyone off
			w.owe(write, err)
		}
		return nil
	}
	// it may be gone since a reboot
	if err := w.network(ctx, p, true); err != nil {
		return err
	}
	w.made = true
	if err := e.healthy(ctx, readLimit, p); err != nil { // as watch asks, or it would close again
		return err
	}
	var run backend.Running
	for stale := true; stale; {
		if err := do(e, ctx, waitFor, &e.access); err != nil {
			return err
		}
		var err error
		if run, err = w.checked(ctx, p); err != nil {
			return err
		}
		w.at, err = w.gate.openAt(ctx, w.at)
		if stale = errors.Is(err, backend.ErrStale); err != nil && !stale {
			// nobody knows whether it is open, and from here on the gate must not look so
			if _, no := w.shut(ctx); errors.Is(no, errNewer) {
				return no
			}
			return err
		}
	}
	if _, err := w.checked(ctx, p); err != nil {
		return err
	}
	w.conf = run.Config
	return w.opened(run)
}

// opened writes for which core the network is open. Until then a daemon that starts finds
// something else and closes.
func (w *worker) opened(run backend.Running) error {
	return w.change(func(p *store.Engineer) {
		p.Opened = &store.Opened{Boot: w.e.BootID, Process: run.Process, Config: run.Config}
	})
}

// checked is the core, if it is still the process that was checked.
func (w *worker) checked(ctx context.Context, p *store.Engineer) (backend.Running, error) {
	run, err := look(w.e, ctx, w.e.StepTimeout, "Inspect", p.Alloc.Instance, w.e.Backends.Instances.Inspect, p.Alloc)
	if err == nil && (run.Process == "" || run.Process != w.core) {
		err = errDown
	}
	return run, err
}

// follow copies the control instance's choices. Inside a start or reload a control
// instance that is down is no reason to keep the engineer offline: the last choice stays.
func (w *worker) follow(ctx context.Context, p *store.Engineer, strict bool) (string, error) {
	set := func(missing []string) error {
		if slices.Equal(missing, p.FollowMissing) {
			return nil
		}
		return w.change(func(p *store.Engineer) { p.FollowMissing = missing })
	}
	if !p.Follow {
		return "follow is off", set(nil)
	}
	// whoever is closed gets the choices on the way back
	if _, shut := w.gate.now(); strict && (shut || p.State != store.Online) {
		return "it takes effect at the next start", nil
	}
	control := w.e.Store.Get().Control
	if control == nil {
		return "there is no control instance yet", nil
	}
	var missing []string
	err := do(w.e, ctx, func(ctx context.Context, from numbering.Alloc) (err error) {
		missing, err = w.e.Backends.Follow.Copy(ctx, from, p.Alloc)
		return err
	}, *control)
	if err != nil {
		if strict || context.Cause(ctx) != nil {
			return "", err
		}
		return "the last choice is kept: " + w.e.explain(err, "step", "follow", "engineer", p.ID), nil
	}
	msg := ""
	if len(missing) > 0 {
		msg = "node_missing: " + strings.Join(missing, ", ")
	}
	return msg, set(missing)
}
