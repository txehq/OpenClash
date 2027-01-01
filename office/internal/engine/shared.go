package engine

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/txehq/OpenClash/office/internal/backend"
	"github.com/txehq/OpenClash/office/internal/rules"
	"github.com/txehq/OpenClash/office/internal/store"
)

func ruleSet(company, personal []rules.Rule) rules.Set {
	return rules.Set{Company: company, Personal: personal}
}

// perEngineer adds one step for each engineer that want accepts, in slot order.
func perEngineer(s *store.State, op *store.Op, prefix string, want func(*store.Engineer) bool) {
	var list []*store.Engineer
	for _, eng := range s.Engineers {
		if want(eng) {
			list = append(list, eng)
		}
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Alloc.Slot < list[j].Alloc.Slot })
	for _, eng := range list {
		op.Steps = append(op.Steps, store.Step{Name: prefix + ":" + eng.ID, State: store.Pending})
	}
}

func online(eng *store.Engineer) bool { return eng.State == store.Online }

// ReloadAll reloads every online engineer, two at a time, and reports each result.
func (e *Engine) ReloadAll(by string) (string, error) {
	return e.BeginShared(reloadAll, by, func(s *store.State, op *store.Op) error {
		perEngineer(s, op, "reload", online)
		return nil
	})
}

// SetCompanyRules applies new company rules to every online engineer. They become the
// stored rules only when everyone has them; otherwise everyone gets the old ones back.
func (e *Engine) SetCompanyRules(by string, rev int, in []rules.Rule) (string, error) {
	forbidden, err := e.forbidden(false)
	if err != nil {
		return "", err
	}
	list, err := rules.Validate(in, rules.MaxCompany, 8, forbidden)
	if err != nil {
		return "", ruleError(err)
	}
	return e.BeginShared(companyRules, by, func(s *store.State, op *store.Op) error {
		if rev != s.Company.Rev {
			return stale()
		}
		op.Company = &store.CompanyRules{Rev: rev + 1, Rules: list}
		perEngineer(s, op, "apply", online)
		return nil
	})
}

// SetOfficeAccess replaces the office allow-list.
func (e *Engine) SetOfficeAccess(by string, in store.OfficeAccess) (string, error) {
	list, err := e.checkAccess(in.Rules)
	if err != nil {
		return "", err
	}
	return e.BeginShared(officeAccess, by, func(s *store.State, op *store.Op) error {
		if in.Rev != s.Access.Rev {
			return stale()
		}
		op.Access = &store.OfficeAccess{Rev: in.Rev + 1, Rules: list}
		op.Steps = []store.Step{{Name: "set_access", State: store.Pending}}
		return nil
	})
}

func stale() error {
	return refuse(http.StatusConflict, "stale_rev", "someone else changed this; read it again")
}

