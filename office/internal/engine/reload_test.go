package engine_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/txehq/OpenClash/office/internal/backend"
	"github.com/txehq/OpenClash/office/internal/backend/fake"
	"github.com/txehq/OpenClash/office/internal/store"
)

// quiet fails when a network was closed since the calls were cleared.
func (r *rig) quiet() {
	r.t.Helper()
	for _, c := range r.calls() {
		if strings.HasPrefix(c, "Gate.Close") {
			r.t.Errorf("%s was called: %v", c, r.calls())
		}
	}
}

// profile says which profiles the instance has and runs.
func (r *rig) profile(id string) (out fake.Instance) {
	r.instance(id, func(i *fake.Instance) { out = *i })
	return out
}

func last(o *store.Op) (out store.Step) {
	for _, st := range o.Steps {
		if st.State != store.Pending {
			out = st
		}
	}
	return out
}

// A reload that fails anywhere costs nobody a moment of their network.
func TestFailedReloadInterruptsNobody(t *testing.T) {
	once := func(call string, skip int32) func(*rig, string) {
		return func(r *rig, _ string) {
			var n atomic.Int32
			r.router.Before = func(_ context.Context, c string, _ int) error {
				if c == call && n.Add(1) == skip+1 {
					return &backend.Error{Message: "broken on purpose"}
				}
				return nil
			}
		}
	}
	for name, harm := range map[string]func(r *rig, id string){
		"the link cannot be fetched":   once("Profiles.Prepare", 0),
		"the core refuses the profile": once("Instances.Load", 0),
		"the core cannot be looked at": once("Instances.Inspect", 0),
		"the rules are not in force": func(r *rig, id string) {
			n := r.st.Get().Engineers[id].Alloc.Instance
			r.router.Before = func(_ context.Context, call string, _ int) error {
				if call == "Rules.InForce" { // as long as the new profile is loaded
					r.router.Edit(func(w *fake.World) {
						if i := w.Instances[n]; i.Loaded == i.New {
							i.Rules.Personal = rule("odd.example.com")
						}
					})
				}
				return nil
			}
		},
		"the exit does not work":         func(r *rig, id string) { r.instance(id, func(i *fake.Instance) { i.Bad = i.Made + 1 }) },
		"the profile cannot be kept":     once("Profiles.Keep", 0),
		"the core cannot be seen later":  once("Instances.Inspect", 1),
		"the core cannot be seen at end": once("Instances.Inspect", 2),
		"the load is cut off": func(r *rig, id string) {
			n := r.st.Get().Engineers[id].Alloc.Instance
			var done atomic.Bool
			r.router.Around = func(ctx context.Context, call string, _ int, land func(context.Context) error) error {
				err := land(ctx)
				if call == "Instances.Load" && !done.Swap(true) {
					r.router.Edit(func(w *fake.World) { w.Instances[n].Torn = true })
					return errors.New("cut off")
				}
				return err
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := open(t, t.TempDir(), true)
			r.e.CheckEvery = time.Minute
			id := r.create("Alex", false)
			r.router.Edit(func(w *fake.World) { w.Calls = nil })
			harm(r, id)
			st := last(r.want(r.do(id, "reload"), store.Failed))
			r.router.Before, r.router.Around = nil, nil
			r.quiet()
			r.consistent()
			if i := r.profile(id); i.Loaded != i.Working || i.Working == i.Bad || i.Torn || i.Starts != 1 {
				t.Errorf("it runs %+v", i)
			}
			eng := r.st.Get().Engineers[id]
			if !strings.Contains(st.Message, "not interrupted") && !strings.Contains(st.Message, "stayed open") || eng.Warning == "" || eng.Fault != "" {
				t.Errorf("step %+v, warning %q, fault %q", st, eng.Warning, eng.Fault)
			}
			r.want(r.do(id, "reload"), store.Done)
			r.quiet()
			if i := r.profile(id); i.Loaded != i.Made || i.Working != i.Made || r.st.Get().Engineers[id].Warning != "" {
				t.Errorf("after a good one it runs %+v, warning %q", i, r.st.Get().Engineers[id].Warning)
			}
		})
	}
}

