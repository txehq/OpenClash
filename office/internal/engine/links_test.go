package engine_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/txehq/OpenClash/office/internal/backend"
	"github.com/txehq/OpenClash/office/internal/backend/fake"
	"github.com/txehq/OpenClash/office/internal/engine"
	"github.com/txehq/OpenClash/office/internal/live"
	"github.com/txehq/OpenClash/office/internal/numbering"
	"github.com/txehq/OpenClash/office/internal/secret"
	"github.com/txehq/OpenClash/office/internal/store"
)

const newLink = "https://other.example.net/feed/n3wtok-Beta-1a2b3c?key=an0therQuery"

func (r *rig) changeLink(id string, l secret.Text) string {
	r.t.Helper()
	op, err := r.e.ChangeSubscription(id, "admin", l)
	if err != nil {
		r.t.Fatal(err)
	}
	return op
}

func (r *rig) clear() { r.router.Edit(func(w *fake.World) { w.Calls = nil }) }

func (r *rig) link(id string) string { return r.st.Get().Engineers[id].Subscription.Reveal() }

// noLinks looks for a link that only an operation still holds, and for either link in what is logged.
func (r *rig) noLinks() {
	r.t.Helper()
	for _, o := range r.st.Get().Ops {
		if o.Link != "" && o.State != store.Failed {
			r.t.Errorf("%s is %s and still holds a link", o.Kind, o.State)
		}
		for _, st := range o.Steps {
			if strings.Contains(st.Message, "n3wtok") {
				r.t.Errorf("a step quotes the link: %s", st.Message)
			}
		}
	}
	all := r.log.String()
	for _, e := range entries(r.t, r) {
		all += e.Action + e.By + e.Who + e.Result
	}
	for _, s := range []string{"n3wtok", "an0therQuery", "tok3n", "s3cretQuery"} {
		if strings.Contains(all, s) {
			r.t.Errorf("a log holds %q", s)
		}
	}
}

// A link that works replaces the old one without an interruption. One that does not leaves the
// link and the profile as they were.
func TestChangeOfSubscription(t *testing.T) {
	r := open(t, t.TempDir(), true)
	id := r.create("Alex", false)
	r.clear()
	r.want(r.changeLink(id, newLink), store.Done)
	r.quiet()
	if p := r.profile(id); r.link(id) != newLink || p.Working != 2 || p.Loaded != 2 {
		t.Errorf("link changed: %v, %+v", r.link(id) == newLink, p)
	}
	for _, step := range []string{"Profiles.Prepare", "Instances.Load", "Profiles.Keep", "a bad profile"} {
		r.clear()
		if step == "a bad profile" {
			r.instance(id, func(i *fake.Instance) { i.Bad = i.Made + 1 })
		} else {
			var once atomic.Bool
			r.router.Before = func(_ context.Context, call string, _ int) error {
				if call == step && !once.Swap(true) {
					return &backend.Error{Message: "no luck with " + link}
				}
				return nil
			}
		}
		op := r.want(r.changeLink(id, link), store.Failed)
		r.quiet()
		p := r.profile(id)
		if r.link(id) != newLink || p.Working != 2 || p.Loaded != 2 || !r.openNet(id) {
			t.Errorf("%s: link kept %v, open %v, %+v", step, r.link(id) == newLink, r.openNet(id), p)
		}
		if w := r.st.Get().Engineers[id].Warning; w != "" {
			t.Errorf("%s: warning %q, and the profile in use is no older than before", step, w)
		}
		if step == "Profiles.Prepare" { // the provider is back
			if _, err := r.e.Retry(id, "admin"); err != nil {
				t.Fatal(err)
			}
			r.want(op.ID, store.Done)
			if r.link(id) != link {
				t.Error("the retry did not use the new link")
			}
			r.want(r.changeLink(id, newLink), store.Done)
			r.instance(id, func(i *fake.Instance) { i.Made, i.New, i.Working, i.Loaded = 2, 2, 2, 2 })
			r.want(r.do(id, "stop"), store.Done)
			r.want(r.do(id, "start"), store.Done)
		}
	}
	r.want(r.do(id, "reload"), store.Done)
	for _, o := range r.st.Get().Ops {
		if o.Link != "" {
			t.Errorf("%s holds a link that nobody can retry", o.Kind)
		}
	}
	r.noLinks()
	r.consistent()
}

