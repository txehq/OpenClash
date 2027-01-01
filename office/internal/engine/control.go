package engine

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/txehq/OpenClash/office/internal/backend"
	"github.com/txehq/OpenClash/office/internal/numbering"
	"github.com/txehq/OpenClash/office/internal/rules"
	"github.com/txehq/OpenClash/office/internal/secret"
	"github.com/txehq/OpenClash/office/internal/store"
)

// control is the keeper of the control instance, which serves nobody: it has no network, no gate and
// no rules. One goroutine changes its profile, starts it after a boot and brings it back when it
// dies. While it is down everyone who follows keeps their last choices.
type control struct {
	wake chan struct{}
	good bool // it was found on the working profile; only its goroutine uses this
}

func (c *control) again() {
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

// holdControl is for whoever changes something on the control instance. One at a time may.
func (e *Engine) holdControl() (free func(), err error) {
	turn := e.turn("change the control instance", 0)
	select {
	case turn <- struct{}{}:
		return func() { <-turn }, nil
	case <-e.ctx.Done():
		return nil, errShutdown
	}
}

// SetControlProfile gives the control instance a subscription link, and sets the instance up when
// there is none. Like an engineer's, the link is stored once its profile has passed the checks.
func (e *Engine) SetControlProfile(ctx context.Context, by string, link secret.Text) (string, error) {
	if err := goodLink(link); err != nil {
		return "", err
	}
	if err := e.ready(); err != nil {
		return "", err
	}
	var take func(*store.State, bool) (numbering.Alloc, error)
	// while nothing was made with the numbers, they are given out anew, by the settings of now
	open := func(s *store.State) bool { return s.Control == nil || s.Control.Reserved }
	if open(e.Store.Get()) {
		var err error
		if take, err = e.slots(ctx); err != nil {
			return "", err
		}
	}
	return e.BeginShared(controlProfile, by, func(s *store.State, op *store.Op) error {
		if open(s) {
			if take == nil {
				return refuse(http.StatusConflict, "busy", "another change is running; try again when it has finished")
			}
			a, err := take(s, true)
			if err != nil {
				return err
			}
			s.Control = &a
		}
		op.Link = link
		for _, name := range []string{"create_instance", "prepare_profile", "load_profile", "check_profile", "keep_profile"} {
			op.Steps = append(op.Steps, store.Step{Name: name, State: store.Pending})
		}
		return nil
	})
}

// ControlState says how the control instance is: not_set_up, online or unhealthy.
func (e *Engine) ControlState(ctx context.Context) (state string, p store.ControlProfile) {
	s := e.Store.Get()
	if s.Control == nil || s.Profile.Subscription == "" {
		return "not_set_up", s.Profile
	}
	if len(e.Backends.Missing()) > 0 || s.Profile.Fault != "" || e.controlAnswers(ctx, *s.Control) != nil {
		return store.Unhealthy, s.Profile
	}
	return store.Online, s.Profile
}

func (e *Engine) controlAnswers(ctx context.Context, a numbering.Alloc) error {
	_, err := look(e, ctx, readLimit, "Healthy", a.Instance, func(ctx context.Context, a numbering.Alloc) (struct{}, error) {
		return struct{}{}, e.Backends.Instances.Healthy(ctx, a)
	}, a)
	return err
}

func (e *Engine) startControl() {
	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		for e.ctx.Err() == nil {
			e.rest(e.control.wake, e.keepControl())
		}
	}()
}