// A core refuses new connections for a moment while it applies a profile. That is no reason to
// call the profile bad, nor to close the network.
func TestPauseAfterALoadIsNoFailure(t *testing.T) {
	r := open(t, t.TempDir(), false)
	r.e.CheckEvery, r.e.PauseLimit = 10*time.Millisecond, 5*time.Second
	var until, loads, refused atomic.Int64
	r.router.Before = func(_ context.Context, call string, _ int) error {
		switch call {
		case "Instances.Load":
			loads.Add(1)
			until.Store(time.Now().Add(15 * time.Millisecond).UnixNano())
		case "Instances.Healthy", "Rules.InForce", "Profiles.ExitIP":
			if time.Now().UnixNano() < until.Load() {
				refused.Add(1)
				return errors.New("connection refused")
			}
		}
		return nil
	}
	if err := r.e.Start(); err != nil {
		t.Fatal(err)
	}
	id := r.create("Alex", false)
	r.want(r.do(id, "reload"), store.Done)
	r.consistent()
	if loads.Load() != 1 || refused.Load() == 0 {
		t.Errorf("%d loads, %d refused", loads.Load(), refused.Load())
	}
}

// A new profile that is the same as the working one, but the rules did not go in with it: what
// runs looks like the working profile, and still it is loaded again.
func TestFailedReloadDoesNotTrustTheProfileAlone(t *testing.T) {
	r := open(t, t.TempDir(), true)
	id := r.create("Alex", false)
	n := r.st.Get().Engineers[id].Alloc.Instance
	var loads atomic.Int32
	r.router.Around = func(ctx context.Context, call string, _ int, land func(context.Context) error) error {
		if call != "Instances.Load" || loads.Add(1) > 1 {
			return land(ctx)
		}
		r.router.Edit(func(w *fake.World) { w.Instances[n].Rules.Personal = rule("odd.example.com") })
		return errors.New("the rules did not arrive")
	}
	r.router.Edit(func(w *fake.World) { w.Calls = nil })
	r.want(r.do(id, "reload"), store.Failed)
	r.quiet()
	r.consistent()
	if loads.Load() != 2 {
		t.Errorf("%d loads, want the working profile loaded again", loads.Load())
	}
}

// Company rules are for everyone or nobody, so nothing else puts rules into a core meanwhile, and
// they wait for whatever does.
func TestReloadAndCompanyRulesExcludeEachOther(t *testing.T) {
	r := open(t, t.TempDir(), true)
	id := r.create("Alex", false)
	hold := func(call string) (reached, goOn chan struct{}) {
		reached, goOn = make(chan struct{}), make(chan struct{})
		var done atomic.Bool
		r.router.Around = func(ctx context.Context, c string, _ int, land func(context.Context) error) error {
			if c == call && !done.Swap(true) {
				close(reached)
				<-goOn
			}
			return land(ctx)
		}
		return reached, goOn
	}
	reached, goOn := hold("Rules.Apply")
	op, err := r.e.SetCompanyRules("admin", 0, rule("one.example.com"))
	if err != nil {
		t.Fatal(err)
	}
	<-reached
	_, err = r.e.Begin(id, "reload", "admin", nil)
	wantCode(t, err, "busy")
	_, err = r.e.ReloadAll("admin")
	wantCode(t, err, "busy")
	close(goOn)
	r.want(op, store.Done)
	r.idle()

	reached, goOn = hold("Instances.Load")
	op = r.do(id, "reload")
	<-reached
	_, err = r.e.SetCompanyRules("admin", 1, rule("two.example.com"))
	wantCode(t, err, "busy")
	close(goOn)
	r.want(op, store.Done)
	r.consistent()
}

// The core is replaced while the new profile is checked, and the new core runs the working one. Its
// good answers say nothing about the new profile.
func TestReplacedCoreDoesNotVouchForTheNewProfile(t *testing.T) {
	for _, call := range []string{"Instances.Healthy", "Rules.InForce", "Profiles.ExitIP"} {
		r := open(t, t.TempDir(), true)
		id := r.create("Alex", false)
		n := r.st.Get().Engineers[id].Alloc.Instance
		var done atomic.Bool
		r.router.Before = func(_ context.Context, c string, _ int) error {
			if c == call {
				r.router.Edit(func(w *fake.World) {
					if i := w.Instances[n]; i.Loaded == i.Bad && !done.Swap(true) {
						i.Starts++
						i.Loaded = i.Working
					}
				})
			}
			return nil
		}
		r.instance(id, func(i *fake.Instance) { i.Bad = i.Made + 1 })
		r.want(r.do(id, "reload"), store.Failed)
		r.idle()
		r.consistent()
		if i := r.profile(id); !done.Load() || i.Working == i.Bad || i.Loaded != i.Working {
			t.Errorf("%s: replaced %v, it runs %+v", call, done.Load(), i)
		}
	}
}