// Who is stopped or suspended gets a link that is checked behind the closed gate, and stays so.
func TestChangeOfSubscriptionWhileStopped(t *testing.T) {
	for _, kind := range []string{"stop", "suspend"} {
		t.Run(kind, func(t *testing.T) {
			r := open(t, t.TempDir(), true)
			id := r.create("Alex", false)
			r.want(r.do(id, kind), store.Done)
			state := r.st.Get().Engineers[id].State
			r.clear()
			r.want(r.changeLink(id, newLink), store.Done)
			r.instance(id, func(i *fake.Instance) { i.Bad = i.Made + 1 })
			r.want(r.changeLink(id, link), store.Failed)
			r.idle()
			p := r.profile(id)
			if got := r.st.Get().Engineers[id].State; got != state || r.link(id) != newLink || p.Working != 2 || p.Running {
				t.Errorf("state %s, link kept %v, %+v", got, r.link(id) == newLink, p)
			}
			for _, c := range r.calls() {
				if strings.HasPrefix(c, "Gate.Open") || strings.HasPrefix(c, "WiFi.Ensure") {
					t.Errorf("%s was called", c)
				}
			}
			r.consistent()
			r.want(r.do(id, map[string]string{"stop": "start", "suspend": "resume"}[kind]), store.Done)
			if p := r.profile(id); p.Loaded != 2 {
				t.Errorf("started on %+v", p)
			}
			r.noLinks()
		})
	}
}

// A mistyped link at the set-up can be corrected.
func TestChangeOfSubscriptionOfAFailedSetup(t *testing.T) {
	r := open(t, t.TempDir(), true)
	r.fail("Profiles.Prepare", "the provider knows no such link")
	id, op, err := r.e.Create(context.Background(), "admin", engine.NewEngineer{Name: "Alex", Email: "alex@example.com", Link: link})
	if err != nil {
		t.Fatal(err)
	}
	r.want(op, store.Failed)
	r.fail("Profiles.Prepare", "")
	_, err = r.e.ChangeSubscription(id, "admin", "ftp://x")
	wantCode(t, err, "bad_request")
	r.want(r.changeLink(id, newLink), store.Done)
	if p := r.st.Get().Engineers[id]; p.State != store.Online || r.link(id) != newLink {
		t.Errorf("%s, link changed %v", p.State, r.link(id) == newLink)
	}
	r.consistent()
}

// A suspend takes over a change of the link, which must leave nothing behind.
func TestSuspendDuringAChangeOfSubscription(t *testing.T) {
	r := open(t, t.TempDir(), false)
	var armed atomic.Bool
	r.router.Before = func(ctx context.Context, call string, _ int) error {
		if call == "Instances.Load" && armed.Load() {
			<-ctx.Done()
			return ctx.Err()
		}
		return nil
	}
	if err := r.e.Start(); err != nil {
		t.Fatal(err)
	}
	id := r.create("Alex", false)
	armed.Store(true)
	op := r.changeLink(id, newLink)
	eventually(t, "loading", func() bool { return r.st.Get().Ops[op].Steps[1].State == store.Running })
	r.want(r.do(id, "suspend"), store.Done)
	if r.link(id) != link || r.st.Get().Ops[op].Link != "" {
		t.Error("the link that was not checked is kept")
	}
	r.consistent()
}

