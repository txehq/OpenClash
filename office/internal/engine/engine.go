// Package engine decides what may happen to an engineer and carries it out. Every change
// of more than one step is a journal entry (store.Op): the decision and the entry are
// written together, each step is recorded before and after it runs, and an entry that was
// running when the process died is continued from its first step that is not done. Steps
// can be repeated, so a step that was cut off is simply run again.
package engine

import (
	"context"
	"crypto/rand"
	"encoding/base32"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/txehq/OpenClash/office/internal/backend"
	"github.com/txehq/OpenClash/office/internal/config"
	"github.com/txehq/OpenClash/office/internal/live"
	"github.com/txehq/OpenClash/office/internal/numbering"
	"github.com/txehq/OpenClash/office/internal/officelog"
	"github.com/txehq/OpenClash/office/internal/secret"
	"github.com/txehq/OpenClash/office/internal/store"
)

// Error is a refusal with its API code and HTTP status.
type Error struct {
	Status               int
	Code, Message, Field string
}

func (e *Error) Error() string { return e.Message }

func refuse(status int, code, format string, a ...any) *Error {
	return &Error{Status: status, Code: code, Message: fmt.Sprintf(format, a...)}
}

var (
	errTakenOver = errors.New("taken over")
	errShutdown  = errors.New("shutting down")
)

const (
	atOnce       = 2              // instances started or reloaded at the same time
	keepOps      = 24 * time.Hour // how long a finished operation can be asked for
	keepVersions = 20             // rule versions kept for undo
)

// Options are the parts an Engine needs.
type Options struct {
	Store    *store.Store
	Log      *officelog.Log
	Config   config.Config
	Problems []config.Problem // what config.Load found
	Backends backend.Set
	Live     live.Reader
	Now      func() time.Time
	BootID   string // of the kernel; empty when it cannot be read
	Logger   *slog.Logger
}

type Engine struct {
	Options
	Sessions *Sessions

	ctx    context.Context
	cancel context.CancelCauseFunc
	wg     sync.WaitGroup
	admit  sync.Mutex // held while an operation is decided and written
	locks  locks
	heavy  chan struct{}
	opened openings
	closed openings      // the count of opened when a failed operation last closed the network
	faults openings      // counts setFault, so that only the last one is written later
	access chan struct{} // one place, held from setting an office allow-list until it is the stored one
	known  bool          // the stored allow-list is in force; guarded by access

	// RetryEvery is the pause before a failed reconciliation runs again.
	RetryEvery time.Duration
	// StepTimeout bounds each step, and each call that closes a network.
	StepTimeout time.Duration

	// Hook is called at each step; the crash tests end the process in it.
	Hook func(point string)
}

func New(o Options) *Engine {
	ctx, cancel := context.WithCancelCause(context.Background())
	return &Engine{Options: o, Sessions: newSessions(o.Now), ctx: ctx, cancel: cancel,
		heavy: make(chan struct{}, atOnce), access: make(chan struct{}, 1), RetryEvery: time.Minute, StepTimeout: 2 * time.Minute, Hook: func(string) {}}
}

// again marks the steps of a retry or a recovery as not done. An operation that ends with an
// open network starts over: a reboot may have undone its earlier steps, and repeating them
// is harmless. The others go on from the first step that is not done.
func again(op *store.Op) {
	for i, st := range op.Steps {
		if st.State != store.Done || kinds[op.Kind].serves {
			op.Steps[i] = store.Step{Name: st.Name, State: store.Pending}
		}
	}
}

// reconcile begins a reconciliation, unless the network was opened since opened was read. That
// is decided in the write that accepts it. waiting limits it to someone whose last
// reconciliation or exit check failed, and who still waits for the next; the fault may be
// missing when the disk was full.
//
// The caller must know that the network was closed while the count was opened: it closed it,
// under the engineer's lock or that of the allow-list. The count alone then tells for ever
// whether somebody opened it again. A count read later, such as after a refusal, does not.
func (e *Engine) reconcile(engineer string, opened int, waiting bool) error {
	_, err := e.Begin(engineer, "reconcile", "system", func(p *store.Engineer) error {
		if e.opened.of(engineer) != opened ||
			waiting && p.Fault != "" && !strings.HasPrefix(p.Fault, "reconcile ") && !strings.HasPrefix(p.Fault, "recheck ") {
			return refuse(http.StatusConflict, "superseded", "something newer has happened")
		}
		return nil
	})
	return err
}

// reconcileLater repeats a reconciliation that failed or could not begin: after a reboot the
// internet connection may come up later than this service. See reconcile for opened.
func (e *Engine) reconcileLater(engineer string, opened int, waiting bool) {
	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		for {
			select {
			case <-time.After(e.RetryEvery):
			case <-e.ctx.Done():
				return
			}
			if settled(e.reconcile(engineer, opened, waiting)) {
				return // when it fails again, it comes back here by itself
			}
		}
	}()
}