// The core had to restart, and then the network cannot be opened. Going back takes no restart, but
// the network has to be opened all the same.
func TestFailedOpeningAfterAReloadIsRepeated(t *testing.T) {
	r := open(t, t.TempDir(), true)
	r.e.RetryEvery = 20 * time.Millisecond
	id := r.create("Alex", false)
	r.instance(id, func(i *fake.Instance) { i.Stiff = i.Loaded })
	var failed atomic.Bool
	r.router.Before = func(_ context.Context, call string, _ int) error {
		if call == "Gate.Open" && !failed.Swap(true) {
			return errors.New("nft does not answer")
		}
		return nil
	}
	r.want(r.do(id, "reload"), store.Failed)
	eventually(t, "open again", func() bool { return r.openNet(id) })
	r.idle()
	r.consistent()
}

// The disk fills up at the end of a reload. The network stays open, and the core is still watched.
func TestCoreIsWatchedOnAFullDisk(t *testing.T) {
	dir := t.TempDir()
	r := open(t, dir, false)
	r.e.RetryEvery, r.e.CheckEvery = 20*time.Millisecond, 20*time.Millisecond
	full := make(chan func(), 1)
	var armed atomic.Bool
	r.router.Before = func(_ context.Context, call string, _ int) error {
		if call == "Profiles.Keep" && armed.Swap(false) {
			full <- breakDisk(t, dir)
		}
		return nil
	}
	if err := r.e.Start(); err != nil {
		t.Fatal(err)
	}
	id := r.create("Alex", false)
	armed.Store(true)
	op := r.do(id, "reload")
	repair := <-full
	time.Sleep(100 * time.Millisecond)
	if !r.openNet(id) {
		t.Error("a full disk cut off a healthy engineer")
	}
	r.instance(id, func(i *fake.Instance) { i.Running = false })
	eventually(t, "closed", func() bool { return !r.openNet(id) })
	repair()
	r.want(op, store.Failed)
	eventually(t, "open again", func() bool { return r.openNet(id) && r.st.Get().Engineers[id].Fault == "" })
	r.idle()
	r.consistent()
}

// The link gives the same profile again, and its exit has stopped working.
func TestUnchangedProfileThatFailsIsNotCalledWell(t *testing.T) {
	r := open(t, t.TempDir(), true)
	id := r.create("Alex", false)
	r.instance(id, func(i *fake.Instance) { i.Same = true })
	r.fail("Profiles.ExitIP", "no answer")
	st := last(r.want(r.do(id, "reload"), store.Failed))
	if r.openNet(id) || r.st.Get().Engineers[id].Fault == "" {
		t.Errorf("open %v, step %+v", r.openNet(id), st)
	}
}

// What the running core cannot take in place interrupts, and the result says so.
func TestReloadThatNeedsARestartSaysSo(t *testing.T) {
	r := open(t, t.TempDir(), true)
	id := r.create("Alex", false)
	r.stiff(id)
	o := r.want(r.do(id, "reload"), store.Done)
	if m := o.Steps[1].Message; !strings.Contains(m, "was interrupted") {
		t.Errorf("message %q", m)
	}
	r.consistent()
	if i := r.profile(id); i.Starts != 2 || i.Loaded != i.Made || i.Working != i.Made {
		t.Errorf("it runs %+v", i)
	}
	r.instance(id, func(i *fake.Instance) { i.Bad = i.Made + 1 })
	st := last(r.want(r.do(id, "reload"), store.Failed))
	if !strings.Contains(st.Message, "was interrupted") || !r.openNet(id) {
		t.Errorf("open %v, message %q", r.openNet(id), st.Message)
	}
	if i := r.profile(id); i.Loaded != i.Working || i.Working == i.Bad {
		t.Errorf("it runs %+v", i)
	}
	r.consistent()
}

// When the last working profile does not work any more either, the network closes until it does.
func TestReloadThatCannotGoBackBlocks(t *testing.T) {
	r := open(t, t.TempDir(), true)
	r.e.RetryEvery = 20 * time.Millisecond
	id := r.create("Alex", false)
	r.fail("Profiles.ExitIP", "no answer")
	st := last(r.want(r.do(id, "reload"), store.Failed))
	if r.openNet(id) || !strings.Contains(st.Message, "blocked") || r.st.Get().Engineers[id].Fault == "" {
		t.Errorf("open %v, step %+v", r.openNet(id), st)
	}
	r.fail("Profiles.ExitIP", "")
	eventually(t, "open again", func() bool { return r.openNet(id) && r.st.Get().Engineers[id].Fault == "" })
	r.consistent()
}