// keepControl carries out a change of the profile and sees to it that the core runs. It returns when
// to look again, like turn.
func (e *Engine) keepControl() time.Duration {
	free, err := e.holdControl()
	if err != nil {
		return -1
	}
	defer free()
	if err := e.settleControl(); err != nil {
		return e.RetryEvery
	}
	for _, op := range running(e.Store.Get(), "") {
		if op.Kind == controlProfile {
			e.changeControl(op)
		}
	}
	s := e.Store.Get()
	if e.ctx.Err() != nil || s.Control == nil {
		return -1
	}
	if s.Profile.Subscription == "" {
		// no profile was ever accepted, so no core may run, whoever has started it
		if s.Control.Reserved {
			return -1
		}
		run, err := look(e, e.ctx, readLimit, "Inspect", s.Control.Instance, e.Backends.Instances.Inspect, *s.Control)
		if err == nil && run.Process == "" || e.stopControl() {
			return -1
		}
		return e.RetryEvery
	}
	a, fault := *s.Control, ""
	if !e.control.good || e.controlAnswers(e.ctx, a) != nil {
		// one that runs on the working profile after all is left alone by this
		err := e.heavy(e.ctx, func(ctx context.Context) error { return do(e, ctx, e.Backends.Instances.Start, a) })
		if e.ctx.Err() != nil {
			return -1
		}
		if e.control.good = err == nil; err != nil {
			fault = "it cannot be started: " + e.explain(err, "instance", a.Instance)
		}
	}
	if fault != s.Profile.Fault {
		if fault != "" {
			e.Logger.Warn("the control instance is down", "reason", fault)
		}
		if err := e.Store.Update(func(s *store.State) error { s.Profile.Fault = fault; return nil }); err != nil {
			e.Logger.Error("the state could not be written", "error", e.scrub(err.Error()))
			return e.RetryEvery
		}
	}
	if fault != "" {
		return e.RetryEvery
	}
	return e.CheckEvery
}

// settleControl is settleLink for the control instance.
func (e *Engine) settleControl() error {
	s := e.Store.Get()
	link := s.Profile.Keeping
	if link == "" || s.Control == nil {
		return nil
	}
	err := do(e, e.ctx, e.Backends.Profiles.Keep, *s.Control)
	if e.ctx.Err() != nil {
		return errShutdown
	}
	if err != nil {
		e.Logger.Warn("a profile could not be kept; the control instance's old link stays", "error", e.scrub(err.Error()))
	}
	return e.Store.Update(func(s *store.State) error {
		if s.Profile.Keeping = ""; err == nil {
			s.Profile.Subscription = link
		}
		return nil
	})
}

// stopControl stops the control instance, unless it was never made.
func (e *Engine) stopControl() (ok bool) {
	a := *e.Store.Get().Control
	if a.Reserved {
		return true
	}
	err := do(e, e.ctx, e.Backends.Instances.Stop, a)
	if err != nil {
		e.Logger.Warn("the control instance could not be stopped", "error", e.scrub(err.Error()))
	}
	return err == nil
}