// settled says that Begin need not be tried again: it accepted, or something newer happened.
func settled(err error) bool {
	var no *Error
	return err == nil || errors.As(err, &no) && no.Code != "busy"
}

// Close stops after the current step; the journal continues at the next Start.
func (e *Engine) Close() {
	e.admit.Lock()
	e.cancel(errShutdown)
	e.admit.Unlock()
	done := make(chan struct{})
	go func() { e.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
	}
}

// locks is one lock per engineer. takeOver cancels whoever holds it, and whoever gets it
// before the operation that took over.
type locks struct {
	mu sync.Mutex
	m  map[string]*lock
}

type lock struct {
	sem    chan struct{}
	cancel context.CancelCauseFunc // of the holder
	next   string                  // the operation that took over and has not had the lock yet
	ahead  *ahead                  // what runs early for next, or for who was next before
}

func (l *locks) get(id string) *lock {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.m == nil {
		l.m = map[string]*lock{}
	}
	if l.m[id] == nil {
		l.m[id] = &lock{sem: make(chan struct{}, 1)}
	}
	return l.m[id]
}

func (l *locks) acquire(ctx context.Context, id string) (context.Context, func(), error) {
	return l.acquireFor(ctx, id, "")
}

func (l *locks) acquireFor(ctx context.Context, id, op string) (context.Context, func(), error) {
	k := l.get(id)
	select {
	case k.sem <- struct{}{}:
	case <-ctx.Done():
		return nil, nil, context.Cause(ctx)
	}
	held, cancel := context.WithCancelCause(ctx)
	l.mu.Lock()
	k.cancel = cancel
	var before *ahead
	if k.next == "" || k.next == op {
		k.next = ""
		before, k.ahead = k.ahead, nil
	} else {
		cancel(errTakenOver)
	}
	l.mu.Unlock()
	if before != nil {
		before.end(errTakenOver)
		before.wg.Wait()
	}
	return held, func() {
		l.mu.Lock()
		k.cancel = nil
		l.mu.Unlock()
		cancel(nil)
		<-k.sem
	}, nil
}

func (l *locks) takeOver(id, op string) {
	k := l.get(id)
	l.mu.Lock()
	defer l.mu.Unlock()
	k.next = op
	if k.cancel != nil {
		k.cancel(errTakenOver)
	}
}

func (l *locks) busy(id string) bool { return len(l.get(id).sem) > 0 }

func takenOver(ctx context.Context) bool { return errors.Is(context.Cause(ctx), errTakenOver) }

// early runs fn while the operation that took over waits for its turn. It does nothing when
// that operation has had its turn or another took over from it. Whoever gets the lock next
// by right ends fn and waits for it, so it cannot come after something newer.
func (l *locks) early(id, op string, fn func(context.Context)) bool {
	k := l.get(id)
	l.mu.Lock()
	defer l.mu.Unlock()
	if k.next != op || k.cancel == nil {
		return false
	}
	if k.ahead == nil {
		k.ahead = &ahead{}
		k.ahead.ctx, k.ahead.end = context.WithCancelCause(context.Background())
	}
	a := k.ahead
	a.wg.Add(1)
	go func() { defer a.wg.Done(); fn(a.ctx) }()
	return true
}

// ahead is what early has started for one turn.
type ahead struct {
	ctx context.Context
	end context.CancelCauseFunc
	wg  sync.WaitGroup
}

// acquire gives an operation its engineer. One that takes over may have to wait for a call
// that does not stop at once, so the traffic is blocked before that. The operation blocks
// again when it has its turn: what it waited for may have opened the network in between.
func (e *Engine) acquire(op *store.Op) (context.Context, func(), error) {
	if p := eng(e, op.Engineer); kinds[op.Kind].takesOver && p != nil {
		e.wg.Add(1) // so that Close waits for it
		started := e.locks.early(op.Engineer, op.ID, func(turn context.Context) {
			defer e.wg.Done()
			err := e.alone(turn, func(ctx context.Context) error { return e.Backends.Network.Block(ctx, p.Alloc) })
			if err != nil && !takenOver(turn) {
				e.Logger.Error("the network could not be blocked yet", "engineer", p.ID, "error", e.scrub(err.Error()))
			}
		})
		if !started {
			e.wg.Done()
		}
	}
	return e.locks.acquireFor(e.ctx, op.Engineer, op.ID)
}

// kind says when an operation on one engineer is allowed and what it does.
type kind struct {
	from      []string // states it may start from
	during    string   // state from the moment it is accepted; empty keeps it
	after     string   // state once it is done; empty keeps it
	steps     []string
	takesOver bool // cancels what runs for this engineer
	blocked   bool // a failure is "blocked", not "failed"
	serves    bool // it ends with an open network: a failure closes it again
	quiet     bool // not in the 90-day log
}

