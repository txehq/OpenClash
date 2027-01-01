package engine

import (
	"context"
	"errors"
	"fmt"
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
					return w.share(ctx, p, op, what)
				})
			}
			if what == "reload" { // of this only one step is heavy
				return "", do(ctx)
			}
			return "", e.heavy(ctx, do)
		}}
		limit := 2 * e.StepTimeout
		if j.whole {
			limit = 5 * e.StepTimeout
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
		select {
		case <-time.After(e.RetryEvery):
		case <-e.ctx.Done():
			return errShutdown
		}
	}
}

func (e *Engine) selectControl(op *store.Op) error {
	control := e.Store.Get().Control
	if control == nil {
		return noControl()
	}
	return e.call(e.ctx, func(ctx context.Context) error { return e.Backends.Follow.Select(ctx, *control, *op.Selection) })
}

// share is one online engineer's part of a shared operation.
func (w *worker) share(ctx context.Context, p *store.Engineer, op *store.Op, what string) (string, error) {
	switch what {
	case "apply":
		personal, err := w.e.Store.LoadRules(w.id)
		if err != nil {
			return "", err
		}
		err = w.e.call(ctx, func(ctx context.Context) error {
			return w.e.Backends.Rules.Apply(ctx, p.Alloc, ruleSet(op.Company.Rules, personal.Rules))
		})
		if context.Cause(ctx) != nil {
			err = context.Cause(ctx)
		}
		return "", err
	case "follow":
		msg, err := w.follow(ctx, p, true)
		if context.Cause(ctx) != nil {
			err = context.Cause(ctx)
		}
		return msg, err
	case "reload":
		var notes []string
		for _, step := range kinds["reload"].steps {
			msg, err := w.step(ctx, step)
			if err != nil {
				if err := w.fault(ctx, "reload failed at "+step, err); errors.Is(err, errNewer) || errors.Is(err, errShutdown) {
					return "", err
				}
				return "", refuse(http.StatusInternalServerError, "failed", "%s: %s", step, w.e.explain(err, "step", step, "engineer", w.id))
			}
			if msg != "" {
				notes = append(notes, msg)
			}
		}
		w.setFault("")
		w.settle()
		return strings.Join(notes, "; "), nil
	}
	return "", fmt.Errorf("unknown step %s", what)
}

// companyFor is the company rules an engineer should run: new ones, once they have got them.
func (e *Engine) companyFor(engineer string) []rules.Rule {
	s := e.Store.Get()
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, op := range running(s, "") {
		if op.Kind == companyRules && !e.taken[op.ID] &&
			slices.ContainsFunc(op.Steps, func(st store.Step) bool { return st.Name == "apply:"+engineer && st.State == store.Done }) {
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
				personal, err := e.Store.LoadRules(engineer)
				if err == nil {
					err = e.call(ctx, func(ctx context.Context) error {
						return e.Backends.Rules.Apply(ctx, p.Alloc, ruleSet(e.Store.Get().Company.Rules, personal.Rules))
					})
				}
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
// until the stored list is in force. No gate is opened before that is known. Gates that are open
// stay open while an administrator's new list is set, which is one step for the router.
type access struct {
	wake chan struct{}

	mu      sync.Mutex
	known   bool  // the stored list is in force
	err     error // why it is not
	changed chan struct{}
}

func (a *access) again() {
	select {
	case a.wake <- struct{}{}:
	default:
	}
}

func (a *access) set(known bool, err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.known, a.err = known, err
	if a.changed != nil {
		close(a.changed)
		a.changed = nil
	}
}

// wait returns nil once the stored list is in force, and an error when the last try has failed.
func (a *access) wait(ctx context.Context) error {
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
			pause := e.keepAccess()
			var timer <-chan time.Time
			if pause {
				timer = time.After(e.RetryEvery)
			}
			select {
			case <-e.access.wake:
			case <-timer:
			case <-e.ctx.Done():
			}
		}
	}()
}

// keepAccess brings the stored list into force and carries out a change of it. It returns true
// when it has to be called again later.
func (e *Engine) keepAccess() bool {
	set := func(list []backend.AccessRule) error {
		return e.call(e.ctx, func(ctx context.Context) error { return e.Backends.Network.SetOfficeAccess(ctx, list) })
	}
	stored := func() error {
		e.access.set(false, nil)
		err := set(e.Store.Get().Access.Rules)
		if err != nil {
			e.Logger.Error("the stored office allow-list could not be set", "error", e.scrub(err.Error()))
		}
		e.access.set(err == nil, err)
		return err
	}
	e.access.mu.Lock()
	known := e.access.known
	e.access.mu.Unlock()
	if !known {
		known = stored() == nil
	}
	for _, op := range running(e.Store.Get(), "") {
		if op.Kind != officeAccess || e.ctx.Err() != nil {
			continue
		}
		e.Hook("run " + op.Kind)
		text := ""
		giveUp := func(why string) {
			// The stored list again. When that fails too nobody knows which one is in force, so it
			// tries to have none. When not even that works, every gate closes.
			text = why
			if known = stored() == nil; known || e.ctx.Err() != nil {
				return
			}
			if err := set(nil); err != nil {
				e.Logger.Error("nor could the allow-list be emptied", "error", e.scrub(err.Error()))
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
			}
			return err
		})
	}
	return !known
}

func (e *Engine) closeAll() {
	e.mu.Lock()
	all := slices.Collect(maps.Values(e.workers))
	e.mu.Unlock()
	for _, w := range all {
		w.redo()
	}
}