func TestWiFiPasswordIsShownOnce(t *testing.T) {
	r := open(t, t.TempDir(), true)
	id := r.create("Alex", false)
	show := func(code string) string {
		t.Helper()
		p, _, err := r.e.ShowWiFiPassword(id, "admin")
		if code != "" {
			wantCode(t, err, code)
		} else if err != nil || p == "" {
			t.Fatalf("%v", err)
		}
		return p.Reveal()
	}
	replace := func(state string) *store.Op {
		t.Helper()
		op, err := r.e.ReplaceWiFiPassword(id, "admin")
		if err != nil {
			t.Fatal(err)
		}
		return r.want(op, state)
	}
	first := show("")
	show("already_shown")
	r.clear()
	replace(store.Done)
	r.quiet()
	second := show("")
	if first == second || len(second) < 20 {
		t.Error("the new password is the old one, or short")
	}
	// the controller does not have it, so it must not be shown
	r.fail("WiFi.Ensure", "the controller does not answer")
	op := replace(store.Failed)
	show("password_pending")
	r.fail("WiFi.Ensure", "")
	if _, err := r.e.Retry(id, "admin"); err != nil {
		t.Fatal(err)
	}
	r.want(op.ID, store.Done)
	third := show("")
	// whoever is suspended must not get their Wi-Fi back by this
	r.want(r.do(id, "suspend"), store.Done)
	replace(store.Done)
	r.consistent()
	show("password_pending")
	r.want(r.do(id, "resume"), store.Done)
	fourth := show("")
	r.consistent()
	shown := 0
	for _, e := range entries(t, r) {
		if e.Action == "show_wifi_password" && e.By == "admin" && e.Who == "Alex" {
			shown++
		}
	}
	if shown != 4 {
		t.Errorf("the log tells of %d, want 4", shown)
	}
	for _, p := range []string{first, second, third, fourth} {
		if strings.Contains(r.log.String(), p) {
			t.Error("a password is in the log")
		}
	}
}

// A new password that did not reach the controller is no matter for a retry only: the old one works
// until it does, whatever else is asked for, and after a restart of the daemon too.
func TestNewWiFiPasswordIsRepeatedUntilItWorks(t *testing.T) {
	dir := t.TempDir()
	r := open(t, dir, false)
	r.e.RetryEvery = 20 * time.Millisecond
	if err := r.e.Start(); err != nil {
		t.Fatal(err)
	}
	id := r.create("Alex", false)
	has := func() bool {
		ok, p := false, r.st.Get().Engineers[id]
		r.router.Edit(func(w *fake.World) { ok = w.WiFi[id].Password == p.WiFiPassword.Reveal() && !p.WiFiPending })
		return ok
	}
	replace := func() {
		t.Helper()
		r.fail("WiFi.Ensure", "the controller does not answer")
		op, err := r.e.ReplaceWiFiPassword(id, "admin")
		if err != nil {
			t.Fatal(err)
		}
		if o := r.want(op, store.Failed); !strings.Contains(o.Steps[0].Message, "the old password still works") {
			t.Errorf("%+v", o.Steps)
		}
	}
	replace()
	r.clear()
	r.fail("WiFi.Ensure", "")
	eventually(t, "the new password of someone online", has)
	r.quiet()
	replace()
	r.want(r.do(id, "stop"), store.Done)
	r.fail("WiFi.Ensure", "")
	eventually(t, "the new password of someone stopped", has)
	replace()
	r.close()
	r = open(t, dir, false)
	r.e.RetryEvery = 20 * time.Millisecond
	r.fail("WiFi.Ensure", "")
	if err := r.e.Start(); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the new password after a restart", has)
}

// The Wi-Fi of someone suspended could not be turned off. Trying another link must neither end the
// tries nor hide that the suspend is unfinished.
func TestUnfinishedSuspendIsNotForgotten(t *testing.T) {
	r := open(t, t.TempDir(), false)
	r.e.RetryEvery = 300 * time.Millisecond
	if err := r.e.Start(); err != nil {
		t.Fatal(err)
	}
	id := r.create("Alex", false)
	r.fail("WiFi.Disable", "the controller does not answer")
	suspend := r.do(id, "suspend")
	r.want(suspend, store.Blocked)
	_, err := r.e.ChangeSubscription(id, "admin", newLink)
	wantCode(t, err, "unfinished")
	if r.st.Get().Engineers[id].LastOp != suspend {
		t.Error("the suspend cannot be retried any more")
	}
	// the same after a trial that succeeds while something cannot be turned off
	r.fail("WiFi.Disable", "")
	if _, err := r.e.Retry(id, "admin"); err != nil {
		t.Fatal(err)
	}
	r.want(suspend, store.Done)
	r.router.Edit(func(w *fake.World) { w.WiFi[id].Enabled = true })
	r.want(r.changeLink(id, newLink), store.Done)
	eventually(t, "the Wi-Fi is off", func() bool {
		off := false
		r.router.Edit(func(w *fake.World) { off = !w.WiFi[id].Enabled })
		return off
	})
	r.consistent()
}

