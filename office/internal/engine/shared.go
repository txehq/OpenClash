package engine

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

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

// runShared runs the steps of a shared operation two at a time and goes on after a
// failure. A "select" step comes first and alone.
func (e *Engine) runShared(op *store.Op) {
	if op.Kind == officeAccess {
		free, err := e.holdAccess(e.ctx)
		if err != nil {
			return
		}
		defer free()
		e.known = false
	}
	var mu sync.Mutex
	failed := false
	fails := func() { mu.Lock(); failed = true; mu.Unlock() }
	one := func(i int) (ok bool) {
		name := op.Steps[i].Name
		if e.updateOp(op.ID, func(_ *store.State, o *store.Op) { o.Steps[i].State = store.Running }) != nil {
			fails() // it did not run, or nobody will know that it did
			return false
		}
		e.Hook("before step " + name)
		msg, err := e.sharedStep(op, name)
		e.Hook("after step " + name)
		if e.ctx.Err() != nil {
			return false // continued at the next start
		}
		state := store.Done
		if err != nil {
			state, msg = store.Failed, e.explain(err, "operation", op.Kind, "step", name)
			fails()
		}
		if e.updateOp(op.ID, func(_ *store.State, o *store.Op) { o.Steps[i].State, o.Steps[i].Message = state, msg }) != nil {
			fails()
			return false
		}
		return err == nil
	}
	var wg sync.WaitGroup
	slots := make(chan struct{}, atOnce)
	for i, st := range op.Steps {
		if st.State == store.Done {
			continue
		}
		if st.State == store.Failed {
			failed = true
			continue
		}
		if st.Name == "select" {
			if !one(i) {
				break
			}
			continue
		}
		slots <- struct{}{}
		wg.Add(1)
		go func() { defer wg.Done(); defer func() { <-slots }(); one(i) }()
	}
	wg.Wait()
	if e.ctx.Err() != nil {
		return
	}
	restore := func() {
		switch op.Kind {
		case companyRules:
			e.restoreCompany(op)
		case officeAccess:
			e.restoreAccess()
		}
	}
	if failed {
		restore()
		if e.ctx.Err() != nil {
			return
		}
	}
	err := e.finish(op.ID, func(s *store.State, o *store.Op) {
		o.State = store.Done
		if failed {
			o.State = store.Failed
			for i := range o.Steps {
				if o.Steps[i].State == store.Running {
					o.Steps[i].State, o.Steps[i].Message = store.Failed, "the state could not be written"
				}
			}
			return
		}
		if o.Company != nil {
			s.Company = *o.Company
		}
		if o.Access != nil {
			s.Access = *o.Access
		}
	})
	switch {
	case err == nil:
		if op.Kind == officeAccess && !failed {
			e.known = true
		}
	case !errors.Is(err, errGone):
		if !failed {
			restore() // what was not stored must not stay in force
		}
		e.failLater(op)
	}
}

func (e *Engine) sharedStep(op *store.Op, name string) (string, error) {
	ctx, cancel := context.WithTimeout(e.ctx, 5*e.StepTimeout)
	defer cancel()
	what, engineer, _ := strings.Cut(name, ":")
	switch what {
	case "set_access":
		return "", e.Backends.Network.SetOfficeAccess(ctx, op.Access.Rules)
	case "select":
		control := e.Store.Get().Control
		if control == nil {
			return "", noControl()
		}
		return "", e.Backends.Follow.Select(ctx, *control, *op.Selection)
	}
	if what == "reload" {
		select {
		case e.heavy <- struct{}{}:
			defer func() { <-e.heavy }()
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	held, unlock, err := e.locks.acquire(ctx, engineer)
	if err != nil {
		return "", err
	}
	defer unlock()
	// the person may have been stopped or deleted since this was accepted
	eng := e.Store.Get().Engineers[engineer]
	if eng == nil || eng.State != store.Online {
		return "skipped: no longer online", nil
	}
	skipped := func(err error) (string, error) {
		if takenOver(held) {
			return "skipped: stopped, suspended or deleted meanwhile", nil
		}
		return "", err
	}
	switch what {
	case "apply":
		personal, err := e.Store.LoadRules(engineer)
		if err != nil {
			return "", err
		}
		if err := e.Backends.Rules.Apply(held, eng.Alloc, ruleSet(op.Company.Rules, personal.Rules)); err != nil {
			return skipped(err)
		}
		return "", nil
	case "follow":
		msg, err := e.follow(held, eng, true)
		if err != nil {
			return skipped(err)
		}
		return msg, nil
	case "reload":
		var notes []string
		for _, step := range kinds["reload"].steps {
			msg, err := e.step(held, step, engineer)
			if err != nil {
				if e.ctx.Err() != nil {
					return "", err
				}
				if takenOver(held) {
					return skipped(err)
				}
				e.closeAfter(held, kinds["reload"], engineer)
				e.setFault(engineer, "reload failed at "+step)
				return "", refuse(http.StatusInternalServerError, "failed", "%s: %s", step, e.explain(err, "step", step, "engineer", engineer))
			}
			if msg != "" {
				notes = append(notes, msg)
			}
		}
		e.setFault(engineer, "")
		return strings.Join(notes, "; "), nil
	}
	return "", fmt.Errorf("unknown step %s", name)
}

// setFault records why an online engineer has no internet, or that all is well. The caller
// holds the engineer. When the disk is full it is written later, unless something newer has
// happened by then.
func (e *Engine) setFault(engineer, fault string) {
	e.faults.add(engineer)
	write := func(check func(*store.Engineer) bool) error {
		return e.Store.Update(func(s *store.State) error {
			if p := s.Engineers[engineer]; p != nil && p.State == store.Online && check(p) {
				p.Fault = fault
			}
			return nil
		})
	}
	before, opened, count := eng(e, engineer), e.opened.of(engineer), e.faults.of(engineer)
	err := write(func(*store.Engineer) bool { return true })
	if err == nil || before == nil {
		return
	}
	e.Logger.Error("the state could not be written", "error", e.scrub(err.Error()))
	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		for err != nil {
			select {
			case <-time.After(e.RetryEvery):
			case <-e.ctx.Done():
				return
			}
			err = write(func(p *store.Engineer) bool {
				return p.Fault == before.Fault && e.opened.of(engineer) == opened && e.faults.of(engineer) == count
			})
		}
	}()
}

// holdAccess waits for the allow-list. Whoever waits may hold an engineer, and a suspend must
// not wait for both.
func (e *Engine) holdAccess(ctx context.Context) (func(), error) {
	select {
	case e.access <- struct{}{}:
	case <-ctx.Done():
		return nil, context.Cause(ctx)
	}
	return func() { <-e.access }, nil
}

// ensureAccess makes sure that the stored allow-list is in force. No network is opened
// before: after a failure or a crash another list may be.
func (e *Engine) ensureAccess(ctx context.Context) error {
	free, err := e.holdAccess(ctx)
	if err != nil {
		return err
	}
	defer free()
	return e.accessKnown(ctx)
}

// accessKnown is ensureAccess for a caller that holds access.
func (e *Engine) accessKnown(ctx context.Context) error {
	if e.known {
		return nil
	}
	return e.storedAccess(ctx)
}

// openNetwork opens under the same lock as the check, so that no other list comes between.
func (e *Engine) openNetwork(ctx context.Context, p *store.Engineer) error {
	free, err := e.holdAccess(ctx)
	if err != nil {
		return err
	}
	defer free()
	if err := e.accessKnown(ctx); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	e.opened.add(p.ID)
	return e.Backends.Network.Open(ctx, p.Alloc)
}

// storedAccess sets the stored allow-list. The caller holds access.
func (e *Engine) storedAccess(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, e.StepTimeout)
	defer cancel()
	err := e.Backends.Network.SetOfficeAccess(ctx, e.Store.Get().Access.Rules)
	e.known = err == nil
	return err
}