// The core dies while the new profile is fetched, which takes long and even ignores its limit. The
// network closes meanwhile.
func TestCoreThatDiesDuringAReloadIsNoticed(t *testing.T) {
	for _, all := range []bool{false, true} {
		r := open(t, t.TempDir(), false)
		r.e.CheckEvery = 20 * time.Millisecond
		var armed atomic.Bool
		stuck, goOn := make(chan struct{}), make(chan struct{})
		r.router.Before = func(_ context.Context, call string, _ int) error {
			if call == "Profiles.Prepare" && armed.Swap(false) {
				close(stuck)
				<-goOn
			}
			return nil
		}
		if err := r.e.Start(); err != nil {
			t.Fatal(err)
		}
		id := r.create("Alex", false)
		armed.Store(true)
		var op string
		if all {
			var err error
			if op, err = r.e.ReloadAll("admin"); err != nil {
				t.Fatal(err)
			}
		} else {
			op = r.do(id, "reload")
		}
		<-stuck
		r.instance(id, func(i *fake.Instance) { i.Running = false })
		eventually(t, "closed", func() bool { return !r.openNet(id) })
		close(goOn)
		if st := last(r.want(op, store.Failed)); !strings.Contains(st.Message, "was interrupted") {
			t.Errorf("message %q", st.Message)
		}
		r.idle()
		r.consistent()
	}
}

// The daemon is killed in a reload. The next one finds the network open and leaves it so, whatever
// the core has loaded, and carries the reload out.
func TestKillInAReloadInterruptsNobody(t *testing.T) {
	for _, all := range []bool{false, true} {
		for _, call := range []string{"Profiles.Prepare", "Instances.Load", "Profiles.ExitIP", "Profiles.Keep"} {
			t.Run(call, func(t *testing.T) {
				t.Parallel()
				dir, ids := killedDuring(t, call, func(r *rig, id string) {
					if !all {
						r.do(id, "reload")
					} else if _, err := r.e.ReloadAll("admin"); err != nil {
						t.Error(err)
					}
				})
				r := open(t, dir, true)
				r.idle()
				r.quiet()
				r.consistent()
				if i := r.profile(ids[1]); i.Loaded != i.Made || i.Working != i.Made || i.Starts != 1 {
					t.Errorf("it runs %+v", i)
				}
				for _, o := range r.st.Get().Ops {
					if o.State != store.Done {
						t.Errorf("%s is %s: %+v", o.Kind, o.State, o.Steps)
					}
				}
			})
		}
	}
}

// A core that runs something nobody recorded, without a reload, is not trusted.
func TestOtherConfigurationIsNoticed(t *testing.T) {
	r := open(t, t.TempDir(), false)
	r.e.CheckEvery = 20 * time.Millisecond
	if err := r.e.Start(); err != nil {
		t.Fatal(err)
	}
	id := r.create("Alex", false)
	r.router.Edit(func(w *fake.World) { w.Calls = nil })
	r.instance(id, func(i *fake.Instance) { i.Loaded = 99 })
	eventually(t, "closed", func() bool { return slices.Contains(r.calls(), r.call("Gate.Close", id)) })
	r.idle()
	r.consistent()
	if i := r.profile(id); i.Loaded != i.Working {
		t.Errorf("it runs %+v", i)
	}
}

// A bad profile failed its checks, and the way back to the working one is interrupted. The reload begins
// at its first step then: a check of the old profile says nothing about the new one.
func TestInterruptedWayBackKeepsNoBadProfile(t *testing.T) {
	r := open(t, t.TempDir(), false)
	var armed atomic.Bool
	id := ""
	loads := atomic.Int32{}
	r.router.Around = func(ctx context.Context, call string, _ int, land func(context.Context) error) error {
		err := land(ctx)
		if call == "Instances.Load" && armed.Load() && loads.Add(1) == 2 { // the first was the new one
			r.e.Redo(id)
		}
		return err
	}
	if err := r.e.Start(); err != nil {
		t.Fatal(err)
	}
	id = r.create("Alex", false)
	r.instance(id, func(i *fake.Instance) { i.Bad = i.Made + 1 })
	armed.Store(true)
	op := r.do(id, "reload")
	eventually(t, "the end of the reload", func() bool { return r.st.Get().Ops[op].State != store.Running })
	r.instance(id, func(i *fake.Instance) {
		if i.Working == i.Bad {
			t.Error("the bad profile was kept")
		}
	})
}