// The core is replaced while a copy of the choices hangs and ignores its limit.
func TestCoreIsWatchedDuringALongFollow(t *testing.T) {
	r := open(t, t.TempDir(), false)
	r.e.CheckEvery = 20 * time.Millisecond
	var armed atomic.Bool
	in, hold := make(chan struct{}), make(chan struct{})
	r.router.Around = func(ctx context.Context, call string, _ int, land func(context.Context) error) error {
		if call == "Follow.Copy" && armed.Swap(false) {
			close(in)
			<-hold
		}
		return land(ctx)
	}
	if err := r.e.Start(); err != nil {
		t.Fatal(err)
	}
	id := r.create("Alex", true)
	armed.Store(true)
	r.do(id, "follow_on")
	<-in
	r.instance(id, func(i *fake.Instance) { i.Starts++ })
	eventually(t, "closed", func() bool { return !r.openNet(id) })
	close(hold)
	eventually(t, "open again", func() bool { return r.openNet(id) && r.st.Get().Engineers[id].Fault == "" })
}

// Reload All has fetched the old link when a new one is asked for. The profile it keeps came from the
// old one.
func TestReloadAllDoesNotTakeTheNewLink(t *testing.T) {
	r := open(t, t.TempDir(), false)
	var armed atomic.Bool
	in, hold := make(chan struct{}), make(chan struct{})
	r.router.Around = func(ctx context.Context, call string, _ int, land func(context.Context) error) error {
		err := land(ctx)
		if call == "Profiles.Prepare" && armed.Swap(false) {
			close(in)
			<-hold
		}
		return err
	}
	if err := r.e.Start(); err != nil {
		t.Fatal(err)
	}
	id := r.create("Alex", false)
	armed.Store(true)
	all, err := r.e.ReloadAll("admin")
	if err != nil {
		t.Fatal(err)
	}
	<-in
	op := r.changeLink(id, newLink)
	r.router.Edit(func(w *fake.World) { w.Instances[r.st.Get().Engineers[id].Alloc.Instance].Bad = 3 })
	close(hold)
	r.want(all, store.Done)
	r.want(op, store.Failed)
	if p := r.profile(id); r.link(id) != link || p.Links[p.Working] != link {
		t.Errorf("link kept %v, %+v", r.link(id) == link, p)
	}
}

// The daemon dies between keeping the new profile and writing its link, and after the restart the
// link cannot be fetched.
func TestLinkAndProfileStayTogetherAfterACrash(t *testing.T) {
	for _, control := range []bool{false, true} {
		t.Run(fmt.Sprint("control ", control), func(t *testing.T) {
			dir := t.TempDir()
			var armed atomic.Bool
			kept := make(chan string, 1)
			before := func(r *rig) {
				r.router.Around = func(ctx context.Context, call string, _ int, land func(context.Context) error) error {
					err := land(ctx)
					if call == "Profiles.Keep" && armed.Swap(false) {
						b, _ := os.ReadFile(filepath.Join(r.st.Dir(), "state.json"))
						kept <- string(b)
					}
					return err
				}
			}
			r := bare(t, dir, before)
			id := r.create("Alex", false)
			r.setControl(link, store.Done)
			armed.Store(true)
			if control {
				r.setControl(newLink, store.Done)
			} else {
				r.want(r.changeLink(id, newLink), store.Done)
			}
			r.close()
			if err := os.WriteFile(filepath.Join(dir, "state", "state.json"), []byte(<-kept), 0o600); err != nil {
				t.Fatal(err)
			}
			r = open(t, dir, false)
			r.fail("Profiles.Prepare", "the provider is down")
			if err := r.e.Start(); err != nil {
				t.Fatal(err)
			}
			r.idle()
			p, stored := r.profile(id), r.link(id)
			if control {
				p, stored = r.control(), r.st.Get().Profile.Subscription.Reveal()
			}
			if p.Links[p.Working] != newLink || stored != newLink {
				t.Errorf("new link stored %v, %+v", stored == newLink, p)
			}
			r.noLinks()
		})
	}
}

