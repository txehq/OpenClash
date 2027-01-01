package engine

import (
	"context"
	"slices"
	"strings"
	"sync"

	"github.com/txehq/OpenClash/office/internal/backend"
	"github.com/txehq/OpenClash/office/internal/rules"
	"github.com/txehq/OpenClash/office/internal/store"
)

// Start takes over what the last process left. Whoever is online exactly as recorded stays
// online and is not touched; only their exit is checked again in the background. For everybody
// else the gate is closed before this returns, or that failed or took too long. Nothing is
// written before: the disk may be full. From then on every worker does what it always does.
func (e *Engine) Start() error {
	if len(e.Backends.Missing()) > 0 {
		return nil // nothing can be looked at or continued; the journal waits
	}
	s := e.Store.Get()
	e.startAccess()
	e.startControl()
	middle := midOperation(s)
	var ready sync.WaitGroup
	for id, p := range s.Engineers {
		w := e.addWorker(p)
		if p.State == store.Suspended || p.State == store.Deleting {
			w.off = wifiUnknown
		}
		for _, op := range running(s, id) {
			w.found = op.ID
		}
		why := ""
		switch {
		case p.State != store.Online:
			why = "the state is " + p.State
		case middle[id]:
			why = "an operation was running"
		case p.Fault != "":
			why = "it was unhealthy"
		case p.Opened == nil || e.BootID == "" || p.Opened.Boot != e.BootID:
			why = "it was not opened since the router started"
		}
		looked := make(chan struct{})
		w.looked = sync.OnceFunc(func() { close(looked) })
		if why != "" {
			e.Logger.Info("blocked until it is checked", "engineer", id, "reason", why)
			w.gate.close(shutTo(p))
			w.looked()
		}
		w.start()
		ready.Go(func() {
			ctx, cancel := context.WithTimeout(e.ctx, startLimit)
			defer cancel()
			select {
			case <-looked:
			case <-ctx.Done():
				if e.ctx.Err() == nil {
					e.Logger.Warn("blocked until it is checked", "engineer", id, "reason", "looking at it takes too long")
					w.redo()
				}
			}
			if epoch, shut := w.gate.now(); shut {
				ctx, cancel := context.WithTimeout(e.ctx, gateLimit)
				defer cancel()
				_, _ = w.gate.closeAt(ctx, epoch, backend.PortalOnly) // the gate logs a failure, and repeats it
			}
		})
	}
	for _, op := range running(s, "") {
		if op.Kind != officeAccess && op.Kind != controlProfile {
			e.launchShared(op.ID)
		}
	}
	ready.Wait()
	return nil
}

// midOperation names the engineers something was being done to when the last process ended. A
// reload does not count: it leaves the network open, and serve sees which profile is loaded.
func midOperation(s *store.State) map[string]bool {
	out := map[string]bool{}
	for _, op := range s.Ops {
		if op.State != store.Running || kinds[op.Kind].gentle || op.Kind == reloadAll {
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

// otherConfig is the one mismatch that a reload leaves when it is cut off.
const otherConfig = "the instance runs another configuration"

// reloading says that a reload of an engineer has begun and not ended.
func reloading(s *store.State, id string) bool {
	for _, op := range s.Ops {
		if op.State == store.Running && (kinds[op.Kind].gentle && op.Engineer == id ||
			op.Kind == reloadAll && slices.ContainsFunc(op.Steps, func(st store.Step) bool { return st.Name == "reload:"+id && st.State == store.Running })) {
			return true
		}
	}
	return false
}

func (e *Engine) accessOf(ctx context.Context, p *store.Engineer) (backend.Access, error) {
	return look(e, ctx, readLimit, "State", p.Alloc.Instance, e.Backends.Gate.State, p.Alloc)
}

// mismatch says why an online engineer's network is not open exactly as recorded, or "".
// It only looks.
func (e *Engine) mismatch(ctx context.Context, p *store.Engineer) string {
	ctx, cancel := context.WithTimeout(ctx, readLimit)
	defer cancel()
	unread := func(what string, err error) string { return what + " cannot be read: " + e.scrub(err.Error()) }
	if err := waitFor(ctx, &e.access); err != nil {
		return "the office allow-list in force is not known"
	}
	b := e.Backends
	if access, err := e.accessOf(ctx, p); err != nil {
		return unread("the gate", err)
	} else if access != backend.Open {
		return "the gate is " + access.String()
	}
	if ok, err := look(e, ctx, readLimit, "Network", p.Alloc.Instance, b.Network.Inspect, p.Alloc); err != nil {
		return unread("the network", err)
	} else if !ok {
		return "the network is not as it should be"
	}
	run, err := look(e, ctx, readLimit, "Inspect", p.Alloc.Instance, b.Instances.Inspect, p.Alloc)
	switch {
	case err != nil:
		return unread("the instance", err)
	case p.Opened == nil || run.Process == "" || run.Process != p.Opened.Process:
		return "the instance is another process"
	}
	if err := e.healthy(ctx, readLimit, p); err != nil {
		return "the instance is not healthy: " + e.scrub(err.Error())
	}
	personal, err := e.Store.LoadRules(p.ID)
	if err != nil {
		return unread("the personal rules", err)
	}
	s := e.Store.Get()
	company := [][]rules.Rule{s.Company.Rules}
	for _, op := range running(s, "") { // a change that goes on: this engineer may have its rules already
		if op.Kind == companyRules && op.Company != nil {
			company = append(company, op.Company.Rules)
		}
	}
	for _, c := range company {
		same, err := look(e, ctx, readLimit, "InForce", p.Alloc.Instance, func(ctx context.Context, want rules.Set) (bool, error) {
			return b.Rules.InForce(ctx, p.Alloc, want)
		}, ruleSet(c, personal.Rules))
		if err != nil {
			return unread("the rules", err)
		}
		if same && (run.Config == "" || run.Config != p.Opened.Config) {
			return otherConfig // and that is all
		}
		if same {
			return ""
		}
	}
	return "other rules are in force"
}