// restoreAccess puts the stored allow-list back after another could not be set. When that
// fails too nobody knows which one is in force, so it tries to have none. When not even that
// works, every network is closed until the stored list can be set.
func (e *Engine) restoreAccess() {
	err := e.storedAccess(context.WithoutCancel(e.ctx))
	if err == nil {
		return
	}
	e.Logger.Error("the last office allow-list could not be restored", "error", e.scrub(err.Error()))
	ctx, cancel := context.WithTimeout(context.WithoutCancel(e.ctx), e.StepTimeout)
	defer cancel()
	if err := e.Backends.Network.SetOfficeAccess(ctx, nil); err != nil {
		e.Logger.Error("nor could the allow-list be emptied", "error", e.scrub(err.Error()))
		s := e.Store.Get()
		for id, p := range s.Engineers {
			e.closeAfter(e.ctx, kind{serves: true}, id) // first, and without writing anything
			opened := e.opened.of(id)                   // nobody can open while this holds the allow-list
			if p.State == store.Online {
				if !settled(e.reconcile(id, opened, false)) {
					e.reconcileLater(id, opened, false)
				}
				continue
			}
			for _, o := range running(s, id) { // it may have opened the network a moment ago
				if kinds[o.Kind].serves {
					e.reconcileLater(id, opened, false)
				}
			}
		}
	}
}

// restoreCompany gives the stored company rules back to everyone who may have got others. A
// step is written before it runs, so one that is still pending has changed nothing.
func (e *Engine) restoreCompany(op *store.Op) {
	if now := e.Store.Get().Ops[op.ID]; now != nil {
		op = now
	}
	for _, st := range op.Steps {
		if st.State == store.Pending {
			continue
		}
		_, engineer, _ := strings.Cut(st.Name, ":")
		held, unlock, err := e.locks.acquire(e.ctx, engineer)
		if err != nil {
			return
		}
		if eng := e.Store.Get().Engineers[engineer]; eng != nil && eng.State == store.Online {
			personal, err := e.Store.LoadRules(engineer)
			if err == nil {
				e.restore(held, eng, ruleSet(e.Store.Get().Company.Rules, personal.Rules))
			} else {
				e.Logger.Error("the personal rules could not be read", "engineer", engineer, "error", e.scrub(err.Error()))
				e.closeAfter(held, kind{serves: true}, engineer)
				e.setFault(engineer, "the rules could not be restored")
			}
		}
		unlock()
	}
}

// restore applies the last working rules again. When even that fails nobody knows which
// rules are in force, so the network is blocked and the engineer is unhealthy.
func (e *Engine) restore(held context.Context, eng *store.Engineer, s rules.Set) bool {
	err := e.alone(held, func(ctx context.Context) error { return e.Backends.Rules.Apply(ctx, eng.Alloc, s) })
	if err == nil {
		return true
	}
	if takenOver(held) {
		return false // the network is being closed, and the next start applies the rules
	}
	e.Logger.Error("the last working rules could not be restored", "engineer", eng.ID, "error", e.scrub(err.Error()))
	e.closeAfter(held, kind{serves: true}, eng.ID)
	e.setFault(eng.ID, "the rules could not be restored")
	return false
}