// The controller hangs and ignores its limit while a new password is repeated. The core is watched
// all the same.
func TestCoreIsWatchedWhileAPasswordIsRepeated(t *testing.T) {
	r := open(t, t.TempDir(), false)
	r.e.CheckEvery, r.e.RetryEvery = 20*time.Millisecond, 20*time.Millisecond
	var n atomic.Int32
	in, hold := make(chan struct{}), make(chan struct{})
	r.router.Around = func(ctx context.Context, call string, _ int, land func(context.Context) error) error {
		if call == "WiFi.Ensure" {
			switch n.Add(1) {
			case 2:
				return errors.New("no")
			case 3:
				close(in)
				<-hold
			}
		}
		return land(ctx)
	}
	if err := r.e.Start(); err != nil {
		t.Fatal(err)
	}
	id := r.create("Alex", false)
	op, err := r.e.ReplaceWiFiPassword(id, "admin")
	if err != nil {
		t.Fatal(err)
	}
	r.want(op, store.Failed)
	<-in
	r.instance(id, func(i *fake.Instance) { i.Running = false })
	eventually(t, "closed", func() bool { return !r.openNet(id) })
	close(hold)
	eventually(t, "open again", func() bool { return r.openNet(id) && !r.st.Get().Engineers[id].WiFiPending })
}

// A password is not shown when that cannot be logged.
func TestShownPasswordIsAlwaysLogged(t *testing.T) {
	r := open(t, t.TempDir(), true)
	id := r.create("Alex", false)
	log := filepath.Join(r.st.Dir(), "log.jsonl")
	if err := errors.Join(os.Remove(log), os.Mkdir(log, 0o700)); err != nil {
		t.Fatal(err)
	}
	if p, _, err := r.e.ShowWiFiPassword(id, "admin"); err == nil || p != "" {
		t.Error("it was shown")
	}
	if err := os.Remove(log); err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.e.ShowWiFiPassword(id, "admin"); err != nil {
		t.Errorf("it is lost: %v", err)
	}
}

// ---- the control instance ----

func bare(t *testing.T, dir string, before ...func(*rig)) *rig {
	r := open(t, dir, false)
	r.router.Edit(func(w *fake.World) { delete(w.Instances, numbering.ControlInstance) })
	r.e.CheckEvery, r.e.RetryEvery = 20*time.Millisecond, 20*time.Millisecond
	for _, fn := range before {
		fn(r)
	}
	if err := r.e.Start(); err != nil {
		t.Fatal(err)
	}
	return r
}

func (r *rig) control() (out fake.Instance) {
	r.router.Edit(func(w *fake.World) {
		if i := w.Instances[numbering.ControlInstance]; i != nil {
			out = *i
		}
	})
	return out
}

func (r *rig) setControl(l secret.Text, state string) *store.Op {
	r.t.Helper()
	op, err := r.e.SetControlProfile(context.Background(), "admin", l)
	if err != nil {
		r.t.Fatal(err)
	}
	return r.want(op, state)
}