var kinds = map[string]kind{
	"create": {after: store.Online, serves: true,
		steps: []string{"create_instance", "import_profile", "create_network", "create_wifi", "start_instance", "apply_rules", "follow", "check_exit", "open_network"}},
	"start": {from: []string{store.Stopped}, after: store.Online, serves: true,
		steps: []string{"start_instance", "apply_rules", "follow", "check_exit", "open_network"}},
	"resume": {from: []string{store.Suspended}, after: store.Online, serves: true,
		steps: []string{"start_instance", "apply_rules", "follow", "check_exit", "create_wifi", "open_network"}},
	"reload": {from: []string{store.Online}, serves: true,
		steps: []string{"refresh_profile", "block", "reload_instance", "apply_rules", "follow", "check_exit", "open_network"}},
	"reconcile": {from: []string{store.Online}, serves: true, quiet: true,
		steps: []string{"create_network", "block", "start_instance", "apply_rules", "follow", "check_exit", "open_network"}},
	"keep_blocked": {from: []string{store.Stopped, store.Suspended}, quiet: true,
		steps: []string{"create_network", "block"}},
	"stop": {from: []string{store.Online}, during: store.Stopped, takesOver: true,
		steps: []string{"block", "stop_instance"}},
	"suspend": {from: []string{store.Online, store.Stopped}, during: store.Suspended, takesOver: true, blocked: true,
		steps: []string{"block", "end_sessions", "disable_wifi", "stop_instance"}},
	"follow_on":  {from: []string{store.Online, store.Stopped, store.Suspended}, steps: []string{"follow_now"}},
	"follow_off": {from: []string{store.Online, store.Stopped, store.Suspended}, steps: []string{"follow_now"}},
	"delete": {from: []string{store.SetupIncomplete, store.Online, store.Stopped, store.Suspended}, during: store.Deleting,
		takesOver: true, blocked: true,
		steps: []string{"block", "end_sessions", "delete_wifi", "erase", "release_slot"}},
}

// shared operations concern everyone; their steps are made when they are accepted.
const (
	reloadAll     = "reload_all"
	companyRules  = "company_rules"
	officeAccess  = "office_access"
	controlSelect = "control_select"
)

func isShared(kind string) bool { _, ok := kinds[kind]; return !ok }

func appliesRules(kind string) bool {
	return kind == reloadAll || kind == companyRules || slices.Contains(kinds[kind].steps, "apply_rules")
}

// running returns the operation that runs for an engineer, or the shared ones for "".
func running(s *store.State, engineer string) []*store.Op {
	var out []*store.Op
	for _, op := range s.Ops {
		if op.State == store.Running && op.Engineer == engineer {
			out = append(out, op)
		}
	}
	return out
}

// conflict refuses an operation that applies rules while another shared one does: the two
// could leave an engineer on rules that were withdrawn.
func conflict(s *store.State, kind string) error {
	for _, op := range s.Ops {
		if op.State != store.Running {
			continue
		}
		if op.Kind == companyRules && appliesRules(kind) ||
			kind == companyRules && appliesRules(op.Kind) ||
			op.Kind == kind && isShared(kind) {
			return refuse(http.StatusConflict, "busy", "another change is running; try again when it has finished")
		}
	}
	return nil
}

func newID(prefix string) string {
	b := make([]byte, 15)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return prefix + strings.ToLower(base32.StdEncoding.EncodeToString(b))
}

func (e *Engine) newOp(kind, engineer, by string, steps []string) *store.Op {
	op := &store.Op{ID: newID("op_"), Kind: kind, Engineer: engineer, By: by, State: store.Running, Attempt: 1, Created: e.Now().UTC()}
	for _, s := range steps {
		op.Steps = append(op.Steps, store.Step{Name: s, State: store.Pending})
	}
	return op
}

// addOp writes an accepted operation into the state and drops finished ones that are old.
func (e *Engine) addOp(s *store.State, op *store.Op) {
	needed := map[string]bool{}
	for _, eng := range s.Engineers {
		needed[eng.LastOp] = true
	}
	for id, o := range s.Ops {
		if o.State == store.Running || e.Now().Sub(o.Ended) < keepOps || needed[id] && o.State != store.Done {
			continue
		}
		delete(s.Ops, id)
	}
	s.Ops[op.ID] = op
}

func (e *Engine) launch(id string) {
	e.wg.Add(1)
	go func() { defer e.wg.Done(); e.run(id) }()
}

func (e *Engine) closing() error {
	if e.ctx.Err() != nil {
		return refuse(http.StatusServiceUnavailable, "restarting", "the service is stopping")
	}
	return nil
}

func (e *Engine) ready() error {
	if m := e.Backends.Missing(); len(m) > 0 {
		return refuse(http.StatusServiceUnavailable, "not_ready", "this version cannot do this yet: it has no %s", strings.Join(m, ", "))
	}
	return nil
}

