// Package engine decides what may happen to an engineer and carries it out. Every change
// of more than one step is a journal entry (store.Op): the decision and the entry are
// written together, each step is recorded before and after it runs, and an entry that was
// running when the process died is continued from its first step that is not done. Steps
// can be repeated, so a step that was cut off is simply run again.
//
// Each engineer has a gate (gate.go) and a worker (worker.go). Accepting a change writes it,
// closes the gate when it must, and wakes the worker. Nobody holds a lock during a call on the
// router, and nobody waits for an engineer but for a limited time.
package engine

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/base32"
	"errors"
	"fmt"
	"log/slog"
	"maps"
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
	errShutdown = errors.New("shutting down")
	errClosing  = refuse(http.StatusServiceUnavailable, "restarting", "the service is stopping")
)

const (
	atOnce       = 2                // instances started or reloaded at the same time
	atOnceFor    = 15 * time.Second // after which a start that hangs does not count any more
	readLimit    = 20 * time.Second // for a look at the router
	startLimit   = 10 * time.Second // for that at the start, before the gate closes
	sureAfter    = 5 * time.Second  // a core that does not answer is asked once more
	keepOps      = 24 * time.Hour   // how long a finished operation can be asked for
	keepVersions = 20               // rule versions kept for undo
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

	ctx       context.Context
	cancel    context.CancelCauseFunc
	wg        sync.WaitGroup
	admission sync.Mutex    // held while an operation is decided and written, never during a call
	places    chan struct{} // for heavy work
	access    access
	control   control

	mu      sync.Mutex
	workers map[string]*worker
	turns   map[string]chan struct{} // see turn
	taken   map[string]bool          // company rules that are being taken back, by operation

	// RetryEvery is the pause before something that failed by itself is tried again.
	RetryEvery time.Duration
	// CheckEvery is the pause between two looks at the core of an engineer who is online.
	CheckEvery time.Duration
	// StepTimeout bounds each call that changes something.
	StepTimeout time.Duration

	// PauseLimit is how long a core may refuse new connections while it applies a profile.
	PauseLimit time.Duration

	// Hook is called at each step; the crash tests end the process in it.
	Hook func(point string)
}