func TestControlProfile(t *testing.T) {
	r := bare(t, t.TempDir())
	state := func(want string) {
		t.Helper()
		eventually(t, "control "+want, func() bool { got, _ := r.e.ControlState(context.Background()); return got == want })
	}
	state("not_set_up")
	_, err := r.e.SetControlProfile(context.Background(), "admin", "nonsense")
	wantCode(t, err, "bad_request")
	// the first link does not work: nothing is left running
	r.fail("Profiles.ExitIP", "no answer")
	r.setControl(newLink, store.Failed)
	if c := r.control(); c.Running || r.st.Get().Profile.Subscription != "" {
		t.Errorf("%+v", c)
	}
	state("not_set_up")
	r.fail("Profiles.ExitIP", "")
	r.setControl(link, store.Done)
	state("online")
	if c, p := r.control(), r.st.Get().Profile; !c.Running || c.Loaded != c.Working || p.Subscription != link || p.ExitIP == "" {
		t.Errorf("%+v, link stored %v", c, p.Subscription == link)
	}
	op, err := r.e.SelectControl(context.Background(), "admin", backend.Selection{Group: "Main", Node: "node-2"})
	if err != nil {
		t.Fatal(err)
	}
	r.want(op, store.Done)
	good := r.control()

	// one that fails its check, loaded in place or with a restart
	for _, stiff := range []int{0, -1} {
		r.router.Edit(func(w *fake.World) {
			i := w.Instances[numbering.ControlInstance]
			i.Bad, i.Stiff = i.Made+1, stiff
		})
		r.setControl(newLink, store.Failed)
		state("online")
		c := r.control()
		if !c.Running || c.Working != good.Working || c.Loaded != good.Working || c.Now["Main"] != "node-2" || r.st.Get().Profile.Subscription != link {
			t.Errorf("stiff %d: %+v", stiff, c)
		}
	}
	r.setControl(newLink, store.Done)
	if c := r.control(); c.Loaded != c.Working || c.Working == good.Working || r.st.Get().Profile.Subscription != newLink {
		t.Errorf("%+v", c)
	}
	// it dies, and comes back
	r.router.Edit(func(w *fake.World) { w.Instances[numbering.ControlInstance].Running = false })
	eventually(t, "up again", func() bool { return r.control().Running })
	r.noLinks()
}