// Begin accepts an operation on one engineer and starts it. change runs in the same write.
func (e *Engine) Begin(engineer, name, by string, change func(*store.Engineer) error) (string, error) {
	if err := e.ready(); err != nil {
		return "", err
	}
	k := kinds[name]
	e.admit.Lock()
	defer e.admit.Unlock()
	if err := e.closing(); err != nil {
		return "", err
	}
	op := e.newOp(name, engineer, by, k.steps)
	var cut []officelog.Entry
	err := e.Store.Update(func(s *store.State) error {
		eng, ok := s.Engineers[engineer]
		if !ok {
			return refuse(http.StatusNotFound, "not_found", "there is no such engineer")
		}
		if !slices.Contains(k.from, eng.State) {
			return refuse(http.StatusConflict, "wrong_state", "this cannot be done while the state is %s", eng.State)
		}
		if err := conflict(s, name); err != nil {
			return err
		}
		if change != nil {
			if err := change(eng); err != nil {
				return err
			}
		}
		for _, o := range running(s, engineer) {
			if !k.takesOver {
				return refuse(http.StatusConflict, "busy", "another change of this engineer is running")
			}
			o.State, o.Ended = store.Failed, e.Now().UTC()
			if !kinds[o.Kind].quiet {
				cut = append(cut, officelog.Entry{Who: eng.Name, WhoID: eng.ID, By: o.By, Action: o.Kind,
					Result: store.Failed, Key: fmt.Sprintf("%s/%d/%s", o.ID, o.Attempt, store.Failed)})
			}
			for i := range o.Steps {
				if o.Steps[i].State == store.Running {
					o.Steps[i].State, o.Steps[i].Message = store.Failed, "stopped: "+name+" took over"
				}
			}
		}
		if k.during != "" {
			eng.State = k.during
		}
		// a follow change must not hide a failed operation that still waits for its retry
		last := s.Ops[eng.LastOp]
		unfinished := last != nil && (last.State == store.Failed || last.State == store.Blocked)
		if !k.quiet && !(unfinished && strings.HasPrefix(name, "follow_")) {
			eng.LastOp = op.ID
		}
		e.addOp(s, op)
		return nil
	})
	if err != nil {
		return "", err
	}
	for _, entry := range cut {
		e.record(entry)
	}
	if k.during == store.Suspended || k.during == store.Deleting {
		e.Sessions.EndAll(engineer) // at once, not when the step comes
	}
	if k.takesOver {
		e.locks.takeOver(engineer, op.ID)
	}
	e.launch(op.ID)
	return op.ID, nil
}

// BeginShared accepts an operation that concerns everyone.
func (e *Engine) BeginShared(name, by string, make func(*store.State, *store.Op) error) (string, error) {
	if err := e.ready(); err != nil {
		return "", err
	}
	e.admit.Lock()
	defer e.admit.Unlock()
	if err := e.closing(); err != nil {
		return "", err
	}
	op := e.newOp(name, "", by, nil)
	err := e.Store.Update(func(s *store.State) error {
		if err := conflict(s, name); err != nil {
			return err
		}
		if err := make(s, op); err != nil {
			return err
		}
		e.addOp(s, op)
		return nil
	})
	if err != nil {
		return "", err
	}
	e.launch(op.ID)
	return op.ID, nil
}

// Retry runs an engineer's failed operation again from the step that failed.
func (e *Engine) Retry(engineer, by string) (string, error) {
	s := e.Store.Get()
	eng, ok := s.Engineers[engineer]
	if !ok {
		return "", refuse(http.StatusNotFound, "not_found", "there is no such engineer")
	}
	// what is retried is decided again below, in the write that accepts it
	last := s.Ops[eng.LastOp]
	if last == nil || last.State == store.Done {
		switch {
		case eng.State == store.Online && eng.Fault != "":
			return e.Begin(engineer, "reload", by, nil)
		case eng.Follow && len(eng.FollowMissing) > 0:
			return e.Begin(engineer, "follow_on", by, nil)
		}
		return "", refuse(http.StatusConflict, "nothing_to_retry", "the last operation did not fail")
	}
	if err := e.ready(); err != nil {
		return "", err
	}
	e.admit.Lock()
	defer e.admit.Unlock()
	if err := e.closing(); err != nil {
		return "", err
	}
	err := e.Store.Update(func(s *store.State) error {
		op, now := s.Ops[last.ID], s.Engineers[engineer]
		if op == nil || now == nil || now.LastOp != last.ID || len(running(s, engineer)) > 0 ||
			op.State != store.Failed && op.State != store.Blocked {
			return refuse(http.StatusConflict, "busy", "another change of this engineer is running")
		}
		if err := conflict(s, op.Kind); err != nil {
			return err
		}
		op.State, op.Ended, op.By = store.Running, time.Time{}, by
		op.Attempt++
		again(op)
		return nil
	})
	if err != nil {
		return "", err
	}
	if kinds[last.Kind].takesOver { // cleanup in the background may hold the engineer
		e.locks.takeOver(engineer, last.ID)
	}
	e.launch(last.ID)
	return last.ID, nil
}