// runShared carries out a shared operation. Each engineer's part is a job for their worker, and
// all get it at the same time: one who is stuck delays nobody else. It goes on after a failure.
// A "select" step comes first and alone.
func (e *Engine) runShared(id string) {
	// What the last process left. Company rules are applied to everyone again: it may have begun
	// to take them back. Who had none yet keeps being known as such.
	err := e.persist(func() error {
		return e.updateOp(id, func(_ *store.State, o *store.Op) {
			for i, st := range o.Steps {
				if o.Kind == companyRules && st.State != store.Pending {
					o.Steps[i] = store.Step{Name: st.Name, State: store.Running}
				}
			}
		})
	})
	op := e.Store.Get().Ops[id]
	if err != nil || op == nil {
		return
	}
	e.Hook("run " + op.Kind)
	var mu sync.Mutex
	failed, unwritten := false, map[int]string{}
	fail := func() { mu.Lock(); failed = true; mu.Unlock() }
	// record takes down step i around fn
	record := func(i int, fn func() (string, error)) error {
		name := op.Steps[i].Name
		if err := e.updateOp(id, func(_ *store.State, o *store.Op) { o.Steps[i].State = store.Running }); err != nil {
			return err // it did not run
		}
		e.Hook("before step " + name)
		msg, err := fn()
		e.Hook("after step " + name)
		if e.ctx.Err() != nil {
			return errShutdown // continued at the next start
		}
		state := store.Done
		if errors.Is(err, errNewer) {
			msg, err = skipped, nil
		}
		if err != nil {
			state, msg = store.Failed, e.explain(err, "operation", op.Kind, "step", name)
		}
		return errors.Join(err, e.updateOp(id, func(_ *store.State, o *store.Op) { o.Steps[i].State, o.Steps[i].Message = state, msg }))
	}
	var wg sync.WaitGroup
	for i, st := range op.Steps {
		if st.State == store.Done {
			continue
		}
		if st.State == store.Failed {
			fail()
			continue
		}
		if st.Name == "select" {
			if record(i, func() (string, error) { return "", e.selectControl(op) }) != nil {
				fail()
				break
			}
			continue
		}
		what, engineer, _ := strings.Cut(st.Name, ":")
		j := &job{whole: what == "reload", do: func(ctx context.Context, w *worker, p *store.Engineer) (string, error) {
			do := func(ctx context.Context) error {
				return record(i, func() (string, error) {
					if p.State != store.Online { // stopped or deleted since this was accepted
						return "skipped: no longer online", nil
					}
					return w.share(ctx, what)
				})
			}
			if what == "reload" { // of this only one step is heavy
				return "", do(ctx)
			}
			return "", e.heavy(ctx, do)
		}}
		limit := 2 * e.StepTimeout
		if j.whole {
			limit = 10 * e.StepTimeout
		}
		wg.Go(func() {
			begun, r := e.ask(engineer, limit, j)
			if errors.Is(r.err, errNewer) { // while it waited for a place
				begun, r = false, result{msg: skipped}
			}
			if r.err != nil {
				fail()
			}
			if begun && r.msg == "" && !errors.Is(r.err, context.DeadlineExceeded) {
				return // it has written its result
			}
			mu.Lock()
			defer mu.Unlock()
			if unwritten[i] = r.msg; r.err != nil {
				unwritten[i] = e.explain(r.err)
			}
		})
	}
	wg.Wait()
	if e.ctx.Err() != nil {
		return
	}
	tookBack := false
	_ = e.persist(func() error {
		if failed && op.Kind == companyRules && !tookBack {
			tookBack = true
			e.takeBack(id)
		}
		err := e.finish(id, func(s *store.State, o *store.Op) {
			o.State = store.Done
			for i := range o.Steps {
				st := &o.Steps[i]
				text, ok := unwritten[i]
				switch {
				case !failed && ok:
					st.State, st.Message = store.Done, text
				case ok:
					st.State, st.Message = store.Failed, text
				case failed && st.State == store.Running:
					st.State, st.Message = store.Failed, "the state could not be written"
				}
			}
			if failed {
				o.State = store.Failed
			} else if o.Company != nil {
				s.Company = *o.Company
			}
		})
		if err != nil {
			failed = true // what was not stored must not stay in force
		}
		return err
	})
	e.mu.Lock()
	delete(e.taken, id)
	e.mu.Unlock()
}

// persist repeats a write until the disk takes it. It returns an error when there is nothing to
// write any more, or the daemon stops.
func (e *Engine) persist(write func() error) error {
	for {
		err := write()
		if err == nil || errors.Is(err, errGone) {
			return err
		}
		if e.rest(nil, e.RetryEvery); e.ctx.Err() != nil {
			return errShutdown
		}
	}
}

// rest waits until it is woken, for a limited time unless that is negative, or the daemon stops.
func (e *Engine) rest(wake <-chan struct{}, pause time.Duration) {
	var timer <-chan time.Time
	if pause >= 0 {
		timer = time.After(pause)
	}
	select {
	case <-wake:
	case <-timer:
	case <-e.ctx.Done():
	}
}

func (e *Engine) selectControl(op *store.Op) error {
	control := e.Store.Get().Control
	if control == nil {
		return noControl()
	}
	free, err := e.holdControl()
	if err != nil {
		return err
	}
	defer free()
	return do(e, e.ctx, func(ctx context.Context, sel backend.Selection) error {
		return e.Backends.Follow.Select(ctx, *control, sel)
	}, *op.Selection)
}

// share is one online engineer's part of a shared operation.
func (w *worker) share(ctx context.Context, what string) (string, error) {
	switch what {
	case "reload":
		return w.reload(ctx)
	case "follow":
		return w.attended(ctx, "follow_now")
	}
	return w.attended(ctx, "apply_rules") // companyFor knows which
}

func (e *Engine) applyRules(ctx context.Context, p *store.Engineer, company, personal []rules.Rule) error {
	return do(e, ctx, func(ctx context.Context, s rules.Set) error { return e.Backends.Rules.Apply(ctx, p.Alloc, s) },
		rules.Set{Company: company, Personal: personal})
}