// The daemon dies after the first start of the core, and then the link cannot be fetched: a core that
// nobody has checked must not stay.
func TestUncheckedControlInstanceIsStopped(t *testing.T) {
	dir := t.TempDir()
	r := open(t, dir, true)
	r.router.Edit(func(w *fake.World) { w.Instances[numbering.ControlInstance].Running = false })
	r.fail("Profiles.ExitIP", "no answer")
	op := r.setControl(link, store.Failed)
	err := r.st.Update(func(s *store.State) error { // as it was before the check
		o := s.Ops[op.ID]
		o.State, o.Link, o.Ended = store.Running, link, time.Time{}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	r.close()
	r = open(t, dir, false)
	r.router.Edit(func(w *fake.World) { w.Instances[numbering.ControlInstance].Running = true })
	r.fail("Profiles.Prepare", "the provider is down")
	if err := r.e.Start(); err != nil {
		t.Fatal(err)
	}
	r.want(op.ID, store.Failed)
	if r.control().Running {
		t.Error("it runs on a profile that nobody has checked")
	}
}

// The numbers of the control instance are given out with the first engineer, and something else may
// take them before it is made.
func TestReservedControlNumbersAreCheckedAgain(t *testing.T) {
	dir := t.TempDir()
	r := bare(t, dir)
	r.create("Alex", false)
	taken := live.Snapshot{Ports: []live.Port{{Number: 20000, Where: "a running program"}}}
	r.live.Snap = taken
	_, err := r.e.SetControlProfile(context.Background(), "admin", link)
	wantCode(t, err, "clash")
	if r.control().Made > 0 {
		t.Error("it was made")
	}
	r.close()
	// nothing was made with these numbers, so a change of the settings helps
	r = bare(t, dir, func(r *rig) { r.live.Snap = taken; r.e.Config.PortBase = 21000 })
	r.setControl(link, store.Done)
	if p := r.control().Alloc.Ports.HTTP; p != 21000 {
		t.Errorf("port %d", p)
	}
}

// Something takes an engineer's numbers after they were given out and before anything was made.
func TestNumbersTakenBeforeTheFirstStep(t *testing.T) {
	r := bare(t, t.TempDir(), func(r *rig) {
		r.e.Hook = func(point string) {
			if point == "before step create_instance" {
				r.live.Snap = live.Snapshot{Instances: []live.Instance{{Number: 11}}}
				r.router.Edit(func(w *fake.World) { w.Instances[11] = &fake.Instance{Running: true, Starts: 7} })
			}
		}
	})
	id, op, err := r.e.Create(context.Background(), "admin", engine.NewEngineer{Name: "Alex", Email: "alex@example.com", Link: link})
	if err != nil {
		t.Fatal(err)
	}
	if o := r.want(op, store.Failed); !strings.Contains(o.Steps[0].Message, "instance 11 already exists") {
		t.Errorf("%+v", o.Steps)
	}
	r.idle()
	r.do(id, "delete")
	r.router.Edit(func(w *fake.World) {
		if i := w.Instances[11]; i == nil || !i.Running || i.Starts != 7 || i.Made > 0 {
			t.Errorf("another's instance was touched: %+v", i)
		}
	})
}

// The first step failed, so nothing was made, and something else takes the numbers before the retry.
func TestNumbersTakenAfterAnEarlyFailure(t *testing.T) {
	r := bare(t, t.TempDir())
	r.fail("Instances.Ensure", "no")
	id, op, err := r.e.Create(context.Background(), "admin", engine.NewEngineer{Name: "Alex", Email: "alex@example.com", Link: link})
	if err != nil {
		t.Fatal(err)
	}
	r.want(op, store.Failed)
	r.fail("Instances.Ensure", "")
	r.live.Snap = live.Snapshot{VLANs: []live.VLAN{{ID: 401, Where: "interface eth0.401", Dev: "eth0.401"}}}
	if _, err := r.e.Retry(id, "admin"); err != nil {
		t.Fatal(err)
	}
	if o := r.want(op, store.Failed); !strings.Contains(o.Steps[0].Message, "eth0.401") {
		t.Errorf("%+v", o.Steps)
	}
	r.live.Snap = live.Snapshot{}
	if _, err := r.e.Retry(id, "admin"); err != nil {
		t.Fatal(err)
	}
	r.want(op, store.Done)
}

// The first set-up fails and its core cannot be stopped. The next daemon stops it, however often that
// takes.
func TestUncheckedCoreIsStoppedAfterARestart(t *testing.T) {
	for _, control := range []bool{true, false} {
		t.Run(fmt.Sprint("control ", control), func(t *testing.T) {
			dir := t.TempDir()
			r := bare(t, dir)
			r.fail("Profiles.ExitIP", "no answer")
			r.fail("Instances.Stop", "no")
			n := numbering.ControlInstance
			if control {
				r.setControl(link, store.Failed)
			} else {
				_, op, err := r.e.Create(context.Background(), "admin", engine.NewEngineer{Name: "Alex", Email: "alex@example.com", Link: link})
				if err != nil {
					t.Fatal(err)
				}
				r.want(op, store.Failed)
				n++
			}
			runs := func() (up bool) {
				r.router.Edit(func(w *fake.World) { up = w.Instances[n].Running })
				return up
			}
			r.close()
			r = open(t, dir, false)
			r.e.RetryEvery = 20 * time.Millisecond
			r.fail("Instances.Stop", "no")
			if err := r.e.Start(); err != nil {
				t.Fatal(err)
			}
			time.Sleep(100 * time.Millisecond)
			if !runs() {
				t.Fatal("this tests nothing: it does not run")
			}
			r.fail("Instances.Stop", "")
			eventually(t, "stopped", func() bool { return !runs() })
		})
	}
}

// No instance starts by itself at boot, and nobody has a worker for this one.
func TestControlInstanceIsStartedAfterABoot(t *testing.T) {
	dir := t.TempDir()
	r := bare(t, dir)
	r.setControl(link, store.Done)
	r.close()
	r = openBoot(t, dir, false, "boot-2")
	r.e.RetryEvery = 20 * time.Millisecond
	r.router.Edit(func(w *fake.World) {
		w.Instances[numbering.ControlInstance].Running = false
		w.Fail["Instances.Start"] = "not now"
	})
	if err := r.e.Start(); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the fault is known", func() bool {
		s, p := r.e.ControlState(context.Background())
		return s == store.Unhealthy && strings.Contains(p.Fault, "not now")
	})
	r.fail("Instances.Start", "")
	eventually(t, "up", func() bool {
		s, _ := r.e.ControlState(context.Background())
		return s == store.Online && r.control().Running
	})
}