// errGone: the operation no longer runs, because another took over.
var errGone = errors.New("the operation does not run any more")

// updateOp changes a running operation. It returns errGone, or why the state could not be
// written; then nothing has changed.
func (e *Engine) updateOp(id string, fn func(*store.State, *store.Op)) error {
	err := e.Store.Update(func(s *store.State) error {
		op := s.Ops[id]
		if op == nil || op.State != store.Running {
			return errGone
		}
		fn(s, op)
		return nil
	})
	if err != nil && !errors.Is(err, errGone) {
		// the disk is full or broken: what is on it stays valid
		e.Logger.Error("the state could not be written", "error", e.scrub(err.Error()))
	}
	return err
}

// failLater ends an operation whose progress could not be written, as soon as the disk works
// again. Until then it stays running, and a restart would continue it.
func (e *Engine) failLater(op *store.Op) {
	opened := e.opened.of(op.Engineer)
	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		k := kinds[op.Kind]
		for {
			select {
			case <-time.After(e.RetryEvery):
			case <-e.ctx.Done():
				return
			}
			err := e.finish(op.ID, func(s *store.State, o *store.Op) {
				o.State = store.Failed
				if k.blocked {
					o.State = store.Blocked
				}
				at := "its end"
				for i := range o.Steps {
					if st := &o.Steps[i]; st.State == store.Running {
						st.State, st.Message, at = store.Failed, "the state could not be written", st.Name
					}
				}
				if p := s.Engineers[op.Engineer]; p != nil && k.serves && p.State == store.Online &&
					e.opened.of(op.Engineer) == opened { // or a reload of everyone has opened it meanwhile
					p.Fault = op.Kind + " failed at " + at
				}
			})
			if err == nil && op.Kind == "reconcile" {
				e.reconcileLater(op.Engineer, opened, true)
			}
			if err == nil || errors.Is(err, errGone) {
				return
			}
		}
	}()
}

func (e *Engine) scrub(s string) string { return secret.Scrub(s, e.Store.Get().Secrets()...) }

// explain is the text of a failure that may be shown. Only backend.Error and Error are
// written for people; the rest is logged, scrubbed.
func (e *Engine) explain(err error, where ...any) string {
	var b *backend.Error
	var r *Error
	switch {
	case errors.As(err, &b):
		return e.scrub(b.Message)
	case errors.As(err, &r):
		return e.scrub(r.Message)
	case errors.Is(err, context.DeadlineExceeded):
		return "it took too long"
	}
	e.Logger.Error("internal error", append(where, "error", e.scrub(err.Error()))...)
	return "internal error; see the system log"
}

// run carries out an operation until it is done, fails, or is cut off.
func (e *Engine) run(id string) {
	op := e.Store.Get().Ops[id]
	if op == nil {
		return
	}
	e.Hook("run " + op.Kind)
	if isShared(op.Kind) {
		e.runShared(op)
		return
	}
	k := kinds[op.Kind]
	if k.serves {
		select {
		case e.heavy <- struct{}{}:
			defer func() { <-e.heavy }()
		case <-e.ctx.Done():
			return
		}
	}
	ctx, unlock, err := e.acquire(op)
	if err != nil {
		return
	}
	defer unlock()
	// Only an operation that did something cleans up after itself. One that lost its turn
	// before it got the lock must not touch what a newer one has opened since.
	touched := false
	giveUp := func() {
		if touched {
			e.closeAfter(ctx, k, op.Engineer)
		}
	}
	// unwritten is for a write that failed: err is not nil
	unwritten := func(err error) {
		giveUp()
		if errors.Is(err, errGone) {
			return
		}
		switch {
		case k.during != "": // accepted, so the person must be offline
			_ = e.cutOff(ctx, op.Engineer)
		case op.Kind == "keep_blocked":
			e.closeLater(op.Engineer, e.RetryEvery)
		}
		e.failLater(op)
	}
	for i, st := range op.Steps {
		if st.State == store.Done {
			continue
		}
		if err := e.updateOp(id, func(_ *store.State, o *store.Op) { o.Steps[i].State = store.Running }); err != nil {
			touched = touched || !errors.Is(err, errGone)
			unwritten(err)
			return
		}
		touched = true
		msg, err := e.step(ctx, st.Name, op.Engineer)
		if errors.Is(context.Cause(ctx), errShutdown) && err != nil {
			return // it stays running and is continued at the next start
		}
		if err != nil {
			if takenOver(ctx) {
				return // what took over closes the network
			}
			text := e.explain(err, "operation", op.Kind, "step", st.Name, "engineer", op.Engineer)
			giveUp()
			if k.during != "" {
				text += e.cutOff(ctx, op.Engineer)
			}
			err := e.finish(id, func(s *store.State, o *store.Op) {
				o.Steps[i].State, o.Steps[i].Message = store.Failed, text
				o.State = store.Failed
				if k.blocked {
					o.State = store.Blocked
				}
				if eng := s.Engineers[op.Engineer]; eng != nil && k.serves && eng.State == store.Online {
					eng.Fault = op.Kind + " failed at " + st.Name
				}
			})
			if err != nil {
				unwritten(err)
				return
			}
			if op.Kind == "reconcile" {
				e.reconcileLater(op.Engineer, e.opened.of(op.Engineer), true)
			}
			if op.Kind == "keep_blocked" {
				e.closeLater(op.Engineer, e.RetryEvery)
			}
			return
		}
		if i == len(op.Steps)-1 {
			err := e.finish(id, func(s *store.State, o *store.Op) {
				o.Steps[i].State, o.Steps[i].Message, o.State = store.Done, msg, store.Done
				eng := s.Engineers[op.Engineer]
				if op.Kind == "delete" {
					// the slot is free in the same write that says so
					delete(s.Engineers, op.Engineer)
					for oid, other := range s.Ops {
						if other.Engineer == op.Engineer && oid != id {
							delete(s.Ops, oid)
						}
					}
					return
				}
				if k.after != "" {
					eng.State = k.after
				}
				if k.serves {
					eng.Fault = ""
				}
			})
			if err != nil {
				unwritten(err)
			}
			return
		}
		if err := e.updateOp(id, func(_ *store.State, o *store.Op) { o.Steps[i].State, o.Steps[i].Message = store.Done, msg }); err != nil {
			unwritten(err)
			return
		}
	}
}