// companyFor is the company rules an engineer should run: new ones from their step on.
func (e *Engine) companyFor(engineer string) []rules.Rule {
	e.mu.Lock()
	defer e.mu.Unlock()
	s := e.Store.Get() // inside the lock: taken is forgotten only once the end is stored
	for _, op := range running(s, "") {
		if op.Kind == companyRules && !e.taken[op.ID] &&
			slices.ContainsFunc(op.Steps, func(st store.Step) bool { return st.Name == "apply:"+engineer && st.State != store.Pending }) {
			return op.Company.Rules
		}
	}
	return s.Company.Rules
}

const notRestored = "the rules could not be restored"

// takeBack gives the stored company rules back to everyone who may have got others. A step is
// written before it runs, so one that is still pending has changed nothing. Whoever cannot get
// them is closed: nobody knows which rules are in force there.
func (e *Engine) takeBack(id string) {
	e.mu.Lock()
	e.taken[id] = true
	e.mu.Unlock()
	op := e.Store.Get().Ops[id]
	if op == nil {
		return
	}
	var wg sync.WaitGroup
	for _, st := range op.Steps {
		if st.State == store.Pending {
			continue
		}
		_, engineer, _ := strings.Cut(st.Name, ":")
		wg.Go(func() {
			begun, _ := e.ask(engineer, 2*e.StepTimeout, &job{do: func(ctx context.Context, w *worker, p *store.Engineer) (string, error) {
				if p.State != store.Online {
					return "", nil
				}
				_, err := w.step(ctx, "apply_rules")
				if err != nil {
					err = w.fault(ctx, notRestored, err)
				}
				return "", err
			}})
			if w := e.worker(engineer); !begun && w != nil && e.ctx.Err() == nil {
				w.redo()
			}
		})
	}
	wg.Wait()
}

// ---- the office allow-list ----

// access is the one thing all engineers share on the router. One goroutine sets it, and tries
// until the stored list is in force. Gates that are open stay open while an administrator's new list
// is set, which is one step for the router.
//
// No gate is opened before it is known that the router has no entry the stored list lacks: a list
// that was withdrawn may still be there. When the stored list cannot be set, an empty one will do.
// Nobody reaches the office then, and everyone keeps their internet. That is safe, because
// SetOfficeAccess succeeds only when the list was read back, an empty list allows less than any
// other, and a later try for the stored one leaves one of these two, because it is one step.
//
// Something outside can change the list too. As soon as there is a sign of that, or after unreadAfter
// failures in a row, nothing opens until one of the two lists was set after that moment. Networks that
// are open stay open meanwhile, but when not even an empty list can be set within emptyLimit they close.
type access struct {
	wake chan struct{}
	busy chan struct{} // holds one call, for as long as it has not returned

	// only its own goroutine uses these
	held   bool      // a list of ours was in force, so networks may be open
	failed int       // tries that did not work since then
	next   time.Time // when the stored list is set again, whatever is known

	mu      sync.Mutex
	known   bool  // the stored list is in force, or an empty one
	limited bool  // as far as is known it is the empty one
	err     error // why neither is
	doubts  int   // how often there was a reason to doubt it
	changed chan struct{}
}

func (a *access) again() {
	select {
	case a.wake <- struct{}{}:
	default:
	}
}

// confirmed says that a list was set by a call that began when there were so many doubts. After a newer
// one that says nothing.
func (a *access) confirmed(doubts int, limited bool) {
	a.held, a.failed = true, 0
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.doubts == doubts {
		a.change(true, limited, nil)
	}
}

func (a *access) doubtsNow() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.doubts
}

// doubt forbids every opening until a list is confirmed. With err nobody waits for that.
func (a *access) doubt(err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.doubts++
	a.change(false, false, err)
}

// lost is doubt for who has found that something outside changed a network: the list may have changed
// with it. It is set again at once.
func (a *access) lost() {
	a.doubt(nil)
	a.again()
}

// change is for a caller that holds mu.
func (a *access) change(known, limited bool, err error) {
	a.known, a.limited, a.err = known, limited, err
	if a.changed != nil {
		close(a.changed)
		a.changed = nil
	}
}

func (a *access) inForce() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.known
}

// AccessInForce says whether the stored office allow-list is in force.
func (e *Engine) AccessInForce() bool {
	e.access.mu.Lock()
	defer e.access.mu.Unlock()
	return e.access.known && !e.access.limited
}

// waitFor returns nil once gates may open, and an error when the last try has failed.
func waitFor(ctx context.Context, a *access) error {
	for {
		a.mu.Lock()
		known, err := a.known, a.err
		if a.changed == nil {
			a.changed = make(chan struct{})
		}
		changed := a.changed
		a.mu.Unlock()
		if known || err != nil {
			return err
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return context.Cause(ctx)
		}
	}
}

func (e *Engine) startAccess() {
	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		for e.ctx.Err() == nil {
			e.rest(e.access.wake, e.keepAccess())
		}
	}()
}