// Only one change of the control instance at a time.
func TestControlChangesExcludeEachOther(t *testing.T) {
	hold, in := make(chan struct{}), make(chan struct{})
	var n atomic.Int32
	r := bare(t, t.TempDir(), func(r *rig) {
		r.router.Around = func(ctx context.Context, call string, _ int, land func(context.Context) error) error {
			if call == "Profiles.Prepare" && n.Add(1) == 2 {
				close(in)
				<-hold
			}
			return land(ctx)
		}
	})
	r.setControl(link, store.Done)
	op, err := r.e.SetControlProfile(context.Background(), "admin", newLink)
	if err != nil {
		t.Fatal(err)
	}
	<-in
	_, err = r.e.SelectControl(context.Background(), "admin", backend.Selection{Group: "Main", Node: "node-2"})
	wantCode(t, err, "busy")
	_, err = r.e.SetControlProfile(context.Background(), "admin", link)
	wantCode(t, err, "busy")
	close(hold)
	r.want(op, store.Done)
}

// ---- the allow-list at the start ----

// The stored list cannot be set and an empty one can: nobody loses their internet, only the office.
func TestStartWithoutTheAllowListKeepsTheInternet(t *testing.T) {
	dir := t.TempDir()
	r := open(t, dir, true)
	id, stopped := r.create("Alex", false), r.create("Blake", false)
	r.want(r.do(stopped, "stop"), store.Done)
	op, err := r.e.SetOfficeAccess("admin", store.OfficeAccess{Rules: []backend.AccessRule{{Address: "192.0.2.10", Protocol: "tcp", Port: 443}}})
	if err != nil {
		t.Fatal(err)
	}
	r.want(op, store.Done)
	r.close()

	r = open(t, dir, false)
	r.e.RetryEvery = 20 * time.Millisecond
	// left by the last process: an entry that was never accepted
	r.router.Edit(func(w *fake.World) {
		w.Access = append(w.Access, backend.AccessRule{Address: "192.0.2.66", Protocol: "tcp", Port: 22})
	})
	var works atomic.Bool
	inForce := func() (n int) { r.router.Edit(func(w *fake.World) { n = len(w.Access) }); return n }
	r.router.Before = func(ctx context.Context, call string, _ int) error {
		if call == "Network.SetOfficeAccess" && !works.Load() && len(fake.ListOf(ctx)) > 0 {
			return errors.New("nft refuses an element")
		}
		if call == "Gate.Open" && inForce() != 0 && !works.Load() {
			t.Error("opened while entries nobody knows of are in force")
		}
		return nil
	}
	undisturbed := func() {
		t.Helper()
		if slices.Contains(r.calls(), r.call("Gate.Close", id)) {
			t.Error("a network that was open was closed")
		}
	}
	if err := r.e.Start(); err != nil {
		t.Fatal(err)
	}
	r.want(r.do(stopped, "start"), store.Done)
	if !r.openNet(id) || inForce() != 0 || r.e.AccessInForce() {
		t.Errorf("open %v, %d entries, in force %v", r.openNet(id), inForce(), r.e.AccessInForce())
	}
	undisturbed()
	works.Store(true)
	eventually(t, "the stored list", func() bool { return r.e.AccessInForce() && inForce() == 1 })
	undisturbed()
}