func eng(e *Engine, id string) *store.Engineer { return e.Store.Get().Engineers[id] }

// alone runs one call on the router with a time limit of its own. It goes on while the
// daemon stops: what closes a network must not be cut short. Only a suspend, stop or delete
// that takes over from held ends it, because that closes the network itself.
func (e *Engine) alone(held context.Context, call func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(e.ctx), e.StepTimeout)
	defer cancel()
	defer context.AfterFunc(held, func() {
		if takenOver(held) {
			cancel()
		}
	})()
	if takenOver(held) {
		return errTakenOver
	}
	return call(ctx)
}

// cut takes a person who is stopped, suspended or being deleted offline by every means, each
// tried whatever became of the others.
func (e *Engine) cut(held context.Context, p *store.Engineer) (blocked, stopped, wifi error) {
	blocked = e.alone(held, func(ctx context.Context) error { return e.Backends.Network.Block(ctx, p.Alloc) })
	stopped = e.alone(held, func(ctx context.Context) error { return e.Backends.Instances.Stop(ctx, p.Alloc) })
	u := backend.WiFiUser{ID: p.ID, Name: p.Name, VLAN: p.Alloc.VLAN, Password: p.WiFiPassword}
	switch p.State {
	case store.Suspended:
		wifi = e.alone(held, func(ctx context.Context) error { return e.Backends.WiFi.Disable(ctx, u) })
	case store.Deleting:
		wifi = e.alone(held, func(ctx context.Context) error { return e.Backends.WiFi.Delete(ctx, u) })
	}
	if err := errors.Join(blocked, stopped, wifi); err != nil && !takenOver(held) {
		e.Logger.Error("not cut off completely", "engineer", p.ID, "error", e.scrub(err.Error()))
	}
	return blocked, stopped, wifi
}

// cutOff is for a stop, suspend or delete that failed: the person must be offline even when
// one way of doing it does not work. What fails is repeated; the text says so.
func (e *Engine) cutOff(held context.Context, engineer string) string {
	p := eng(e, engineer)
	if p == nil {
		return ""
	}
	blocked, stopped, wifi := e.cut(held, p)
	if blocked == nil && stopped == nil && wifi == nil || takenOver(held) {
		return ""
	}
	e.closeLater(engineer, e.RetryEvery)
	note := ""
	if blocked != nil { // the office allow-list does not go through the core
		note = "; the network may still be open: this is repeated until it works"
	}
	if wifi != nil {
		note += "; the Wi-Fi password may still work"
	}
	return note
}

// closeAfter makes sure that an operation that did not get to its end leaves no open network.
func (e *Engine) closeAfter(held context.Context, k kind, engineer string) {
	p := eng(e, engineer)
	if !k.serves || p == nil {
		return
	}
	err := e.alone(held, func(ctx context.Context) error { return e.Backends.Network.Block(ctx, p.Alloc) })
	if takenOver(held) {
		return
	}
	e.closed.set(engineer, e.opened.of(engineer))
	if err == nil {
		return
	}
	e.Logger.Error("the network could not be blocked", "engineer", engineer, "error", e.scrub(err.Error()))
	e.closeLater(engineer, e.RetryEvery)
	err = e.alone(held, func(ctx context.Context) error { return e.Backends.Instances.Stop(ctx, p.Alloc) })
	if err != nil && !takenOver(held) {
		e.Logger.Error("nor could the instance be stopped", "engineer", engineer, "error", e.scrub(err.Error()))
	}
}