func New(o Options) *Engine {
	ctx, cancel := context.WithCancelCause(context.Background())
	return &Engine{Options: o.settled(), Sessions: newSessions(o.Now), ctx: ctx, cancel: cancel,
		places: make(chan struct{}, atOnce), access: access{wake: make(chan struct{}, 1)}, control: control{wake: make(chan struct{}, 1)}, workers: map[string]*worker{}, turns: map[string]chan struct{}{}, taken: map[string]bool{},
		RetryEvery: time.Minute, CheckEvery: time.Minute, StepTimeout: 2 * time.Minute, PauseLimit: 10 * time.Second, Hook: func(string) {}}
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

// Close stops after the current step; the journal continues at the next Start.
func (e *Engine) Close() {
	e.admission.Lock()
	e.cancel(errShutdown)
	e.admission.Unlock()
	done := make(chan struct{})
	go func() { e.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
	}
}

// kind says when an operation on one engineer is allowed and what it does.
type kind struct {
	from    []string // states it may start from
	during  string   // state from the moment it is accepted, taking over from what runs; empty keeps it
	after   string   // state once it is done; empty keeps it
	steps   []string
	blocked bool // a failure is "blocked", not "failed"
	serves  bool // it ends with an open network: a failure closes it again
	light   bool // it does not touch the network: it waits for what runs
	gentle  bool // the network stays open, and a failure brings back the last working profile
	trial   bool // it runs the core behind a closed gate, and stops it again
}

var reloadSteps = []string{"prepare_profile", "load_profile", "follow", "check_profile", "keep_profile", "open_network"}

var kinds = map[string]kind{
	"create": {after: store.Online, serves: true,
		steps: []string{"create_instance", "import_profile", "create_network", "create_wifi", "start_instance", "apply_rules", "follow", "check_exit", "open_network"}},
	"start": {from: []string{store.Stopped}, after: store.Online, serves: true,
		steps: []string{"start_instance", "apply_rules", "follow", "check_exit", "open_network"}},
	"resume": {from: []string{store.Suspended}, after: store.Online, serves: true,
		steps: []string{"start_instance", "apply_rules", "follow", "check_exit", "create_wifi", "open_network"}},
	"reload":   {from: []string{store.Online}, serves: true, gentle: true, steps: reloadSteps},
	changeLink: {from: []string{store.Online}, serves: true, gentle: true, steps: reloadSteps},
	changeLinkWhileStopped: {from: []string{store.Stopped, store.Suspended}, serves: true, trial: true,
		steps: []string{"prepare_profile", "load_profile", "check_profile", "keep_profile", "stop_instance"}},
	replaceWiFi: {from: []string{store.Online, store.Stopped, store.Suspended}, light: true, steps: []string{"replace_wifi"}},
	"stop": {from: []string{store.Online}, during: store.Stopped,
		steps: []string{"block", "stop_instance"}},
	"suspend": {from: []string{store.Online, store.Stopped}, during: store.Suspended, blocked: true,
		steps: []string{"block", "end_sessions", "disable_wifi", "stop_instance"}},
	"follow_on":  {from: []string{store.Online, store.Stopped, store.Suspended}, light: true, steps: []string{"follow_now"}},
	"follow_off": {from: []string{store.Online, store.Stopped, store.Suspended}, light: true, steps: []string{"follow_now"}},
	"delete": {from: []string{store.SetupIncomplete, store.Online, store.Stopped, store.Suspended}, during: store.Deleting, blocked: true,
		steps: []string{"block", "end_sessions", "delete_wifi", "erase", "release_slot"}},
}

const (
	changeLink             = "change_subscription"
	changeLinkWhileStopped = "change_subscription_stopped"
	replaceWiFi            = "replace_wifi_password"
)

// shared operations concern everyone; their steps are made when they are accepted.
const (
	reloadAll      = "reload_all"
	companyRules   = "company_rules"
	officeAccess   = "office_access"
	controlSelect  = "control_select"
	controlProfile = "control_profile"
)

var sharedKinds = []string{reloadAll, companyRules, officeAccess, controlSelect, controlProfile}

func isShared(kind string) bool { return slices.Contains(sharedKinds, kind) }

// appliesRules says that a kind puts rules into a core: whatever ends with an open network does.
func appliesRules(kind string) bool {
	return kind == reloadAll || kind == companyRules || kinds[kind].serves
}

// Recent lists the operations that run, and of each kind that concerns everyone the one that ended
// last, newest first.
func (e *Engine) Recent() []*store.Op {
	last := map[string]*store.Op{}
	var out []*store.Op
	for _, o := range e.Store.Get().Ops {
		switch l := last[o.Kind]; {
		case o.State == store.Running:
			out = append(out, o)
		case isShared(o.Kind) && (l == nil || o.Ended.After(l.Ended)):
			last[o.Kind] = o
		}
	}
	out = slices.AppendSeq(out, maps.Values(last))
	slices.SortFunc(out, func(a, b *store.Op) int { return cmp.Or(b.Created.Compare(a.Created), strings.Compare(a.ID, b.ID)) })
	return out
}

func ofControl(kind string) bool { return kind == controlSelect || kind == controlProfile }

// running returns the operation that runs for an engineer, or the shared ones for "".
func running(s *store.State, engineer string) []*store.Op {
	var out []*store.Op
	for _, op := range s.Ops {
		// another version may have left a kind this one does not know
		if _, known := kinds[op.Kind]; op.State == store.Running && op.Engineer == engineer && (known || isShared(op.Kind)) {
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
			op.Kind == kind && isShared(kind) ||
			ofControl(op.Kind) && ofControl(kind) {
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
		if o.State == store.Running || o.State == store.Waiting || e.Now().Sub(o.Ended) < keepOps || needed[id] && o.State != store.Done {
			continue
		}
		delete(s.Ops, id)
	}
	s.Ops[op.ID] = op
}

func (e *Engine) ready() error {
	if m := e.Backends.Missing(); len(m) > 0 {
		return refuse(http.StatusServiceUnavailable, "not_ready", "this version cannot do this yet: it has no %s", strings.Join(m, ", "))
	}
	return nil
}

// admit decides on a change and writes it. then runs before anything else is decided.
func (e *Engine) admit(decide func(*store.State) error, then func()) error {
	if err := e.ready(); err != nil {
		return err
	}
	e.admission.Lock()
	defer e.admission.Unlock()
	if e.ctx.Err() != nil {
		return errClosing
	}
	if err := e.Store.Update(decide); err != nil {
		return err
	}
	then()
	return nil
}

// Begin accepts an operation on one engineer and starts it. change runs in the same write.
func (e *Engine) Begin(engineer, name, by string, change func(*store.Engineer) error) (string, error) {
	return e.begin(engineer, name, by, "", change)
}

func (e *Engine) begin(engineer, name, by string, link secret.Text, change func(*store.Engineer) error) (string, error) {
	k := kinds[name]
	op := e.newOp(name, engineer, by, k.steps)
	op.Link = link
	var cut []officelog.Entry
	err := e.admit(func(s *store.State) error {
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
		if last := s.Ops[eng.LastOp]; k.trial && last != nil && last.State == store.Blocked {
			return refuse(http.StatusConflict, "unfinished", "the last operation has not cut this person off completely; retry it first")
		}
		if change != nil {
			if err := change(eng); err != nil {
				return err
			}
		}
		for _, o := range running(s, engineer) {
			if k.during == "" {
				return refuse(http.StatusConflict, "busy", "another change of this engineer is running")
			}
			o.State, o.Ended = store.Failed, e.Now().UTC()
			cut = append(cut, officelog.Entry{Who: eng.Name, WhoID: eng.ID, By: o.By, Action: o.Kind,
				Result: store.Failed, Key: fmt.Sprintf("%s/%d/%s", o.ID, o.Attempt, store.Failed)})
			if i := slices.IndexFunc(o.Steps, func(st store.Step) bool { return st.State != store.Done }); i >= 0 {
				o.Steps[i].State, o.Steps[i].Message = store.Failed, "stopped: "+name+" took over"
			}
		}
		if k.during != "" {
			eng.State = k.during
		}
		if k.during == store.Suspended || k.during == store.Deleting || name == replaceWiFi && eng.State != store.Suspended {
			e.turnOver(s, eng, op)
		}
		// a follow change must not hide a failed operation that still waits for its retry
		last := s.Ops[eng.LastOp]
		unfinished := last != nil && (last.State == store.Failed || last.State == store.Blocked)
		if !(unfinished && k.light && last.Kind != name) {
			if last != nil {
				last.Link = "" // nobody can retry it any more
			}
			eng.LastOp = op.ID
		}
		e.addOp(s, op)
		return nil
	}, func() {
		e.accepted(engineer, name)
		if k.during == store.Suspended || k.during == store.Deleting {
			e.Sessions.EndAll(engineer) // at once, not when the step comes
		}
		for _, entry := range cut {
			e.record(entry)
		}
	})
	return op.ID, err
}

// accepted tells the engineer's worker of an operation that was written.
func (e *Engine) accepted(engineer, name string) {
	w, k := e.worker(engineer), kinds[name]
	switch {
	case w == nil:
	case k.during != "":
		w.redo()
	case k.gentle: // the network stays open, and a change of rules is not cut in half
		_, shut := w.gate.now()
		w.again(shut)
	default:
		w.again(!k.light)
	}
}

// BeginShared accepts an operation that concerns everyone.
func (e *Engine) BeginShared(name, by string, make func(*store.State, *store.Op) error) (string, error) {
	op := e.newOp(name, "", by, nil)
	err := e.admit(func(s *store.State) error {
		if err := conflict(s, name); err != nil {
			return err
		}
		if err := make(s, op); err != nil {
			return err
		}
		e.addOp(s, op)
		return nil
	}, func() { e.launchShared(op.ID) })
	return op.ID, err
}

func (e *Engine) launchShared(id string) {
	switch op := e.Store.Get().Ops[id]; {
	case op == nil || op.Kind == officeAccess:
		e.access.again()
		return
	case op.Kind == controlProfile:
		e.control.again()
		return
	}
	e.wg.Add(1)
	go func() { defer e.wg.Done(); e.runShared(id) }()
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
	if last == nil || last.State == store.Done || last.State == store.Waiting {
		switch {
		case eng.State == store.Online && eng.Fault != "":
			return e.Begin(engineer, "reload", by, nil)
		case eng.Follow && len(eng.FollowMissing) > 0:
			return e.Begin(engineer, "follow_on", by, nil)
		}
		return "", refuse(http.StatusConflict, "nothing_to_retry", "the last operation did not fail")
	}
	return e.rerun(engineer, by, last, nil)
}

// rerun runs an engineer's last operation again. change runs in the same write.
func (e *Engine) rerun(engineer, by string, last *store.Op, change func(*store.Engineer)) (string, error) {
	err := e.admit(func(s *store.State) error {
		op, now := s.Ops[last.ID], s.Engineers[engineer]
		if op == nil || now == nil || now.LastOp != last.ID || len(running(s, engineer)) > 0 ||
			op.State != store.Failed && op.State != store.Blocked {
			return refuse(http.StatusConflict, "busy", "another change of this engineer is running")
		}
		if err := conflict(s, op.Kind); err != nil {
			return err
		}
		if change != nil {
			change(now)
		}
		op.State, op.Ended, op.By = store.Running, time.Time{}, by
		op.Attempt++
		again(op)
		return nil
	}, func() { e.accepted(engineer, last.Kind) })
	return last.ID, err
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

func eng(e *Engine, id string) *store.Engineer { return e.Store.Get().Engineers[id] }

// do makes one call on the router that changes something, for a limited time.
func do[A any](e *Engine, ctx context.Context, fn func(context.Context, A) error, a A) error {
	ctx, cancel := context.WithTimeout(ctx, e.StepTimeout)
	defer cancel()
	return fn(ctx, a)
}

// turn has room for one: whoever puts something in may call the method for the instance, and
// takes it out when the call has returned.
func (e *Engine) turn(method string, instance int) chan struct{} {
	key := fmt.Sprint(method, " ", instance)
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.turns[key] == nil {
		e.turns[key] = make(chan struct{}, 1)
	}
	return e.turns[key]
}

// look makes a call that only reads. It doesn't wait for one that ignores its limit: that can do
// no harm later. But there is only ever one call of a method for an instance, 0 for the router.
// While it hangs the answer is unknown, and nobody starts another. Nor is its answer used for a
// later question: the core may have been started in between.
func look[T, A any](e *Engine, ctx context.Context, limit time.Duration, method string, instance int, fn func(context.Context, A) (T, error), a A) (v T, err error) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	turn := e.turn(method, instance)
	select {
	case turn <- struct{}{}:
	case <-ctx.Done():
		return v, context.Cause(ctx)
	}
	got := make(chan func(), 1)
	go func() {
		defer func() { <-turn }()
		x, no := fn(ctx, a)
		got <- func() { v, err = x, no }
	}()
	select {
	case take := <-got:
		take()
		return v, err
	case <-ctx.Done():
		return v, context.Cause(ctx)
	}
}

func (e *Engine) snapshot(ctx context.Context) (live.Snapshot, error) {
	return look(e, ctx, readLimit, "Snapshot", 0, func(ctx context.Context, _ struct{}) (live.Snapshot, error) { return e.Live.Snapshot(ctx) }, struct{}{})
}

// heavy runs what loads the router, two at a time. A place is lent for a limited time, so calls
// that hang cannot keep the others out.
func (e *Engine) heavy(ctx context.Context, fn func(context.Context) error) error {
	select {
	case e.places <- struct{}{}:
	case <-ctx.Done():
		return context.Cause(ctx)
	}
	free := sync.OnceFunc(func() { <-e.places })
	defer free()
	defer time.AfterFunc(atOnceFor, free).Stop()
	return fn(ctx)
}

// finish ends an operation with what fn makes of it. The log comes before the state: after a
// crash in between the last step runs again, and the log skips the second entry by its key.
func (e *Engine) finish(id string, fn func(*store.State, *store.Op)) error {
	return e.updateOp(id, func(s *store.State, o *store.Op) {
		entry := officelog.Entry{By: o.By, Action: o.Kind}
		if p := s.Engineers[o.Engineer]; p != nil {
			entry.Who, entry.WhoID = p.Name, p.ID
		}
		fn(s, o)
		o.Ended = e.Now().UTC()
		o.Company, o.Access, o.Selection = nil, nil, nil
		if o.State == store.Done || o.State == store.Waiting || o.Engineer == "" { // an engineer's can be retried
			o.Link = ""
		}
		entry.Result, entry.Key = o.State, fmt.Sprintf("%s/%d/%s", o.ID, o.Attempt, o.State)
		e.record(entry)
	})
}

func (e *Engine) record(entry officelog.Entry) {
	if err := e.Log.Append(entry); err != nil {
		e.Logger.Error("the 90-day log could not be written", "error", err.Error())
	}
}

// Preflight lists everything that keeps the feature from being used as configured.
func (e *Engine) Preflight(ctx context.Context) []config.Problem {
	return preflight(ctx, e.Options, e.Store.Get(), e.snapshot)
}

// PreflightOffline is Preflight without a daemon. It only reads; of o it uses Config, Problems,
// Backends and Live.
func PreflightOffline(ctx context.Context, o Options, s *store.State) []config.Problem {
	ctx, cancel := context.WithTimeout(ctx, readLimit)
	defer cancel()
	o = o.settled()
	return preflight(ctx, o, s, o.Live.Snapshot)
}

func preflight(ctx context.Context, o Options, s *store.State, snapshot func(context.Context) (live.Snapshot, error)) []config.Problem {
	out := slices.Clone(o.Problems)
	for _, m := range o.Backends.Missing() {
		out = append(out, config.Problem{Code: "not_ready", Message: "this version has no " + m + " yet"})
	}
	if o.Config.Issuer == "" || o.Config.ClientID == "" {
		out = append(out, config.Problem{Code: "config", Field: "issuer", Message: "issuer and client_id are not set: nobody can sign in to the portal"})
	}
	if o.Config.WiFiByHand && o.Config.WiFiName == "" {
		out = append(out, config.Problem{Code: "config", Field: "wifi_name", Message: noName + ": only engineers without Wi-Fi can be added"})
	}
	snap, err := snapshot(ctx)
	if err != nil {
		return append(out, config.Problem{Code: "live_read_failed", Message: "the router's state cannot be read: " + secret.Scrub(err.Error(), s.Secrets()...)})
	}
	return append(out, numbering.Check(o.Config, snap, s.Allocs())...)
}