// changeControl tries a new link. Each step can be repeated, so after a restart of the daemon it
// begins anew. Nobody's traffic passes here, so the core may restart at any time.
func (e *Engine) changeControl(op *store.Op) {
	e.Hook("run " + op.Kind)
	s := e.Store.Get()
	a, b, first := *s.Control, e.Backends.Instances, s.Profile.Subscription == ""
	a.Reserved = false // for the parts it is theirs from now on
	core, exit, touched := "", "", false
	inspect := func() (backend.Running, error) {
		return look(e, e.ctx, readLimit, "Inspect", a.Instance, b.Inspect, a)
	}
	keep := func() error { return do(e, e.ctx, e.Backends.Profiles.Keep, a) }
	start := func(fn func(context.Context, numbering.Alloc) error) error {
		err := e.heavy(e.ctx, func(ctx context.Context) error { return do(e, ctx, fn, a) })
		if err == nil {
			var run backend.Running
			run, err = inspect()
			core = run.Process
		}
		return err
	}
	load := func(v backend.Version) error {
		run, err := inspect()
		if err == nil && run.Process != "" {
			core = run.Process
			err = e.heavy(e.ctx, func(ctx context.Context) error {
				return do(e, ctx, func(ctx context.Context, v backend.Version) error { return b.Load(ctx, a, v, rules.Set{}) }, v)
			})
			if err == nil || !errors.Is(err, backend.ErrRestart) {
				return err
			}
		}
		return start(func(ctx context.Context, a numbering.Alloc) error { return b.Restart(ctx, a, v) })
	}
	check := func() error {
		before, err := inspect()
		if err == nil {
			err = e.patient(e.ctx, func() error { return e.controlAnswers(e.ctx, a) })
		}
		if err == nil {
			err = e.patient(e.ctx, func() (err error) {
				exit, err = look(e, e.ctx, e.StepTimeout, "ExitIP", a.Instance, e.Backends.Profiles.ExitIP, a)
				return err
			})
		}
		if err != nil {
			return err
		}
		after, err := inspect()
		if err == nil && (core == "" || before.Process != core || after != before || after.Config == "") {
			err = errDown // another core may have answered
		}
		return err
	}
	step := map[string]func() error{
		"create_instance": func() error {
			if first {
				if err := e.claim(e.ctx, *s.Control); err != nil {
					return err
				}
			}
			return do(e, e.ctx, b.Ensure, a)
		},
		"prepare_profile": func() error {
			return e.heavy(e.ctx, func(ctx context.Context) error {
				return do(e, ctx, func(ctx context.Context, link secret.Text) error { return e.Backends.Profiles.Prepare(ctx, a, link) }, op.Link)
			})
		},
		"load_profile": func() error {
			touched, e.control.good = true, false
			if !first {
				return load(backend.New)
			}
			if err := keep(); err != nil { // there is nothing to go back to
				return err
			}
			return start(b.Start)
		},
		"check_profile": check,
		"keep_profile": func() error {
			if first { // it was kept before the start
				return nil
			}
			write := func(link secret.Text) error {
				return e.Store.Update(func(s *store.State) error { s.Profile.Keeping = link; return nil })
			}
			if err := write(op.Link); err != nil {
				return err
			}
			err := keep()
			if err != nil {
				_ = e.persist(func() error { return write("") })
			}
			return err
		},
	}
	text, at := "", 0
	for i, st := range op.Steps {
		at = i
		err := e.updateOp(op.ID, func(_ *store.State, o *store.Op) {
			for j := range o.Steps {
				switch {
				case j < i:
					o.Steps[j] = store.Step{Name: o.Steps[j].Name, State: store.Done}
				case j == i:
					o.Steps[j] = store.Step{Name: st.Name, State: store.Running}
				default:
					o.Steps[j] = store.Step{Name: o.Steps[j].Name, State: store.Pending}
				}
			}
		})
		if err != nil {
			text = "the state could not be written"
			break
		}
		e.Hook("before step " + st.Name)
		err = step[st.Name]()
		e.Hook("after step " + st.Name)
		if e.ctx.Err() != nil {
			return // continued at the next start
		}
		if err != nil {
			text = e.explain(err, "operation", op.Kind, "step", st.Name)
			break
		}
	}
	switch {
	case text == "":
	case first:
		text += "; the control instance is not set up"
		e.stopControl() // also what was started before a crash; keepControl repeats it
	case touched:
		// in place, if possible, so that the choices stay. If not, keepControl starts it again.
		if err := load(backend.Working); err == nil && e.patient(e.ctx, func() error { return e.controlAnswers(e.ctx, a) }) == nil {
			e.control.good = true
			text += "; the last working profile is back"
		} else {
			text += "; the last working profile is being started again"
		}
	default:
		text += "; the control instance was not changed"
	}
	if e.ctx.Err() != nil {
		return
	}
	_ = e.persist(func() error {
		return e.finish(op.ID, func(s *store.State, o *store.Op) {
			if text != "" {
				o.Steps[at].State, o.Steps[at].Message, o.State = store.Failed, text, store.Failed
				return
			}
			o.Steps[at].State, o.State = store.Done, store.Done
			s.Profile = store.ControlProfile{Subscription: o.Link, ExitIP: exit}
		})
	})
	e.control.good = e.control.good || text == ""
}