// openings counts how often each network was opened. What is repeated later keeps the number
// it began with, and gives way when a newer operation has opened the network since. It is
// counted before the network opens.
type openings struct {
	mu sync.Mutex
	n  map[string]int
}

func (o *openings) of(engineer string) int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.n[engineer]
}

func (o *openings) add(engineer string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.n == nil {
		o.n = map[string]int{}
	}
	o.n[engineer]++
}

func (o *openings) set(engineer string, n int) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.n == nil {
		o.n = map[string]int{}
	}
	o.n[engineer] = n
}

// closeLater repeats closing a network, the first time after the given pause, until it works
// or a newer operation has opened it. The caller must know that it has to be closed, as with
// reconcile.
func (e *Engine) closeLater(engineer string, pause time.Duration) {
	opened := e.opened.of(engineer)
	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		for ; ; pause = e.RetryEvery {
			select {
			case <-time.After(pause):
			case <-e.ctx.Done():
				return
			}
			held, unlock, err := e.locks.acquire(e.ctx, engineer)
			if err != nil {
				return
			}
			done := e.closeAgain(held, engineer, opened) || takenOver(held)
			unlock()
			if done {
				return
			}
		}
	}()
}

func (e *Engine) closeAgain(held context.Context, engineer string, opened int) (done bool) {
	p := eng(e, engineer)
	switch {
	case p == nil || e.opened.of(engineer) != opened:
		return true
	case p.State == store.Online || p.State == store.SetupIncomplete:
		return e.alone(held, func(ctx context.Context) error { return e.Backends.Network.Block(ctx, p.Alloc) }) == nil
	}
	blocked, stopped, wifi := e.cut(held, p)
	return blocked == nil && stopped == nil && wifi == nil
}

// finish logs the end of an operation and then writes it. After a crash in between, the
// last step runs again and the log skips the second entry by its key.
func (e *Engine) finish(id string, fn func(*store.State, *store.Op)) error {
	s := e.Store.Get()
	op := s.Ops[id]
	if op == nil || op.State != store.Running {
		return errGone
	}
	// what fn will make of it, for the log, without changing the shared state
	trial := *op
	trial.Steps = slices.Clone(op.Steps)
	people := map[string]*store.Engineer{}
	for k, v := range s.Engineers {
		c := *v
		people[k] = &c
	}
	fn(&store.State{Engineers: people, Ops: map[string]*store.Op{}}, &trial)
	if !kinds[op.Kind].quiet {
		entry := officelog.Entry{By: op.By, Action: op.Kind, Result: trial.State,
			Key: fmt.Sprintf("%s/%d/%s", op.ID, op.Attempt, trial.State)}
		if eng := s.Engineers[op.Engineer]; eng != nil {
			entry.Who, entry.WhoID = eng.Name, eng.ID
		}
		e.record(entry)
	}
	return e.updateOp(id, func(s *store.State, o *store.Op) {
		fn(s, o)
		o.Ended = e.Now().UTC()
		o.Company, o.Access, o.Selection = nil, nil, nil
	})
}

func (e *Engine) record(entry officelog.Entry) {
	if err := e.Log.Append(entry); err != nil {
		e.Logger.Error("the 90-day log could not be written", "error", err.Error())
	}
}

