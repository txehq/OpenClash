package engine

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/txehq/OpenClash/office/internal/rules"
	"github.com/txehq/OpenClash/office/internal/store"
)

// inspectTimeout bounds each look at the router while the daemon starts.
const inspectTimeout = 20 * time.Second

// Start takes over what the last process left. Whoever is online exactly as recorded stays
// online and is not touched; only their exit is checked again in the background. Everybody
// else is blocked before this returns. Then the operations that were cut off are continued,
// and every engineer is brought to their recorded state.
func (e *Engine) Start() error {
	if len(e.Backends.Missing()) > 0 {
		return nil // nothing can be looked at or continued; the journal waits
	}
	before := e.Store.Get()
	// first of all, and without writing: the disk may be full
	kept := e.takeOver(midOperation(before))
	for id := range kept {
		e.recheck(id)
	}
	var cutShort []string
	for id, op := range before.Ops {
		if op.State == store.Running {
			cutShort = append(cutShort, id)
		}
	}
	err := e.prepare(cutShort)
	if err == nil {
		e.carryOn(cutShort, kept)
		return nil
	}
	e.Logger.Error("the journal cannot be written; operations that were cut off wait for it", "error", e.scrub(err.Error()))
	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		for e.prepare(cutShort) != nil {
			select {
			case <-time.After(e.RetryEvery):
			case <-e.ctx.Done():
				return
			}
		}
		e.carryOn(cutShort, kept)
	}()
	return nil
}

// prepare marks the steps that have to run again.
func (e *Engine) prepare(cutShort []string) error {
	return e.Store.Update(func(s *store.State) error {
		for _, id := range cutShort {
			op := s.Ops[id]
			switch {
			case op == nil || op.State != store.Running:
			case !isShared(op.Kind):
				again(op)
			case op.Kind == officeAccess:
				// takeOver has set the stored list, so a step that was done is not any more
				for i := range op.Steps {
					op.Steps[i] = store.Step{Name: op.Steps[i].Name, State: store.Pending}
				}
			}
		}
		return nil
	})
}

// carryOn continues the operations that were cut off, then brings every engineer to their
// recorded state.
func (e *Engine) carryOn(cutShort []string, kept map[string]bool) {
	var left sync.WaitGroup
	for _, id := range cutShort {
		if op := e.Store.Get().Ops[id]; op != nil && op.State == store.Running {
			e.admit.Lock()
			now := e.Store.Get().Ops[id]
			if kinds[op.Kind].takesOver && now != nil && now.State == store.Running {
				e.locks.takeOver(op.Engineer, id)
			}
			e.admit.Unlock()
			left.Add(1)
			e.wg.Add(1)
			go func() { defer e.wg.Done(); defer left.Done(); e.run(id) }()
		}
	}
	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		left.Wait()
		if e.ctx.Err() != nil {
			return
		}
		for id := range e.Store.Get().Engineers {
			p := eng(e, id)
			if p == nil {
				continue
			}
			switch p.State {
			case store.Online:
				if kept[id] {
					continue
				}
				// takeOver closed it, or since then an operation that failed; any other
				// count means that it has been opened after that
				closed := e.closed.of(id)
				if err := e.reconcile(id, closed, false); !settled(err) {
					e.Logger.Warn("not reconciled yet", "engineer", id, "reason", e.scrub(err.Error()))
					e.reconcileLater(id, closed, false)
				}
			case store.Stopped, store.Suspended:
				e.keepBlocked(id)
			case store.Deleting: // its deletion failed and waits for a retry
				e.closeLater(id, 0)
			}
		}
	}()
}

// keepBlocked begins keep_blocked as soon as it can. takeOver has blocked the network already.
// Once the engineer is in another state there is nothing to do.
func (e *Engine) keepBlocked(engineer string) {
	begin := func() bool {
		_, err := e.Begin(engineer, "keep_blocked", "system", nil)
		return settled(err)
	}
	if begin() {
		return
	}
	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		for {
			select {
			case <-time.After(e.RetryEvery):
			case <-e.ctx.Done():
				return
			}
			if begin() {
				return
			}
		}
	}()
}

// midOperation names the engineers something was being done to when the last process ended.
func midOperation(s *store.State) map[string]bool {
	out := map[string]bool{}
	for _, op := range s.Ops {
		if op.State != store.Running {
			continue
		}
		if op.Engineer != "" {
			out[op.Engineer] = true
		}
		for _, st := range op.Steps {
			if _, engineer, ok := strings.Cut(st.Name, ":"); ok && st.State == store.Running {
				out[engineer] = true
			}
		}
	}
	return out
}

