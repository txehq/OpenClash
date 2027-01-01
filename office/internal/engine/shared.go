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
type access struct {
	wake   chan struct{}
	failed int       // how often that did not work, one after the other; keepAccess only
	next   time.Time // when the stored list is set again, whatever is known; keepAccess only

	mu      sync.Mutex
	known   bool  // the stored list is in force, or an empty one
	limited bool  // as far as is known it is the empty one
	err     error // why neither is
	changed chan struct{}
}

func (a *access) again() {
	select {
	case a.wake <- struct{}{}:
	default:
	}
}

func (a *access) set(known, limited bool, err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.known, a.limited, a.err = known, limited, err
	if a.changed != nil {
		close(a.changed)
		a.changed = nil
	}
}

// lost says that the list may have been taken away from outside. That leaves an empty one, so gates may
// open, and the stored one is set again.
func (a *access) lost() {
	a.mu.Lock()
	if a.known {
		a.limited = true
	}
	a.mu.Unlock()
	a.again()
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

// keepAccess brings the stored list into force and carries out a change of it. It returns
// when to do so again, like turn.
func (e *Engine) keepAccess() time.Duration {
	set := func(list []backend.AccessRule) error {
		return do(e, e.ctx, e.Backends.Network.SetOfficeAccess, list)
	}
	stored := func() {
		err := set(e.Store.Get().Access.Rules)
		if err == nil {
			e.access.failed = 0
			e.access.set(true, false, nil)
			return
		}
		e.Logger.Error("the stored office allow-list could not be set", "error", e.scrub(err.Error()))
		if e.ctx.Err() != nil {
			return
		}
		// What was set is probably still there. But something outside may have changed it, so after some
		// failures in a row nobody knows.
		before := e.access.inForce()
		if e.access.failed++; before && e.access.failed < unreadAfter {
			e.access.next = time.Now().Add(min(sureAfter, e.CheckEvery))
			return
		}
		e.access.failed = 0
		if no := set(nil); no != nil {
			e.Logger.Error("nor could the allow-list be emptied", "error", e.scrub(no.Error()))
			if e.access.set(false, false, err); before {
				e.closeAll()
			}
			return
		}
		e.Logger.Warn("nobody reaches the office until the stored allow-list can be set; the internet is not affected")
		e.access.set(true, true, nil)
	}
	// Something outside can take it away, or change it, so it is set again from time to time. For the
	// router that is one step, and nobody's connections are disturbed.
	if !e.AccessInForce() || time.Until(e.access.next) <= 0 {
		e.access.next = time.Now().Add(e.CheckEvery)
		stored()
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
			e.access.set(false, false, nil)
			if stored(); !e.access.inForce() && e.ctx.Err() == nil {
				e.closeAll()
			}
		}
		if err := e.updateOp(op.ID, func(_ *store.State, o *store.Op) { o.Steps[0].State = store.Running }); err != nil {
			giveUp("the state could not be written")
		} else {
			e.Hook("before step set_access")
			if err := set(op.Access.Rules); err != nil {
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
				e.access.set(true, false, nil)
			}
			return err
		})
	}
	if !e.AccessInForce() {
		return e.RetryEvery
	}
	return max(time.Until(e.access.next), 1)
}

func (e *Engine) closeAll() {
	e.mu.Lock()
	all := slices.Collect(maps.Values(e.workers))
	e.mu.Unlock()
	for _, w := range all {
		w.redo()
	}
}