// step runs one step of an operation on one engineer. The engineer is read again each
// time: the record may have changed since the last step.
func (e *Engine) step(ctx context.Context, name, engineer string) (msg string, err error) {
	eng := e.Store.Get().Engineers[engineer]
	if eng == nil {
		return "", refuse(http.StatusNotFound, "not_found", "the engineer is gone")
	}
	ctx, cancel := context.WithTimeout(ctx, e.StepTimeout)
	defer cancel()
	e.Hook("before step " + name)
	defer func() {
		// a part that ignores the cancellation must not look successful
		if err == nil && errors.Is(context.Cause(ctx), errTakenOver) {
			err = errTakenOver
		}
		e.Hook("after step " + name)
	}()
	b, a := e.Backends, eng.Alloc
	wifi := backend.WiFiUser{ID: eng.ID, Name: eng.Name, VLAN: a.VLAN, Password: eng.WiFiPassword}
	change := func(fn func(*store.Engineer)) error {
		return e.Store.Update(func(s *store.State) error {
			if p := s.Engineers[engineer]; p != nil {
				fn(p)
			}
			return nil
		})
	}
	switch name {
	case "create_instance":
		return "", b.Instances.Ensure(ctx, a)
	case "import_profile":
		return "", b.Profiles.Import(ctx, a, eng.Subscription)
	case "refresh_profile":
		warning := ""
		if err := b.Profiles.Import(ctx, a, eng.Subscription); err != nil {
			if ctx.Err() != nil && context.Cause(ctx) != context.DeadlineExceeded {
				return "", err
			}
			warning = "profile_refresh_failed"
			msg = "the last working profile is kept: " + e.explain(err, "step", name, "engineer", engineer)
		}
		return msg, change(func(p *store.Engineer) { p.Warning = warning })
	case "create_network":
		return "", b.Network.Ensure(ctx, a)
	case "create_wifi":
		return "", b.WiFi.Ensure(ctx, wifi)
	case "disable_wifi":
		return "", b.WiFi.Disable(ctx, wifi)
	case "delete_wifi":
		return "", b.WiFi.Delete(ctx, wifi)
	case "start_instance":
		return "", b.Instances.Start(ctx, a)
	case "reload_instance":
		return "", b.Instances.Reload(ctx, a)
	case "stop_instance":
		return "", b.Instances.Stop(ctx, a)
	case "apply_rules":
		personal, err := e.Store.LoadRules(engineer)
		if err != nil {
			return "", err
		}
		return "", b.Rules.Apply(ctx, a, ruleSet(e.Store.Get().Company.Rules, personal.Rules))
	case "follow", "follow_now":
		return e.follow(ctx, eng, name == "follow_now")
	case "check_exit":
		ip, err := b.Profiles.ExitIP(ctx, a)
		if err != nil {
			return "", err
		}
		return "", change(func(p *store.Engineer) { p.ExitIP = ip })
	case "open_network":
		run, err := b.Instances.Inspect(ctx, a)
		if err != nil {
			return "", err
		}
		if run.Process == "" {
			return "", refuse(http.StatusConflict, "instance_down", "the instance is not running")
		}
		if err := e.openNetwork(ctx, eng); err != nil {
			return "", err
		}
		// a crash before this is written finds the operation running, and blocks
		return "", change(func(p *store.Engineer) {
			p.Opened = &store.Opened{Boot: e.BootID, Process: run.Process, Config: run.Config}
		})
	case "block":
		return "", b.Network.Block(ctx, a)
	case "end_sessions":
		e.Sessions.EndAll(engineer)
		return "", nil
	case "erase":
		if err := b.Instances.Remove(ctx, a); err != nil {
			return "", err
		}
		if err := b.Network.Remove(ctx, a); err != nil {
			return "", err
		}
		if err := e.Store.DeleteRules(engineer); err != nil {
			return "", err
		}
		// the name stays until the slot is free, for the log and the page
		return "", change(func(p *store.Engineer) {
			p.Email, p.Issuer, p.Subject, p.Subscription, p.WiFiPassword, p.ExitIP = "", "", "", "", "", ""
		})
	case "release_slot":
		return fmt.Sprintf("slot %d is free", a.Slot), nil
	}
	return "", fmt.Errorf("unknown step %s", name)
}

// follow copies the control instance's choices. Inside a start or reload a control
// instance that is down is no reason to keep the engineer offline: the last choice stays.
func (e *Engine) follow(ctx context.Context, eng *store.Engineer, strict bool) (string, error) {
	set := func(missing []string) error {
		if slices.Equal(missing, eng.FollowMissing) {
			return nil
		}
		return e.Store.Update(func(s *store.State) error {
			if p := s.Engineers[eng.ID]; p != nil {
				p.FollowMissing = missing
			}
			return nil
		})
	}
	if !eng.Follow {
		return "follow is off", set(nil)
	}
	if strict && eng.State != store.Online {
		return "it takes effect at the next start", nil
	}
	control := e.Store.Get().Control
	if control == nil {
		return "there is no control instance yet", nil
	}
	missing, err := e.Backends.Follow.Copy(ctx, *control, eng.Alloc)
	if err != nil {
		if strict || ctx.Err() != nil {
			return "", err
		}
		return "the last choice is kept: " + e.explain(err, "step", "follow", "engineer", eng.ID), nil
	}
	msg := ""
	if len(missing) > 0 {
		msg = "node_missing: " + strings.Join(missing, ", ")
	}
	return msg, set(missing)
}

// Preflight lists everything that keeps the feature from being used as configured.
func (e *Engine) Preflight(ctx context.Context) []config.Problem {
	out := slices.Clone(e.Problems)
	for _, m := range e.Backends.Missing() {
		out = append(out, config.Problem{Code: "not_ready", Message: "this version has no " + m + " yet"})
	}
	if e.Config.Issuer == "" || e.Config.ClientID == "" {
		out = append(out, config.Problem{Code: "config", Field: "issuer", Message: "issuer and client_id are not set: nobody can sign in to the portal"})
	}
	snap, err := e.Live.Snapshot(ctx)
	if err != nil {
		return append(out, config.Problem{Code: "live_read_failed", Message: "the router's state cannot be read: " + e.scrub(err.Error())})
	}
	return append(out, numbering.Check(e.Config, snap, e.Store.Get().Allocs())...)
}