// setAccess sets a list and waits no longer than limit, whatever the call does. There is never a second
// call: as long as one has not returned, the next fails.
func (e *Engine) setAccess(list []backend.AccessRule, limit time.Duration) error {
	ctx, cancel := context.WithTimeout(e.ctx, min(limit, e.StepTimeout))
	select {
	case e.access.busy <- struct{}{}:
	case <-ctx.Done():
		defer cancel()
		return context.Cause(ctx)
	}
	done := make(chan error, 1)
	e.wg.Go(func() {
		defer cancel()
		err := e.Backends.Network.SetOfficeAccess(ctx, list)
		<-e.access.busy
		done <- err
	})
	return resultOr(ctx, done)
}

// resultOr waits for a result or the end of ctx. A result that is there counts, even if ctx has ended
// too: it also ends when the call has returned.
func resultOr(ctx context.Context, done <-chan error) error {
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
	}
	select {
	case err := <-done:
		return err
	default:
		return context.Cause(ctx)
	}
}

// keepAccess brings the stored list into force and carries out a change of it. It returns
// when to do so again, like turn.
func (e *Engine) keepAccess() time.Duration {
	a := &e.access
	stored := func(open bool) {
		doubts, limit := a.doubtsNow(), e.StepTimeout
		if a.held {
			limit = readLimit
		}
		err := e.setAccess(e.Store.Get().Access.Rules, limit)
		if err == nil {
			a.confirmed(doubts, false)
			return
		}
		e.Logger.Error("the stored office allow-list could not be set", "error", e.scrub(err.Error()))
		if e.ctx.Err() != nil {
			return
		}
		if a.held { // what was set is probably still there
			if a.failed++; a.failed < unreadAfter {
				a.next = time.Now().Add(min(sureAfter, e.CheckEvery, e.RetryEvery))
				return
			}
		}
		open = open || a.held
		a.held, a.failed = false, 0
		a.doubt(nil)
		doubts = a.doubtsNow()
		if no := e.setAccess(nil, emptyLimit); no != nil {
			e.Logger.Error("nor could the allow-list be emptied", "error", e.scrub(no.Error()))
			if e.ctx.Err() != nil {
				return
			}
			if a.doubt(err); open {
				e.closeAll()
			}
			return
		}
		e.Logger.Warn("nobody reaches the office until the stored allow-list can be set; the internet is not affected")
		a.confirmed(doubts, true)
	}
	// Something outside can take it away, or change it, so it is set again from time to time. For the
	// router that is one step, and nobody's connections are disturbed.
	if !e.AccessInForce() || time.Until(a.next) <= 0 {
		a.next = time.Now().Add(e.CheckEvery)
		stored(false)
	}
	for _, op := range running(e.Store.Get(), "") {
		if op.Kind != officeAccess || e.ctx.Err() != nil {
			continue
		}
		e.Hook("run " + op.Kind)
		text := ""
		giveUp := func(why string) {
			// Nobody knows which list is in force. The stored one again, or none. When not even that
			// works, every gate closes.
			text = why
			a.held = false
			a.doubt(nil)
			stored(true)
		}
		doubts := a.doubtsNow()
		if err := e.updateOp(op.ID, func(_ *store.State, o *store.Op) { o.Steps[0].State = store.Running }); err != nil {
			giveUp("the state could not be written")
		} else {
			e.Hook("before step set_access")
			if err := e.setAccess(op.Access.Rules, e.StepTimeout); err != nil {
				giveUp(e.explain(err, "operation", op.Kind))
			}
			e.Hook("after step set_access")
		}
		_ = e.persist(func() error {
			if e.ctx.Err() != nil {
				return errGone // continued at the next start
			}
			err := e.finish(op.ID, func(s *store.State, o *store.Op) {
				if text == "" {
					o.Steps[0].State, o.State, s.Access = store.Done, store.Done, *o.Access
				} else {
					o.Steps[0].State, o.Steps[0].Message, o.State = store.Failed, text, store.Failed
				}
			})
			if err != nil && text == "" {
				giveUp("the state could not be written")
			} else if err == nil && text == "" {
				a.confirmed(doubts, false)
			}
			return err
		})
	}
	if !e.AccessInForce() {
		if a.failed == 0 || !a.held {
			return e.RetryEvery
		}
	}
	return max(time.Until(a.next), 1)
}

func (e *Engine) closeAll() {
	e.mu.Lock()
	all := slices.Collect(maps.Values(e.workers))
	e.mu.Unlock()
	for _, w := range all {
		w.redo()
	}
}