// takeOver decides for each engineer whether they stay as they are. It returns those who do;
// the others are blocked.
func (e *Engine) takeOver(inMiddle map[string]bool) map[string]bool {
	ctx, cancel := context.WithTimeout(e.ctx, inspectTimeout)
	access := e.ensureAccess(ctx)
	cancel()
	if access != nil { // it concerns everyone; open_network tries again
		e.Logger.Error("the office allow-list could not be set", "error", e.scrub(access.Error()))
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	kept := map[string]bool{}
	for id, p := range e.Store.Get().Engineers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			why := ""
			switch {
			case p.State != store.Online:
				why = "the state is " + p.State
			case inMiddle[id]:
				why = "an operation was running"
			case access != nil:
				why = "the office allow-list in force is not known"
			default:
				why = e.mismatch(p)
			}
			if why == "" {
				mu.Lock()
				kept[id] = true
				mu.Unlock()
				return
			}
			e.Logger.Info("blocked until it is checked", "engineer", id, "reason", why)
			if p.State == store.Online || p.State == store.SetupIncomplete {
				e.closeAfter(e.ctx, kind{serves: true}, id)
				return
			}
			err := e.alone(e.ctx, func(ctx context.Context) error { return e.Backends.Network.Block(ctx, p.Alloc) })
			if err != nil {
				e.Logger.Error("the network could not be blocked", "engineer", id, "error", e.scrub(err.Error()))
				e.closeLater(id, e.RetryEvery)
			}
		}()
	}
	wg.Wait()
	return kept
}

// mismatch says why an online engineer's network is not open exactly as recorded, or "".
// It only looks.
func (e *Engine) mismatch(p *store.Engineer) string {
	ctx, cancel := context.WithTimeout(e.ctx, inspectTimeout)
	defer cancel()
	unread := func(what string, err error) string { return what + " cannot be read: " + e.scrub(err.Error()) }
	switch {
	case p.Fault != "":
		return "it was unhealthy"
	case p.Opened == nil || e.BootID == "" || p.Opened.Boot != e.BootID:
		return "it was not opened since the router started"
	}
	open, err := e.Backends.Network.Inspect(ctx, p.Alloc)
	if err != nil {
		return unread("the network", err)
	}
	if !open {
		return "the network is not open"
	}
	run, err := e.Backends.Instances.Inspect(ctx, p.Alloc)
	if err != nil {
		return unread("the instance", err)
	}
	if run.Process == "" || run.Process != p.Opened.Process {
		return "the instance is another process"
	}
	if run.Config != p.Opened.Config {
		return "the instance runs another configuration"
	}
	if err := e.Backends.Instances.Healthy(ctx, p.Alloc); err != nil {
		return "the instance is not healthy: " + e.scrub(err.Error())
	}
	personal, err := e.Store.LoadRules(p.ID)
	if err != nil {
		return unread("the personal rules", err)
	}
	s := e.Store.Get()
	company := [][]rules.Rule{s.Company.Rules}
	for _, op := range s.Ops { // a change that goes on: this engineer may have its rules already
		if op.Kind == companyRules && op.State == store.Running && op.Company != nil {
			for _, st := range op.Steps {
				if st.Name == "apply:"+p.ID && st.State == store.Done {
					company = append(company, op.Company.Rules)
				}
			}
		}
	}
	for _, c := range company {
		same, err := e.Backends.Rules.InForce(ctx, p.Alloc, ruleSet(c, personal.Rules))
		if err != nil {
			return unread("the rules", err)
		}
		if same {
			return ""
		}
	}
	return "other rules are in force"
}

// recheck checks the exit of an engineer who was left online. It is no operation in the
// journal: it changes nothing unless it fails, and a restart in the middle of it must not
// count as one in the middle of a change.
func (e *Engine) recheck(engineer string) {
	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		select {
		case e.heavy <- struct{}{}:
			defer func() { <-e.heavy }()
		case <-e.ctx.Done():
			return
		}
		ctx, unlock, err := e.locks.acquire(e.ctx, engineer)
		if err != nil {
			return
		}
		defer unlock()
		if p := eng(e, engineer); p == nil || p.State != store.Online || p.Fault != "" {
			return
		}
		ip, err := e.exitIP(ctx, engineer)
		if e.ctx.Err() != nil || takenOver(ctx) {
			return
		}
		if err == nil {
			// only for the page: when it cannot be written, the network is as healthy as before
			err = e.Store.Update(func(s *store.State) error {
				if p := s.Engineers[engineer]; p != nil {
					p.ExitIP = ip
				}
				return nil
			})
			if err != nil {
				e.Logger.Warn("the exit address could not be written", "engineer", engineer, "error", e.scrub(err.Error()))
			}
			return
		}
		e.Logger.Warn("blocked: the exit check after the start failed", "engineer", engineer, "reason", e.explain(err, "step", "check_exit"))
		e.closeAfter(ctx, kind{serves: true}, engineer)
		e.setFault(engineer, "recheck failed at check_exit")
		e.reconcileLater(engineer, e.opened.of(engineer), true)
	}()
}

func (e *Engine) exitIP(ctx context.Context, engineer string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, e.StepTimeout)
	defer cancel()
	return e.Backends.Profiles.ExitIP(ctx, eng(e, engineer).Alloc)
}
