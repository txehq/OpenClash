package engine_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/txehq/OpenClash/office/internal/backend"
	"github.com/txehq/OpenClash/office/internal/backend/fake"
	"github.com/txehq/OpenClash/office/internal/config"
	"github.com/txehq/OpenClash/office/internal/engine"
	"github.com/txehq/OpenClash/office/internal/idtoken"
	"github.com/txehq/OpenClash/office/internal/live"
	"github.com/txehq/OpenClash/office/internal/officelog"
	"github.com/txehq/OpenClash/office/internal/rules"
	"github.com/txehq/OpenClash/office/internal/secret"
	"github.com/txehq/OpenClash/office/internal/store"
)

const link = "https://sub.example.net/feed/tok3n-Alpha-9f8e7d?key=s3cretQuery"

type rig struct {
	t      testing.TB
	e      *engine.Engine
	st     *store.Store
	router *fake.Router
	live   *live.Static
	log    *bytes.Buffer
	byHand bool
}

// syncBuffer: the engine logs from several goroutines.
type syncWriter struct {
	mu sync.Mutex
	b  *bytes.Buffer
}

func (w *syncWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.Write(p)
}

func open(t testing.TB, dir string, start bool) *rig { return openBoot(t, dir, start, "boot-1") }

func openBoot(t testing.TB, dir string, start bool, boot string) *rig {
	t.Helper()
	return openWith(t, dir, start, boot, automatic())
}

// automatic is a configuration in which the router gives the Wi-Fi passwords to the controller.
func automatic() config.Config {
	c := config.Default()
	c.WiFiByHand, c.WiFiName = false, "Office-Eng"
	return c
}

func openWith(t testing.TB, dir string, start bool, boot string, cfg config.Config) *rig {
	t.Helper()
	st, err := store.Open(filepath.Join(dir, "state"))
	if err != nil {
		t.Fatal(err)
	}
	r := &rig{t: t, st: st, router: fake.New(filepath.Join(dir, "world.json")), live: &live.Static{}, log: &bytes.Buffer{}, byHand: cfg.WiFiByHand}
	r.router.AddControl()
	r.e = engine.New(engine.Options{BootID: boot, Store: st, Log: officelog.Open(filepath.Join(dir, "state", "log.jsonl"), time.Now),
		Config: cfg, Backends: r.router.Backends(), Live: r.live, Now: time.Now,
		Logger: slog.New(slog.NewTextHandler(&syncWriter{b: r.log}, nil))})
	r.e.PauseLimit = 50 * time.Millisecond
	if start {
		if err := r.e.Start(); err != nil {
			t.Fatal(err)
		}
		for !r.e.AccessSettled() {
			time.Sleep(time.Millisecond)
		}
	}
	t.Cleanup(r.close)
	return r
}

func (r *rig) close() { r.e.Close(); r.router.Detach(); r.st.Close() }

func (r *rig) create(name string, follow bool) string {
	r.t.Helper()
	id, op, err := r.e.Create(context.Background(), "admin", engine.NewEngineer{
		Name: name, Email: strings.ToLower(name) + "@example.com", Link: link, Follow: follow})
	if err != nil {
		r.t.Fatal(err)
	}
	if r.byHand {
		r.want(op, store.Waiting)
	} else {
		r.want(op, store.Done)
	}
	return id
}

func (r *rig) wait(op string) *store.Op {
	r.t.Helper()
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(2 * time.Millisecond) {
		if o := r.st.Get().Ops[op]; o == nil || o.State != store.Running {
			return o
		}
	}
	r.t.Fatalf("operation %s does not end: %+v", op, r.st.Get().Ops[op])
	return nil
}

func (r *rig) want(op, state string) *store.Op {
	r.t.Helper()
	o := r.wait(op)
	if o == nil || o.State != state {
		r.t.Fatalf("operation is %+v, want %s\n%s", o, state, r.log)
	}
	return o
}

func (r *rig) do(id, kind string) string {
	r.t.Helper()
	op, err := r.e.Begin(id, kind, "admin", nil)
	if err != nil {
		r.t.Fatalf("%s: %v", kind, err)
	}
	return op
}

// idle waits until nothing runs, the reconciliation after a start included.
func (r *rig) idle() {
	r.t.Helper()
	quiet := 0
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(3 * time.Millisecond) {
		quiet++
		if !r.e.Idle() {
			quiet = 0
		}
		for _, o := range r.st.Get().Ops {
			if o.State == store.Running {
				quiet = 0
			}
		}
		if quiet == 10 {
			return
		}
	}
	r.t.Fatal("it does not become idle")
}

func (r *rig) openNet(id string) bool {
	open := false
	a := r.st.Get().Engineers[id].Alloc
	r.router.Edit(func(w *fake.World) { n := w.Nets[a.CIDR.String()]; open = n != nil && n.Open })
	return open
}

// stiff makes the engineer's core take no profile without a restart.
func (r *rig) stiff(id string) { r.instance(id, func(i *fake.Instance) { i.Stiff = -1 }) }

func (r *rig) instance(id string, fn func(*fake.Instance)) {
	n := r.st.Get().Engineers[id].Alloc.Instance
	r.router.Edit(func(w *fake.World) { fn(w.Instances[n]) })
}

func (r *rig) fail(call, message string) {
	r.router.Edit(func(w *fake.World) {
		if message == "" {
			delete(w.Fail, call)
		} else {
			w.Fail[call] = message
		}
	})
}

func wantCode(t testing.TB, err error, code string) {
	t.Helper()
	e, ok := err.(*engine.Error)
	if !ok || e.Code != code {
		t.Fatalf("got %v, want code %s", err, code)
	}
}

func rule(v string) []rules.Rule {
	return []rules.Rule{{Type: rules.Domain, Value: v, Target: rules.Direct}}
}

// ---- crash recovery ----

// scenarios are run in a child process that kills itself. setup runs without a kill.
var scenarios = map[string]struct{ setup, act func(*rig) }{
	"create": {func(r *rig) { r.create("Alex", true) }, func(r *rig) { r.create("Blake", true) }},
	"stop":   {func(r *rig) { r.create("Alex", false) }, func(r *rig) { r.want(r.do(r.byName("Alex"), "stop"), store.Done) }},
	"start": {func(r *rig) {
		r.create("Alex", false)
		r.want(r.do(r.byName("Alex"), "stop"), store.Done)
	}, func(r *rig) { r.want(r.do(r.byName("Alex"), "start"), store.Done) }},
	"reload":  {func(r *rig) { r.create("Alex", false) }, func(r *rig) { r.want(r.do(r.byName("Alex"), "reload"), store.Done) }},
	"suspend": {func(r *rig) { r.create("Alex", false) }, func(r *rig) { r.want(r.do(r.byName("Alex"), "suspend"), store.Done) }},
	"delete": {func(r *rig) {
		id := r.create("Alex", false)
		if _, err := r.e.SetPersonal(id, 0, rule("a.example.com"), false); err != nil {
			r.t.Fatal(err)
		}
	}, func(r *rig) { r.want(r.do(r.byName("Alex"), "delete"), store.Done) }},
	"change_subscription": {func(r *rig) { r.create("Alex", false) }, func(r *rig) { r.want(r.changeLink(r.byName("Alex"), newLink), store.Done) }},
	"change_subscription_stopped": {func(r *rig) {
		r.create("Alex", false)
		r.want(r.do(r.byName("Alex"), "stop"), store.Done)
	}, func(r *rig) { r.want(r.changeLink(r.byName("Alex"), newLink), store.Done) }},
	"replace_wifi_password": {func(r *rig) { r.create("Alex", false) }, func(r *rig) {
		op, err := r.e.ReplaceWiFiPassword(r.byName("Alex"), "admin")
		if err != nil {
			r.t.Fatal(err)
		}
		r.want(op, store.Done)
	}},
	"by_hand_create": {func(r *rig) { r.create("Alex", false) }, func(r *rig) { r.create("Blake", false); r.person() }},
	"by_hand_replace": {func(r *rig) { r.create("Alex", false); r.person() }, func(r *rig) {
		op, err := r.e.ReplaceWiFiPassword(r.byName("Alex"), "admin")
		if err != nil {
			r.t.Fatal(err)
		}
		r.want(op, store.Waiting)
		r.person()
	}},
	"by_hand_suspend": {func(r *rig) { r.create("Alex", false); r.person() }, func(r *rig) {
		r.want(r.do(r.byName("Alex"), "suspend"), store.Waiting)
		r.person()
	}},
	"by_hand_resume": {func(r *rig) {
		r.create("Alex", false)
		r.person()
		r.want(r.do(r.byName("Alex"), "suspend"), store.Waiting)
	}, func(r *rig) {
		r.want(r.do(r.byName("Alex"), "resume"), store.Waiting)
		r.person()
	}},
	"by_hand_delete": {func(r *rig) { r.create("Alex", false); r.person() }, func(r *rig) {
		r.want(r.do(r.byName("Alex"), "delete"), store.Waiting)
		r.person()
		for r.byName("Alex") != "" {
			time.Sleep(time.Millisecond)
		}
	}},
	"control_profile": {func(r *rig) { r.setControl(link, store.Done) }, func(r *rig) { r.setControl(newLink, store.Done) }},
	"company_rules": {func(r *rig) { r.create("Alex", false); r.create("Blake", false) }, func(r *rig) {
		op, err := r.e.SetCompanyRules("admin", 0, rule("c.example.com"))
		if err != nil {
			r.t.Fatal(err)
		}
		r.want(op, store.Done)
	}},
	"personal_rules": {func(r *rig) { r.create("Alex", false) }, func(r *rig) {
		if _, err := r.e.SetPersonal(r.byName("Alex"), 0, rule("p.example.com"), false); err != nil {
			r.t.Fatal(err)
		}
	}},
}

func (r *rig) byName(name string) string {
	for id, e := range r.st.Get().Engineers {
		if e.Name == name {
			return id
		}
	}
	return ""
}

// TestCrashChild is the process that is killed: at its n-th durable point it sends itself
// SIGKILL, which no code can soften.
func TestCrashChild(t *testing.T) {
	dir, name := os.Getenv("OC_CRASH_DIR"), os.Getenv("OC_CRASH_SCENARIO")
	if dir == "" {
		t.Skip("only run by TestKillAtEveryStep")
	}
	n, err := strconv.ParseInt(os.Getenv("OC_CRASH_AT"), 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	r := openWith(t, dir, false, "boot-1", scenarioConfig(name))
	var count atomic.Int64
	hook := func(point string) {
		if count.Add(1) == n {
			fmt.Printf("KILLED at %s\n", point)
			_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
			select {}
		}
	}
	r.st.Hook, r.e.Hook, r.e.Log.Hook = hook, hook, hook
	if err := r.e.Start(); err != nil { // it can be killed in here too
		t.Fatal(err)
	}
	scenarios[name].act(r)
	fmt.Println("SURVIVED")
}

func TestKillAtEveryStep(t *testing.T) {
	for name, sc := range scenarios {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			base := t.TempDir()
			r := openWith(t, base, true, "boot-1", scenarioConfig(name))
			sc.setup(r)
			before := len(r.st.Get().Engineers)
			logged := len(entries(t, r))
			r.close()
			points := map[string]bool{}
			n := 1
			for ; ; n++ {
				dir := t.TempDir()
				if err := os.CopyFS(dir, os.DirFS(base)); err != nil {
					t.Fatal(err)
				}
				cmd := exec.Command(os.Args[0], "-test.run=^TestCrashChild$", "-test.v")
				cmd.Env = append(os.Environ(), "OC_CRASH_DIR="+dir, "OC_CRASH_SCENARIO="+name, "OC_CRASH_AT="+strconv.Itoa(n))
				out, err := cmd.CombinedOutput()
				if strings.Contains(string(out), "SURVIVED") {
					if err != nil {
						t.Fatalf("the child failed: %v\n%s", err, out)
					}
					break
				}
				_, point, ok := strings.Cut(string(out), "KILLED at ")
				if !ok {
					t.Fatalf("point %d: the child neither was killed nor survived: %v\n%s", n, err, out)
				}
				point = strings.TrimSpace(point)
				points[point] = true
				t.Run(fmt.Sprintf("%02d %s", n, point), func(t *testing.T) { recovered(t, dir, name, before, logged) })
			}
			t.Logf("%d kill points, %d different", n-1, len(points))
			if n < 5 {
				t.Errorf("only %d kill points: the hooks are not called", n-1)
			}
		})
	}
}

// recovered starts a daemon on what the killed one left and checks that the world and the
// state agree, and that the operation happened once or not at all.
func recovered(t *testing.T, dir, name string, before, logged int) {
	r := openWith(t, dir, true, "boot-1", scenarioConfig(name))
	r.idle()
	if r.byHand { // the steps are still there, and a person can do them
		r.consistent()
		r.person()
		r.idle()
	}
	s := r.st.Get()
	for _, o := range s.Ops {
		if o.State != store.Done {
			t.Errorf("operation %s is %s after the restart: %+v", o.Kind, o.State, o.Steps)
		}
	}
	keys := map[string]bool{}
	for _, l := range entries(t, r) {
		if keys[l.Key] && l.Key != "" {
			t.Errorf("twice in the log: %+v", l)
		}
		keys[l.Key] = true
	}
	if n := len(entries(t, r)) - logged; n > 1 && !r.byHand {
		t.Errorf("%d new log entries for one operation", n)
	}
	switch name {
	case "create":
		if n := len(s.Engineers) - before; n < 0 || n > 1 {
			t.Errorf("%d new engineers", n)
		}
	case "delete", "by_hand_delete":
		if n := before - len(s.Engineers); n < 0 || n > 1 {
			t.Errorf("%d engineers gone", n)
		}
	}
	if strings.HasPrefix(name, "change_subscription") { // the link and the profile belong together
		id := r.byName("Alex")
		if p := r.profile(id); r.link(id) != p.Links[p.Working] {
			t.Errorf("new link %v, %+v", r.link(id) == newLink, p)
		}
		r.noLinks()
	}
	if name == "control_profile" {
		eventually(t, "the control instance runs", func() bool { c := r.control(); return c.Running && c.Loaded == c.Working })
		if c := r.control(); (s.Profile.Subscription == newLink) != (c.Working > 2) {
			t.Errorf("new link %v, %+v", s.Profile.Subscription == newLink, c)
		}
	}
	r.consistent()
	// the next person gets a slot of their own; the fake refuses a VLAN that is in use
	r.create("Casey", false)
	r.consistent()
}

func entries(t testing.TB, r *rig) []officelog.Entry {
	t.Helper()
	list, err := r.e.Log.List()
	if err != nil {
		t.Fatal(err)
	}
	return list
}

// consistent compares the whole pretend router with the whole state.
func (r *rig) consistent() {
	r.t.Helper()
	s := r.st.Get()
	slots := map[int]string{}
	r.router.Edit(func(w *fake.World) {
		for id, eng := range s.Engineers {
			if other, ok := slots[eng.Alloc.Slot]; ok {
				r.t.Errorf("slot %d belongs to %s and %s", eng.Alloc.Slot, id, other)
			}
			slots[eng.Alloc.Slot] = id
			if wrong := wifiWrong(w, eng); wrong != "" {
				r.t.Errorf("%s: %s", eng.Name, wrong)
			}
			net, inst := w.Nets[eng.Alloc.CIDR.String()], w.Instances[eng.Alloc.Instance]
			if eng.State == store.Deleting { // it waits for a person
				if r.byHand && (net != nil || inst != nil) {
					r.t.Errorf("%s is deleted, but %v %v", eng.Name, net, inst)
				}
				continue
			}
			if net == nil || inst == nil {
				r.t.Errorf("%s (%s) lacks a part: %v %v", eng.Name, eng.State, net, inst)
				continue
			}
			up := eng.State == store.Online
			if net.Portal != (up || eng.State == store.Stopped) {
				r.t.Errorf("%s is %s, but portal=%v", eng.Name, eng.State, net.Portal)
			}
			if net.Open != up || inst.Running != up {
				r.t.Errorf("%s is %s, but open=%v running=%v", eng.Name, eng.State, net.Open, inst.Running)
			}
			p, err := r.st.LoadRules(id)
			if err != nil {
				r.t.Error(err)
			}
			if up && (fmt.Sprint(inst.Rules.Personal) != fmt.Sprint(p.Rules) || fmt.Sprint(inst.Rules.Company) != fmt.Sprint(s.Company.Rules)) {
				r.t.Errorf("%s runs rules %v, stored are %v and %v", eng.Name, inst.Rules, s.Company.Rules, p.Rules)
			}
		}
		there := 0
		for _, eng := range s.Engineers {
			if !eng.Alloc.Reserved {
				there++
			}
		}
		if len(w.Nets) != there || len(w.Instances) != there+1 {
			r.t.Errorf("left over: %d networks, %d instances for %d engineers", len(w.Nets), len(w.Instances), there)
		}
		for id := range w.WiFi {
			if s.Engineers[id] == nil {
				r.t.Errorf("a Wi-Fi password of nobody is left")
			}
		}
	})
	left, _ := filepath.Glob(filepath.Join(r.st.Dir(), "rules", "*"))
	for _, f := range left {
		if s.Engineers[strings.TrimSuffix(filepath.Base(f), ".json")] == nil {
			r.t.Errorf("%s belongs to nobody", f)
		}
	}
}

// ---- operations ----

func TestStepOrder(t *testing.T) {
	r := open(t, t.TempDir(), true)
	id := r.create("Alex", false)
	a := r.st.Get().Engineers[id].Alloc
	var calls []string
	record := func(kind string, want ...string) {
		t.Helper()
		r.router.Edit(func(w *fake.World) { w.Calls = nil })
		r.want(r.do(id, kind), store.Done)
		r.router.Edit(func(w *fake.World) { calls = append([]string(nil), w.Calls...) })
		for i := range want {
			n := a.Instance
			if strings.HasPrefix(want[i], "WiFi") {
				n = a.VLAN
			}
			want[i] += " " + strconv.Itoa(n)
		}
		if !reflect.DeepEqual(calls, want) {
			t.Errorf("%s: %v, want %v", kind, calls, want)
		}
	}
	record("stop", "Gate.Close", "Instances.Stop")
	record("start", "Instances.Start", "Instances.Inspect", "Rules.Apply", "Profiles.ExitIP", "Network.Ensure", "Gate.State", "Instances.Healthy", "Instances.Inspect", "Gate.Open", "Instances.Inspect")
	record("reload", "Profiles.Prepare", "Instances.Load", "Instances.Healthy", "Instances.Inspect", "Instances.Healthy", "Rules.InForce", "Profiles.ExitIP", "Instances.Inspect", "Profiles.Keep", "Instances.Inspect")
	r.router.Edit(func(w *fake.World) { i := w.Instances[a.Instance]; i.Stiff = i.Made + 1 })
	record("reload", "Profiles.Prepare", "Instances.Load", "Gate.Close", "Instances.Restart", "Instances.Inspect", "Rules.Apply", "Instances.Inspect", "Instances.Healthy", "Rules.InForce", "Profiles.ExitIP", "Instances.Inspect", "Profiles.Keep",
		"Network.Ensure", "Gate.State", "Instances.Healthy", "Instances.Inspect", "Gate.Open", "Instances.Inspect")
	record("suspend", "Gate.Close", "WiFi.Disable", "Instances.Stop")
	record("resume", "Instances.Start", "Instances.Inspect", "Rules.Apply", "Profiles.ExitIP", "WiFi.Ensure", "Network.Ensure", "Instances.Healthy", "Instances.Inspect", "Gate.Open", "Instances.Inspect")
	record("delete", "Gate.Close", "WiFi.Delete", "Instances.Remove", "Network.Remove")
}

// The exit is checked before the network is opened, and a failure leaves it closed.
func TestFailedOnboardingStaysClosedAndCanBeRetried(t *testing.T) {
	for _, call := range []string{"Instances.Ensure", "Profiles.Prepare", "Network.Ensure", "WiFi.Ensure", "Instances.Start", "Instances.Inspect", "Rules.Apply", "Profiles.ExitIP", "Gate.Open"} {
		r := open(t, t.TempDir(), true)
		r.fail(call, "broken on purpose")
		id, op, err := r.e.Create(context.Background(), "admin", engine.NewEngineer{Name: "Alex", Email: "alex@example.com", Link: link})
		if err != nil {
			t.Fatal(err)
		}
		r.want(op, store.Failed)
		if eng := r.st.Get().Engineers[id]; eng.State != store.SetupIncomplete || r.openNet(id) {
			t.Errorf("%s failed: state %s, open %v", call, eng.State, r.openNet(id))
		}
		r.fail(call, "")
		again, err := r.e.Retry(id, "admin")
		if err != nil || again != op {
			t.Fatalf("retry: %v %v", again, err)
		}
		r.want(op, store.Done)
		if !r.openNet(id) || r.st.Get().Engineers[id].State != store.Online {
			t.Errorf("%s: not online after the retry", call)
		}
		r.consistent()
	}
}

func TestFailedDeleteKeepsTheSlotAndTheBlock(t *testing.T) {
	r := open(t, t.TempDir(), true)
	id := r.create("Alex", false)
	slot := r.st.Get().Engineers[id].Alloc.Slot
	handle := r.signIn("alex")
	r.fail("WiFi.Delete", "the controller does not answer")
	op := r.do(id, "delete")
	if _, err := r.e.FromSession(handle); err == nil {
		t.Error("the session still works")
	}
	r.want(op, store.Blocked)
	if r.openNet(id) || r.st.Get().Engineers[id].State != store.Deleting {
		t.Error("not blocked")
	}
	if b := r.create("Blake", false); r.st.Get().Engineers[b].Alloc.Slot == slot {
		t.Error("the reserved slot was given away")
	}
	r.fail("WiFi.Delete", "")
	if _, err := r.e.Retry(id, "admin"); err != nil {
		t.Fatal(err)
	}
	r.want(op, store.Done)
	r.consistent()
	if c := r.create("Casey", false); r.st.Get().Engineers[c].Alloc.Slot != slot {
		t.Error("the freed slot is not used again")
	}
}

func (r *rig) signIn(name string) string {
	r.t.Helper()
	h, _, err := r.e.SignIn(idtoken.Claims{Issuer: "https://id.example.com", Subject: "sub-" + name, Email: name + "@example.com", EmailVerified: true})
	if err != nil {
		r.t.Fatal(err)
	}
	return h
}

func TestStates(t *testing.T) {
	r := open(t, t.TempDir(), true)
	id := r.create("Alex", false)
	bad := func(kinds ...string) {
		t.Helper()
		for _, k := range kinds {
			_, err := r.e.Begin(id, k, "admin", nil)
			wantCode(t, err, "wrong_state")
		}
	}
	bad("start", "resume")
	r.want(r.do(id, "stop"), store.Done)
	bad("stop", "resume", "reload")
	r.want(r.do(id, "suspend"), store.Done)
	bad("stop", "start", "suspend", "reload")
	_, err := r.e.Retry(id, "admin")
	wantCode(t, err, "nothing_to_retry")
	_, err = r.e.Begin("eng_nobody", "stop", "admin", nil)
	wantCode(t, err, "not_found")
}

// A suspend does not wait for what runs, and what it cut off leaves nothing open.
func TestSuspendTakesOver(t *testing.T) {
	r := open(t, t.TempDir(), true)
	id := r.create("Alex", false)
	reached := make(chan struct{})
	r.router.Before = func(ctx context.Context, call string, _ int) error {
		if call == "Instances.Load" {
			close(reached)
			<-ctx.Done() // a reload that hangs
			return ctx.Err()
		}
		return nil
	}
	reload := r.do(id, "reload")
	<-reached
	_, err := r.e.Begin(id, "follow_on", "admin", nil)
	wantCode(t, err, "busy")
	r.want(r.do(id, "suspend"), store.Done)
	r.want(reload, store.Failed)
	r.idle()
	r.consistent()
}

// An operation that lost its turn while it waited must not close what was opened since.
func TestLateLoserTouchesNothing(t *testing.T) {
	r := open(t, t.TempDir(), true)
	var ids []string
	for _, n := range []string{"Alex", "Blake", "Casey"} {
		ids = append(ids, r.create(n, false))
	}
	hold := make(chan struct{})
	var held atomic.Int32
	r.router.Before = func(_ context.Context, call string, n int) error {
		if call == "Instances.Load" && n != 13 {
			held.Add(1)
			<-hold
		}
		return nil
	}
	r.do(ids[0], "reload")
	r.do(ids[1], "reload")
	for held.Load() < 2 {
		time.Sleep(time.Millisecond)
	}
	r.do(ids[2], "reload") // waits for a free place
	r.want(r.do(ids[2], "stop"), store.Done)
	start := r.do(ids[2], "start")
	close(hold)
	r.want(start, store.Done)
	r.idle()
	if !r.openNet(ids[2]) {
		t.Error("the operation that lost its turn closed the network")
	}
	r.consistent()
}

func TestReloadAllTwoAtATimeWithEachResult(t *testing.T) {
	r := open(t, t.TempDir(), true)
	var ids []string
	for i := range 6 {
		ids = append(ids, r.create(fmt.Sprintf("Eng%d", i), false))
	}
	r.want(r.do(ids[5], "stop"), store.Done)
	var now, most atomic.Int32
	r.router.Before = func(_ context.Context, call string, n int) error {
		if call != "Instances.Load" {
			return nil
		}
		v := now.Add(1)
		for m := most.Load(); v > m && !most.CompareAndSwap(m, v); m = most.Load() {
		}
		time.Sleep(20 * time.Millisecond)
		now.Add(-1)
		if n == 13 {
			return &backend.Error{Message: "the core does not start"}
		}
		return nil
	}
	r.router.Edit(func(w *fake.World) { w.Calls = nil })
	op, err := r.e.ReloadAll("admin")
	if err != nil {
		t.Fatal(err)
	}
	o := r.want(op, store.Failed)
	if m := most.Load(); m != 2 {
		t.Errorf("%d reloads at the same time, want 2", m)
	}
	for i, st := range o.Steps {
		want := store.Done
		if i == 2 {
			want = store.Failed
		}
		if st.State != want || st.Name != "reload:"+ids[i] {
			t.Errorf("step %d: %+v", i, st)
		}
	}
	if len(o.Steps) != 5 {
		t.Errorf("%d steps: a stopped engineer must not be reloaded", len(o.Steps))
	}
	// nobody was interrupted, and the one that failed runs the last working profile
	for _, c := range r.calls() {
		if strings.HasPrefix(c, "Gate.Close") {
			t.Errorf("%s was called", c)
		}
	}
	if eng := r.st.Get().Engineers[ids[2]]; eng.Warning == "" || !strings.Contains(o.Steps[2].Message, "stayed open") {
		t.Errorf("warning %q, message %q", eng.Warning, o.Steps[2].Message)
	}
	r.consistent()
}

func TestFailedRefreshKeepsTheProfile(t *testing.T) {
	r := open(t, t.TempDir(), true)
	id := r.create("Alex", false)
	r.fail("Profiles.Prepare", "no answer from "+link)
	o := r.want(r.do(id, "reload"), store.Failed)
	if r.st.Get().Engineers[id].Warning != "profile_refresh_failed" || !r.openNet(id) {
		t.Error("no warning, or not online")
	}
	if m := o.Steps[0].Message; !strings.Contains(m, "not interrupted") || strings.Contains(m, "tok3n") || strings.Contains(m, "sub.example.net") {
		t.Errorf("message: %s", m)
	}
}

func TestRules(t *testing.T) {
	r := open(t, t.TempDir(), true)
	id := r.create("Alex", false)
	p, err := r.e.SetPersonal(id, 0, rule("One.example.com."), false)
	if err != nil || p.Rev != 1 || p.Rules[0].Value != "one.example.com" {
		t.Fatalf("%+v %v", p, err)
	}
	_, err = r.e.SetPersonal(id, 0, rule("two.example.com"), false)
	wantCode(t, err, "stale_rev")
	if p, err = r.e.SetPersonal(id, 1, rule("two.example.com"), false); err != nil || len(p.History) != 2 {
		t.Fatalf("%+v %v", p, err)
	}
	if p, err = r.e.SetPersonal(id, 2, nil, true); err != nil || p.Rev != 3 || p.Rules[0].Value != "one.example.com" {
		t.Fatalf("undo: %+v %v", p, err)
	}
	r.consistent()

	// the new rules fail once: the last working ones come back
	r.router.Before = func(_ context.Context, call string, _ int) error {
		if call == "Rules.Apply" {
			r.router.Before = nil
			return &backend.Error{Message: "read-back differs"}
		}
		return nil
	}
	_, err = r.e.SetPersonal(id, 3, rule("bad.example.com"), false)
	wantCode(t, err, "apply_failed_restored")
	if got, _ := r.st.LoadRules(id); got.Rev != 3 || !r.openNet(id) {
		t.Errorf("after the restore: %+v", got)
	}
	r.consistent()

	// both fail: nobody knows what is in force, so it is closed
	r.fail("Rules.Apply", "the core refuses")
	_, err = r.e.SetPersonal(id, 3, rule("bad.example.com"), false)
	wantCode(t, err, "instance_down")
	if r.openNet(id) || r.e.Health(context.Background(), r.st.Get().Engineers[id]) != store.Unhealthy {
		t.Error("unknown rules, and the network is open")
	}
	r.fail("Rules.Apply", "")
	op, err := r.e.Retry(id, "admin")
	if err != nil {
		t.Fatal(err)
	}
	r.want(op, store.Done)
	r.consistent()

	r.want(r.do(id, "stop"), store.Done)
	_, err = r.e.SetPersonal(id, 3, rule("x.example.com"), false)
	wantCode(t, err, "instance_down")
}

func TestPersonalRangesMayNotCoverOurNetworks(t *testing.T) {
	r := open(t, t.TempDir(), true)
	id := r.create("Alex", false)
	r.live.Addrs = []netip.Addr{netip.MustParseAddr("203.0.113.7")}
	for _, v := range []string{"192.168.77.0/24", "10.40.1.0/24", "198.19.0.0/24", "203.0.113.0/24", "127.0.0.1"} {
		_, err := r.e.SetPersonal(id, 0, []rules.Rule{{Type: rules.IPCIDR, Value: v, Target: rules.Direct}}, false)
		wantCode(t, err, "invalid_rule")
	}
	if _, err := r.e.SetPersonal(id, 0, []rules.Rule{{Type: rules.IPCIDR, Value: "198.51.100.0/24", Target: rules.Direct}}, false); err != nil {
		t.Error(err)
	}
}

func TestCompanyRulesAreForEveryoneOrNobody(t *testing.T) {
	r := open(t, t.TempDir(), true)
	r.create("Alex", false)
	b := r.create("Blake", false)
	set := func(rev int, v string) *store.Op {
		t.Helper()
		op, err := r.e.SetCompanyRules("admin", rev, rule(v))
		if err != nil {
			t.Fatal(err)
		}
		return r.wait(op)
	}
	if o := set(0, "one.example.com"); o.State != store.Done {
		t.Fatalf("%+v", o)
	}
	n := r.st.Get().Engineers[b].Alloc.Instance
	var once sync.Once
	r.router.Before = func(_ context.Context, call string, i int) (err error) {
		if call == "Rules.Apply" && i == n {
			once.Do(func() { err = &backend.Error{Message: "read-back differs"} })
		}
		return err
	}
	if o := set(1, "two.example.com"); o.State != store.Failed {
		t.Fatalf("%+v", o)
	}
	if c := r.st.Get().Company; c.Rev != 1 || c.Rules[0].Value != "one.example.com" {
		t.Errorf("stored: %+v", c)
	}
	r.consistent()
	_, err := r.e.SetCompanyRules("admin", 0, rule("x.example.com"))
	wantCode(t, err, "stale_rev")
}

func TestFollow(t *testing.T) {
	r := open(t, t.TempDir(), true)
	a, b := r.create("Alex", true), r.create("Blake", false)
	now := func(id string) string {
		v := ""
		n := r.st.Get().Engineers[id].Alloc.Instance
		r.router.Edit(func(w *fake.World) { v = w.Instances[n].Now["Main"] })
		return v
	}
	if now(a) != "node-2" || now(b) != "node-1" {
		t.Fatalf("at onboarding: %s %s", now(a), now(b))
	}
	sel := func(node string) {
		t.Helper()
		op, err := r.e.SelectControl(context.Background(), "admin", backend.Selection{Group: "Main", Node: node})
		if err != nil {
			t.Fatal(err)
		}
		r.want(op, store.Done)
	}
	sel("node-1")
	if now(a) != "node-1" {
		t.Error("the follower did not follow")
	}
	sel("node-3") // the engineers' profiles do not have it
	if eng := r.st.Get().Engineers[a]; now(a) != "node-1" || len(eng.FollowMissing) != 1 {
		t.Errorf("missing node: %s %v", now(a), eng.FollowMissing)
	}
	sel("node-2")
	op, err := r.e.Begin(b, "follow_on", "admin", func(e *store.Engineer) error { e.Follow = true; return nil })
	if err != nil {
		t.Fatal(err)
	}
	r.want(op, store.Done)
	if now(b) != "node-2" {
		t.Error("turning follow on did not catch up")
	}
	_, err = r.e.SelectControl(context.Background(), "admin", backend.Selection{Group: "Main", Node: "nope"})
	wantCode(t, err, "bad_request")
}

// A reboot removes networks and processes; the next start brings back exactly the people
// who were online.
func TestReboot(t *testing.T) {
	dir := t.TempDir()
	r := open(t, dir, true)
	on, off := r.create("Alex", false), r.create("Blake", false)
	r.want(r.do(off, "stop"), store.Done)
	r.close()
	fake.New(filepath.Join(dir, "world.json")).Edit(func(w *fake.World) {
		w.Nets = nil
		for n, i := range w.Instances {
			i.Running = n == 10
		}
	})
	r = openBoot(t, dir, true, "boot-2")
	r.idle()
	if !r.openNet(on) || r.openNet(off) {
		t.Errorf("open: %v %v", r.openNet(on), r.openNet(off))
	}
	r.consistent()
}

// ---- sign-in and sessions ----

func TestFirstSignInBindsTheAccount(t *testing.T) {
	r := open(t, t.TempDir(), true)
	id := r.create("Alex", false)
	c := idtoken.Claims{Issuer: "https://id.example.com", Subject: "s1", Email: "ALEX@example.com"}
	_, _, err := r.e.SignIn(c)
	wantCode(t, err, "no_profile") // the email is not verified
	c.EmailVerified = true
	if _, _, err = r.e.SignIn(c); err != nil {
		t.Fatal(err)
	}
	// someone else who now has that email does not get the profile
	_, _, err = r.e.SignIn(idtoken.Claims{Issuer: c.Issuer, Subject: "s2", Email: c.Email, EmailVerified: true})
	wantCode(t, err, "no_profile")
	// the same subject at another issuer is another person
	_, _, err = r.e.SignIn(idtoken.Claims{Issuer: "https://other.example.com", Subject: "s1", Email: c.Email, EmailVerified: true})
	wantCode(t, err, "no_profile")
	// the bound person may change their email
	h, _, err := r.e.SignIn(idtoken.Claims{Issuer: c.Issuer, Subject: "s1", Email: "new@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if eng, err := r.e.FromSession(h); err != nil || eng.ID != id {
		t.Errorf("%v %v", eng, err)
	}
	r.want(r.do(id, "suspend"), store.Done)
	_, err = r.e.FromSession(h)
	wantCode(t, err, "session_expired")
	_, _, err = r.e.SignIn(idtoken.Claims{Issuer: c.Issuer, Subject: "s1"})
	wantCode(t, err, "suspended")
}

func TestSessionsEndAfterEightHours(t *testing.T) {
	dir := t.TempDir()
	r := open(t, dir, true)
	r.create("Alex", false)
	now := time.Now()
	e := engine.New(engine.Options{Store: r.st, Log: r.e.Log, Config: automatic(), Backends: r.router.Backends(),
		Live: r.live, Now: func() time.Time { return now }, Logger: slog.Default()})
	h, exp, err := e.SignIn(idtoken.Claims{Issuer: "i", Subject: "s", Email: "alex@example.com", EmailVerified: true})
	if err != nil || exp.Sub(now) > 8*time.Hour {
		t.Fatal(exp, err)
	}
	now = now.Add(8*time.Hour - 2*time.Second)
	if _, err := e.FromSession(h); err != nil {
		t.Error(err)
	}
	now = now.Add(2 * time.Second)
	_, err = e.FromSession(h)
	wantCode(t, err, "session_expired")
}

// ---- refusals at onboarding ----

func TestCreateRefusals(t *testing.T) {
	r := open(t, t.TempDir(), true)
	r.create("Alex", false)
	try := func(in engine.NewEngineer) error {
		_, _, err := r.e.Create(context.Background(), "admin", in)
		return err
	}
	good := engine.NewEngineer{Name: "Blake", Email: "blake@example.com", Link: link}
	for _, c := range []struct {
		field string
		edit  func(*engine.NewEngineer)
	}{
		{"name", func(e *engine.NewEngineer) { e.Name = "" }},
		{"name", func(e *engine.NewEngineer) { e.Name = "a\nb" }},
		{"email", func(e *engine.NewEngineer) { e.Email = "nobody" }},
		{"subscription", func(e *engine.NewEngineer) { e.Link = "file:///etc/passwd-sEcret" }},
		{"subscription", func(e *engine.NewEngineer) { e.Link = "sEcret%zz://" }},
	} {
		in := good
		c.edit(&in)
		err := try(in)
		wantCode(t, err, "bad_request")
		if e := err.(*engine.Error); e.Field != c.field || strings.Contains(e.Message, "sEcret") {
			t.Errorf("%+v", e)
		}
	}
	in := good
	in.Email = "Alex@Example.com"
	wantCode(t, try(in), "email_in_use")

	r.live.Snap.VLANs = []live.VLAN{{ID: 402, Where: "interface eth0.402"}}
	err := try(good)
	wantCode(t, err, "clash")
	if e := err.(*engine.Error); e.Field != "vlan_base" || !strings.Contains(e.Message, "eth0.402") {
		t.Errorf("%+v", e)
	}
	r.live.Snap.VLANs = nil
	r.live.Err = fmt.Errorf("netlink is broken")
	wantCode(t, try(good), "live_read_failed")
	r.live.Err = nil
	if n := len(r.st.Get().Engineers); n != 1 {
		t.Errorf("%d engineers after refusals", n)
	}
}

// The shipped daemon has no parts yet: it must refuse, not pretend.
func TestWithoutPartsNothingStarts(t *testing.T) {
	r := open(t, t.TempDir(), false)
	r.e.Backends = backend.Set{}
	_, _, err := r.e.Create(context.Background(), "admin", engine.NewEngineer{Name: "Alex", Email: "a@example.com", Link: link})
	wantCode(t, err, "not_ready")
	_, err = r.e.ReloadAll("admin")
	wantCode(t, err, "not_ready")
	if p := r.e.Preflight(context.Background()); len(p) < 6 {
		t.Errorf("preflight: %v", p)
	}
}

// ---- secrets ----

func TestNoSecretGetsOut(t *testing.T) {
	r := open(t, t.TempDir(), true)
	id := r.create("Alex", false)
	pw := r.st.Get().Engineers[id].WiFiPassword.Reveal()
	// a careless part: a plain error and a shown one, both with the link and the password
	r.router.Before = func(_ context.Context, call string, _ int) error {
		if call == "Instances.Load" {
			return fmt.Errorf("Get %q: dial tcp: refused, path /feed/tok3n-Alpha-9f8e7d, password %s", link, pw)
		}
		if call == "Gate.Close" {
			return nil
		}
		return nil
	}
	r.want(r.do(id, "reload"), store.Failed)
	r.router.Before = nil
	r.fail("Instances.Load", "cannot fetch "+link+" with "+pw)
	op, err := r.e.Retry(id, "admin")
	if err != nil {
		t.Fatal(err)
	}
	r.want(op, store.Failed)
	_, err = r.e.ReloadAll("admin")
	if err != nil {
		t.Fatal(err)
	}
	r.idle()
	logFile, err := os.ReadFile(filepath.Join(r.st.Dir(), "log.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	shown := r.log.String() + string(logFile) + fmt.Sprintf("%+v %#v", *r.st.Get().Engineers[id], *r.st.Get().Engineers[id])
	for _, o := range r.st.Get().Ops {
		shown += fmt.Sprintf("%+v", *o)
	}
	for _, s := range []string{"tok3n", "s3cretQuery", "sub.example.net", pw} {
		if strings.Contains(shown, s) {
			t.Errorf("%q got out:\n%s", s, shown)
		}
	}
	if !strings.Contains(r.log.String(), secret.Hidden) {
		t.Error("the failure was not logged at all")
	}
}

// When the firewall cannot be changed, a stop, suspend or delete still cuts the person off
// by every other means: a stopped core has no way to the internet.
// The office allow-list does not go through the core, so the block is repeated until it works.
func TestFailedBlockStillCutsOff(t *testing.T) {
	for _, kind := range []string{"stop", "suspend", "delete"} {
		r := open(t, t.TempDir(), true)
		r.e.RetryEvery = 30 * time.Millisecond
		id := r.create("Alex", false)
		a := r.st.Get().Engineers[id].Alloc
		r.fail("Gate.Close", "nft does not answer")
		op := r.do(id, kind)
		o := r.wait(op)
		if o.State != store.Blocked && o.State != store.Failed || !strings.Contains(o.Steps[0].Message, "nft does not answer") ||
			!strings.Contains(o.Steps[0].Message, "may still be open") {
			t.Errorf("%s: %+v", kind, o)
		}
		r.router.Edit(func(w *fake.World) {
			if w.Instances[a.Instance].Running {
				t.Errorf("%s: the block failed and the core still runs", kind)
			}
			if u := w.WiFi[id]; (u != nil && u.Enabled) != (kind == "stop") {
				t.Errorf("%s: Wi-Fi %+v", kind, u)
			}
		})
		if !r.openNet(id) {
			t.Fatalf("%s: the test needs a network that is still open", kind)
		}
		r.fail("Gate.Close", "")
		for end := time.Now().Add(3 * time.Second); r.openNet(id); time.Sleep(time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("%s: the block is not repeated", kind)
			}
		}
		if _, err := r.e.Retry(id, "admin"); err != nil {
			t.Fatal(err)
		}
		r.want(op, store.Done)
		r.consistent()
	}
}

// After a restart nobody's network opens before their exit is checked again, and a check
// that fails is repeated until it passes.
func TestReconcileChecksTheExit(t *testing.T) {
	dir := t.TempDir()
	r := open(t, dir, true)
	id := r.create("Alex", false)
	r.close()
	r = openBoot(t, dir, false, "boot-2")
	r.e.RetryEvery = 20 * time.Millisecond
	r.fail("Profiles.ExitIP", "no answer")
	if err := r.e.Start(); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(5 * time.Second); r.st.Get().Engineers[id].Fault == ""; time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the network opened without an exit check")
		}
	}
	if r.openNet(id) {
		t.Error("the network is open although the exit check failed")
	}
	r.fail("Profiles.ExitIP", "")
	for end := time.Now().Add(5 * time.Second); r.st.Get().Engineers[id].Fault != "" || !r.openNet(id); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("not repeated: %+v", r.st.Get().Engineers[id])
		}
	}
}

// A retry decides on what is true when it is accepted: it must not open the network of a
// person who was suspended a moment before.
func TestRetryAgainstSuspend(t *testing.T) {
	r := open(t, t.TempDir(), true)
	id := r.create("Alex", false)
	for range 40 {
		r.want(r.do(id, "stop"), store.Done)
		r.fail("Instances.Start", "no")
		r.want(r.do(id, "start"), store.Failed)
		r.fail("Instances.Start", "")
		done := make(chan struct{})
		go func() { defer close(done); _, _ = r.e.Retry(id, "admin") }()
		for {
			if _, err := r.e.Begin(id, "suspend", "admin", nil); err == nil {
				break
			}
		}
		<-done
		r.idle()
		if eng := r.st.Get().Engineers[id]; eng.State != store.Suspended || r.openNet(id) {
			t.Fatalf("state %s, network open %v", eng.State, r.openNet(id))
		}
		r.want(r.do(id, "resume"), store.Done)
	}
}

// An allow-list that could not be set gives way to the stored one, or to none; a restart
// sets the stored one again.
func TestFailedAccessListIsTakenBack(t *testing.T) {
	dir := t.TempDir()
	r := open(t, dir, true)
	list := func(a string) store.OfficeAccess {
		return store.OfficeAccess{Rev: r.st.Get().Access.Rev, Rules: []backend.AccessRule{{Address: a, Protocol: "tcp", Port: 443}}}
	}
	set := func(a, state string) *store.Op {
		op, err := r.e.SetOfficeAccess("admin", list(a))
		if err != nil {
			t.Fatal(err)
		}
		return r.want(op, state)
	}
	inForce := func() (out string) {
		r.router.Edit(func(w *fake.World) {
			for _, x := range w.Access {
				out += x.Address
			}
		})
		return out
	}
	set("192.0.2.10", store.Done)
	// it writes half and then fails
	r.router.Edit(func(w *fake.World) { w.Access = list("192.0.2.66").Rules })
	var once sync.Once
	r.router.Before = func(_ context.Context, call string, _ int) (err error) {
		if call == "Network.SetOfficeAccess" {
			once.Do(func() { err = errors.New("nft does not answer") })
		}
		return err
	}
	set("192.0.2.66", store.Failed)
	if got := inForce(); got != "192.0.2.10" {
		t.Errorf("after a failure the list in force is %q", got)
	}
	r.idle()
	r.close()
	r = open(t, dir, false)
	r.router.Edit(func(w *fake.World) { w.Access = nil })
	if err := r.e.Start(); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(3 * time.Second); inForce() != "192.0.2.10"; time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("after a restart the list in force is %q", inForce())
		}
	}
}

// U+212A, the Kelvin sign, becomes an ASCII k in lower case: another mailbox.
func TestLookalikeEmailBindsNobody(t *testing.T) {
	r := open(t, t.TempDir(), true)
	id := r.create("Kim", false)
	_, _, err := r.e.SignIn(idtoken.Claims{Issuer: "https://id.example.com", Subject: "x", Email: "\u212aim@example.com", EmailVerified: true})
	wantCode(t, err, "no_profile")
	if r.st.Get().Engineers[id].Subject != "" {
		t.Error("the account was bound")
	}
}

// A restart does not forget a block that failed.
func TestFailedBlockIsRepeatedAfterARestart(t *testing.T) {
	for _, kind := range []string{"stop", "suspend", "delete"} {
		dir := t.TempDir()
		r := open(t, dir, true)
		id := r.create("Alex", false)
		r.fail("Gate.Close", "nft does not answer")
		r.wait(r.do(id, kind))
		r.close()
		r = open(t, dir, false)
		r.e.RetryEvery = 20 * time.Millisecond
		if err := r.e.Start(); err != nil {
			t.Fatal(err)
		}
		r.idle()
		if !r.openNet(id) {
			t.Fatalf("%s: the test needs a network that is still open", kind)
		}
		r.fail("Gate.Close", "")
		for end := time.Now().Add(3 * time.Second); r.openNet(id); time.Sleep(time.Millisecond) {
			if time.Now().After(end) {
				t.Errorf("%s: the block is not repeated", kind)
				break
			}
		}
	}
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(4 * time.Second); !ok(); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("never: %s", what)
		}
	}
}

// breakDisk makes every write of the state fail until the returned function is called.
func breakDisk(t *testing.T, dir string) func() {
	t.Helper()
	p := filepath.Join(dir, "state", "state.json.tmp")
	if err := os.MkdirAll(filepath.Join(p, "x"), 0o700); err != nil {
		t.Error(err)
	}
	return func() { _ = os.RemoveAll(p) }
}

func TestReconcileBlocksFirst(t *testing.T) {
	dir := t.TempDir()
	r := open(t, dir, true)
	r.create("Alex", false)
	r.close()
	r = openBoot(t, dir, false, "boot-2")
	var mu sync.Mutex
	var calls []string
	r.router.Before = func(_ context.Context, call string, _ int) error {
		mu.Lock()
		defer mu.Unlock()
		calls = append(calls, call)
		return nil
	}
	if err := r.e.Start(); err != nil {
		t.Fatal(err)
	}
	r.idle()
	mu.Lock()
	defer mu.Unlock()
	block, begin := slices.Index(calls, "Gate.Close"), slices.Index(calls, "Instances.Start")
	if block < 0 || begin < 0 || block > begin {
		t.Errorf("the instance is rebuilt behind an open network: %v", calls)
	}
}

// The network is open and then that cannot be written: it is closed again, and the
// operation ends as failed once the disk works.
func TestBrokenDiskLeavesNothingOpen(t *testing.T) {
	dir := t.TempDir()
	r := open(t, dir, true)
	r.e.RetryEvery = 20 * time.Millisecond
	id := r.create("Alex", false)
	r.want(r.do(id, "suspend"), store.Done)
	var repair func()
	broken := make(chan struct{})
	var once sync.Once
	r.router.Before = func(_ context.Context, call string, _ int) error {
		if call == "Gate.Open" {
			once.Do(func() { repair = breakDisk(t, dir); close(broken) })
		}
		return nil
	}
	op := r.do(id, "resume")
	<-broken
	time.Sleep(100 * time.Millisecond)
	if r.openNet(id) {
		t.Error("recorded as suspended, and the network is open")
	}
	repair()
	r.want(op, store.Failed)
	if l := entries(t, r); l[0].Result != store.Failed && l[len(l)-1].Result != store.Failed {
		t.Errorf("the log does not say that it failed: %+v", l)
	}
	if _, err := r.e.Retry(id, "admin"); err != nil {
		t.Fatal(err)
	}
	r.want(op, store.Done)
	r.consistent()
}

// Company rules are stored only when every step is known to have been done.
func TestCompanyRulesNeedEveryStep(t *testing.T) {
	dir := t.TempDir()
	r := open(t, dir, true)
	r.e.RetryEvery = 20 * time.Millisecond
	a := r.create("Alex", false)
	r.create("Blake", false)
	lost, goOn := make(chan func(), 1), make(chan struct{})
	var once sync.Once
	n := r.st.Get().Engineers[a].Alloc.Instance
	r.router.Before = func(_ context.Context, call string, i int) error {
		if call != "Rules.Apply" {
			return nil
		}
		if i == n {
			once.Do(func() {
				for running := 0; running < 2; time.Sleep(time.Millisecond) {
					running = 0
					for _, o := range r.st.Get().Ops {
						for _, st := range o.Steps {
							if o.State == store.Running && st.State == store.Running {
								running++
							}
						}
					}
				}
				lost <- breakDisk(t, dir)
			})
			return nil
		}
		<-goOn
		return nil
	}
	op, err := r.e.SetCompanyRules("admin", 0, rule("one.example.com"))
	if err != nil {
		t.Fatal(err)
	}
	repair := <-lost
	time.Sleep(100 * time.Millisecond) // the first engineer's step cannot be written
	repair()
	close(goOn)
	o := r.wait(op)
	if o.State != store.Failed || r.st.Get().Company.Rev != 0 {
		t.Errorf("revision %d, %+v", r.st.Get().Company.Rev, o)
	}
	r.consistent()
}

func TestNothingOpensWithoutTheAllowList(t *testing.T) {
	dir := t.TempDir()
	r := open(t, dir, true)
	id := r.create("Alex", false)
	r.close()
	r = open(t, dir, false)
	r.e.RetryEvery = 20 * time.Millisecond
	r.fail("Network.SetOfficeAccess", "nft does not answer")
	if err := r.e.Start(); err != nil {
		t.Fatal(err)
	}
	eventually(t, "a fault", func() bool { return r.st.Get().Engineers[id].Fault != "" })
	if r.openNet(id) {
		t.Error("the network is open and nobody knows the allow-list in force")
	}
	r.fail("Network.SetOfficeAccess", "")
	eventually(t, "open again", func() bool { return r.openNet(id) })
}

// Neither the new allow-list nor the old one nor an empty one can be set.
func TestUnknownAllowListClosesEverything(t *testing.T) {
	r := open(t, t.TempDir(), true)
	r.e.RetryEvery = 20 * time.Millisecond
	id := r.create("Alex", false)
	r.fail("Network.SetOfficeAccess", "nft does not answer")
	op, err := r.e.SetOfficeAccess("admin", store.OfficeAccess{Rules: []backend.AccessRule{{Address: "192.0.2.10", Protocol: "tcp", Port: 443}}})
	if err != nil {
		t.Fatal(err)
	}
	r.want(op, store.Failed)
	eventually(t, "closed", func() bool { return !r.openNet(id) && r.st.Get().Engineers[id].Fault != "" })
	r.fail("Network.SetOfficeAccess", "")
	eventually(t, "open again", func() bool { return r.openNet(id) })
}

// Someone changes the company rules before the reconciliation after a reboot begins.
func TestBusyStartIsReconciledLater(t *testing.T) {
	dir := t.TempDir()
	r := open(t, dir, true)
	id := r.create("Alex", false)
	r.close()
	r = open(t, dir, false)
	r.e.RetryEvery = 20 * time.Millisecond
	r.router.Edit(func(w *fake.World) { w.Nets = nil })
	started, goOn := make(chan struct{}), make(chan struct{})
	var once sync.Once
	var looks atomic.Int64
	r.router.Before = func(_ context.Context, call string, _ int) error {
		switch call {
		case "Network.Inspect": // the look before the reconciliation
			if looks.Add(1) == 2 {
				<-started
			}
		case "Rules.Apply":
			once.Do(func() { close(started); <-goOn })
		}
		return nil
	}
	if err := r.e.Start(); err != nil {
		t.Fatal(err)
	}
	if _, err := r.e.SetCompanyRules("admin", 0, rule("one.example.com")); err != nil {
		t.Fatal(err)
	}
	<-started
	time.Sleep(50 * time.Millisecond)
	close(goOn)
	eventually(t, "the network is back", func() bool { return r.openNet(id) })
}

func TestCompanyRollbackWithUnreadableRules(t *testing.T) {
	dir := t.TempDir()
	r := open(t, dir, true)
	a, b := r.create("Alex", false), r.create("Blake", false)
	n := r.st.Get().Engineers[b].Alloc.Instance
	var once sync.Once
	r.router.Before = func(_ context.Context, call string, i int) (err error) {
		if call == "Rules.Apply" && i == n {
			once.Do(func() {
				eventually(t, "the other one is done", func() bool {
					for _, o := range r.st.Get().Ops {
						for _, st := range o.Steps {
							if st.Name == "apply:"+a && st.State == store.Done {
								return true
							}
						}
					}
					return false
				})
				if e := os.WriteFile(filepath.Join(dir, "state", "rules", a+".json"), []byte("{broken"), 0o600); e != nil {
					t.Error(e)
				}
				err = &backend.Error{Message: "read-back differs"}
			})
		}
		return err
	}
	op, err := r.e.SetCompanyRules("admin", 0, rule("one.example.com"))
	if err != nil {
		t.Fatal(err)
	}
	r.want(op, store.Failed)
	if r.openNet(a) || r.st.Get().Engineers[a].Fault == "" {
		t.Error("withdrawn company rules stay in force on an open network")
	}
}

// ---- a restart of the daemon ----

// crowd sets up three engineers with rules of both kinds.
func (r *rig) crowd() (ids []string) {
	for _, n := range []string{"Alex", "Blake", "Casey"} {
		ids = append(ids, r.create(n, false))
	}
	op, err := r.e.SetCompanyRules("admin", 0, rule("company.example.com"))
	if err != nil {
		r.t.Fatal(err)
	}
	r.want(op, store.Done)
	if _, err := r.e.SetPersonal(ids[1], 0, rule("mine.example.com"), false); err != nil {
		r.t.Fatal(err)
	}
	return ids
}

// calls lists what was called on the router since this daemon was made.
func (r *rig) calls() (out []string) {
	r.router.Edit(func(w *fake.World) { out = slices.Clone(w.Calls) })
	return out
}

func (r *rig) call(name, id string) string {
	return fmt.Sprintf("%s %d", name, r.st.Get().Engineers[id].Alloc.Instance)
}

func TestRestartLeavesHealthyEngineersAlone(t *testing.T) {
	dir := t.TempDir()
	r := open(t, dir, true)
	ids := r.crowd()
	r.close()
	for range 2 { // the second restart may come while the first is still checking exits
		r = open(t, dir, false)
		ops := len(r.st.Get().Ops)
		if err := r.e.Start(); err != nil {
			t.Fatal(err)
		}
		for _, id := range ids {
			eventually(t, "the exit is checked again", func() bool { return slices.Contains(r.calls(), r.call("Profiles.ExitIP", id)) })
		}
		r.idle()
		for _, c := range r.calls() {
			name, _, _ := strings.Cut(c, " ")
			if !slices.Contains([]string{"Network.SetOfficeAccess", "Gate.State", "Network.Inspect", "Instances.Inspect", "Instances.Healthy", "Rules.InForce", "Profiles.ExitIP"}, name) {
				t.Errorf("a restart called %s", c)
			}
		}
		if n := len(r.st.Get().Ops); n != ops {
			t.Errorf("%d new operations", n-ops)
		}
		r.consistent()
		r.close()
	}
}

func TestRestartBlocksOnlyWhoDoesNotMatch(t *testing.T) {
	world := func(fn func(w *fake.World, i *fake.Instance, n *fake.Net)) func(*rig, string, string) {
		return func(r *rig, _, id string) {
			a := r.st.Get().Engineers[id].Alloc
			r.router.Edit(func(w *fake.World) { fn(w, w.Instances[a.Instance], w.Nets[a.CIDR.String()]) })
		}
	}
	unreadable := func(call string) func(*rig, string, string) {
		return func(r *rig, _, id string) {
			n := r.st.Get().Engineers[id].Alloc.Instance
			var once sync.Once
			r.router.Before = func(_ context.Context, c string, i int) (err error) {
				if c == call && i == n {
					once.Do(func() { err = errors.New("no answer") })
				}
				return err
			}
		}
	}
	for name, change := range map[string]func(r *rig, dir, id string){
		"another process":         world(func(_ *fake.World, i *fake.Instance, _ *fake.Net) { i.Starts++ }),
		"no process":              world(func(_ *fake.World, i *fake.Instance, _ *fake.Net) { i.Running = false }),
		"other configuration":     world(func(_ *fake.World, i *fake.Instance, _ *fake.Net) { i.Loaded++ }),
		"other rules":             world(func(_ *fake.World, i *fake.Instance, _ *fake.Net) { i.Rules.Personal = rule("odd.example.com") }),
		"network on another VLAN": world(func(w *fake.World, _ *fake.Instance, n *fake.Net) { n.VLAN = 999 }),
		"network unreadable":      unreadable("Network.Inspect"),
		"instance unreadable":     unreadable("Instances.Inspect"),
		"core does not answer":    unreadable("Instances.Healthy"),
		"rules unreadable":        unreadable("Rules.InForce"),
		"exit check fails":        unreadable("Profiles.ExitIP"),
		"a fault before": func(r *rig, _, id string) {
			_ = r.st.Update(func(s *store.State) error { s.Engineers[id].Fault = "reload failed"; return nil })
		},
		"personal rules unreadable": func(r *rig, dir, id string) {
			if err := os.WriteFile(filepath.Join(dir, "state", "rules", id+".json"), []byte("{broken"), 0o600); err != nil {
				t.Error(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			r := open(t, dir, true)
			ids := r.crowd()
			r.close()
			r = open(t, dir, false)
			r.e.RetryEvery = 20 * time.Millisecond
			change(r, dir, ids[1])
			if err := r.e.Start(); err != nil {
				t.Fatal(err)
			}
			block := r.call("Gate.Close", ids[1])
			if name != "exit check fails" && !slices.Contains(r.calls(), block) {
				t.Errorf("not blocked when Start returns: %v", r.calls())
			}
			eventually(t, "blocked", func() bool { return slices.Contains(r.calls(), block) })
			if name == "personal rules unreadable" {
				eventually(t, "a fault", func() bool { return r.st.Get().Engineers[ids[1]].Fault != "" })
				if r.openNet(ids[1]) {
					t.Error("open with rules nobody can read")
				}
			} else {
				eventually(t, "open again after the check", func() bool {
					return r.openNet(ids[1]) && r.st.Get().Engineers[ids[1]].Fault == ""
				})
			}
			for _, c := range r.calls() {
				for _, other := range []string{ids[0], ids[2]} {
					for _, call := range []string{"Gate.Close", "Gate.Open", "Instances.Start", "Instances.Stop", "Instances.Restart", "Instances.Load", "Rules.Apply"} {
						if c == r.call(call, other) {
							t.Errorf("another engineer: %s", c)
						}
					}
				}
			}
			if !r.openNet(ids[0]) || !r.openNet(ids[2]) {
				t.Error("another engineer is cut off")
			}
		})
	}
}

// After a boot nobody counts as open, whatever the router says. The same when the boot id
// cannot be read.
func TestRebootBlocksEveryone(t *testing.T) {
	for _, boot := range []string{"boot-2", ""} {
		dir := t.TempDir()
		r := open(t, dir, true)
		ids := r.crowd()
		r.close()
		r = openBoot(t, dir, false, boot)
		if err := r.e.Start(); err != nil {
			t.Fatal(err)
		}
		calls := r.calls()
		r.idle()
		for _, id := range ids {
			if !slices.Contains(calls, r.call("Gate.Close", id)) {
				t.Errorf("boot %q: %s is not blocked when Start returns: %v", boot, id, calls)
			}
		}
		r.consistent()
	}
}

// killedDuring returns the files as they are while call runs for one engineer, which is what
// a kill at that moment leaves.
func killedDuring(t *testing.T, call string, act func(r *rig, id string)) (string, []string) {
	t.Helper()
	dir, left := t.TempDir(), t.TempDir()
	r := open(t, dir, true)
	ids := r.crowd()
	n := r.st.Get().Engineers[ids[1]].Alloc.Instance
	taken := make(chan struct{})
	var once sync.Once
	r.router.Before = func(_ context.Context, c string, i int) error {
		if c == call && i == n {
			once.Do(func() {
				time.Sleep(100 * time.Millisecond) // the others finish their steps
				if err := os.CopyFS(left, os.DirFS(dir)); err != nil {
					t.Error(err)
				}
				close(taken)
			})
		}
		return nil
	}
	act(r, ids[1])
	<-taken
	return left, ids
}

func TestKillInTheMiddleBlocksOnlyThatEngineer(t *testing.T) {
	for name, c := range map[string]struct {
		call string
		act  func(r *rig, id string)
	}{
		"reload with a restart": {"Instances.Restart", func(r *rig, id string) { r.stiff(id); r.do(id, "reload") }},
		"follow": {"Follow.Copy", func(r *rig, id string) {
			_, err := r.e.Begin(id, "follow_on", "admin", func(p *store.Engineer) error { p.Follow = true; return nil })
			if err != nil {
				t.Error(err)
			}
		}},
		"company rules": {"Rules.Apply", func(r *rig, _ string) {
			if _, err := r.e.SetCompanyRules("admin", 1, rule("two.example.com")); err != nil {
				t.Error(err)
			}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			dir, ids := killedDuring(t, c.call, c.act)
			r := open(t, dir, true)
			if !slices.Contains(r.calls(), r.call("Gate.Close", ids[1])) {
				t.Errorf("not blocked when Start returns: %v", r.calls())
			}
			r.idle()
			for _, c := range r.calls() {
				if c == r.call("Gate.Close", ids[0]) || c == r.call("Gate.Close", ids[2]) {
					t.Errorf("another engineer: %s", c)
				}
			}
			r.consistent()
		})
	}
}

// The list was set and then the router restarted, before the end was written.
func TestRecoveredAccessListIsSetAgain(t *testing.T) {
	dir := t.TempDir()
	r := open(t, dir, false)
	list := []backend.AccessRule{{Address: "192.0.2.10", Protocol: "tcp", Port: 443}}
	err := r.st.Update(func(s *store.State) error {
		s.Ops["op_x"] = &store.Op{ID: "op_x", Kind: "office_access", State: store.Running, Attempt: 1, Created: time.Now(),
			Access: &store.OfficeAccess{Rev: 1, Rules: list}, Steps: []store.Step{{Name: "set_access", State: store.Done}}}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.e.Start(); err != nil {
		t.Fatal(err)
	}
	r.want("op_x", store.Done)
	r.router.Edit(func(w *fake.World) {
		if !slices.Equal(w.Access, list) || r.st.Get().Access.Rev != 1 {
			t.Errorf("in force %v, stored %v", w.Access, r.st.Get().Access)
		}
	})
}

// A stop that was accepted cuts off even when its progress cannot be written.
func TestStopWithABrokenDisk(t *testing.T) {
	dir := t.TempDir()
	r := open(t, dir, true)
	r.e.RetryEvery = 20 * time.Millisecond
	id := r.create("Alex", false)
	var repair func()
	var once sync.Once
	r.st.Hook = func(p string) {
		if p == "after write state.json" {
			once.Do(func() { repair = breakDisk(t, dir) })
		}
	}
	op := r.do(id, "stop")
	eventually(t, "blocked", func() bool { return !r.openNet(id) })
	// the gate closes before the worker has noticed the disk; the core is stopped after that
	eventually(t, "the core stopped", func() bool { return slices.Contains(r.calls(), r.call("Instances.Stop", id)) })
	repair()
	r.want(op, store.Failed)
	if _, err := r.e.Retry(id, "admin"); err != nil {
		t.Fatal(err)
	}
	r.want(op, store.Done)
	r.consistent()
}

// A block that hangs uses up its own time only.
func TestHangingBlockDoesNotStopTheRest(t *testing.T) {
	r := open(t, t.TempDir(), true)
	r.e.RetryEvery, r.e.StepTimeout = 20*time.Millisecond, 60*time.Millisecond
	id := r.create("Alex", false)
	var works atomic.Bool
	r.router.Before = func(ctx context.Context, call string, _ int) error {
		if call == "Gate.Close" && !works.Load() {
			<-ctx.Done()
			return ctx.Err()
		}
		return nil
	}
	r.want(r.do(id, "suspend"), store.Blocked)
	r.router.Edit(func(w *fake.World) {
		if w.Instances[r.st.Get().Engineers[id].Alloc.Instance].Running || w.WiFi[id].Enabled {
			t.Error("the core still runs, or the Wi-Fi password still works")
		}
	})
	works.Store(true)
	eventually(t, "blocked", func() bool { return !r.openNet(id) })
}

// A reload that fails and cannot be closed either: closing is repeated for someone online too.
func TestFailedCleanupIsRepeated(t *testing.T) {
	r := open(t, t.TempDir(), true)
	r.e.RetryEvery = 20 * time.Millisecond
	id := r.create("Alex", false)
	r.stiff(id)
	r.fail("Gate.Close", "nft does not answer")
	r.want(r.do(id, "reload"), store.Failed)
	if !r.openNet(id) {
		t.Fatal("the test needs a network that is still open")
	}
	r.fail("Gate.Close", "")
	eventually(t, "closed", func() bool { return !r.openNet(id) })
	op, err := r.e.Retry(id, "admin")
	if err != nil {
		t.Fatal(err)
	}
	r.want(op, store.Done)
	time.Sleep(80 * time.Millisecond) // nothing old closes it again
	r.consistent()
}

// A suspend was accepted, then the daemon died, and now the disk is full.
func TestStartWithABrokenDiskStillBlocks(t *testing.T) {
	dir := t.TempDir()
	r := open(t, dir, true)
	id, other := r.create("Alex", false), r.create("Blake", false)
	r.close()
	r = open(t, dir, false)
	r.e.RetryEvery = 20 * time.Millisecond
	err := r.st.Update(func(s *store.State) error {
		s.Engineers[id].State, s.Engineers[id].LastOp = store.Suspended, "op_x"
		op := &store.Op{ID: "op_x", Kind: "suspend", Engineer: id, State: store.Running, Attempt: 1, Created: time.Now()}
		for _, n := range []string{"block", "end_sessions", "disable_wifi", "stop_instance"} {
			op.Steps = append(op.Steps, store.Step{Name: n, State: store.Pending})
		}
		s.Ops["op_x"] = op
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	repair := breakDisk(t, dir)
	if err := r.e.Start(); err != nil {
		t.Errorf("the daemon gives up: %v", err)
	}
	if r.openNet(id) || !r.openNet(other) {
		t.Errorf("open: %v, the other %v", r.openNet(id), r.openNet(other))
	}
	repair()
	r.want("op_x", store.Done)
	r.idle()
	r.consistent()
}

// An administrator's reload succeeds while a failed reconciliation waits for its next try.
func TestReconcileGivesWayToAReload(t *testing.T) {
	dir := t.TempDir()
	r := open(t, dir, true)
	id := r.create("Alex", false)
	r.close()
	r = openBoot(t, dir, false, "boot-2")
	r.e.RetryEvery = 150 * time.Millisecond
	r.fail("Profiles.ExitIP", "no answer")
	if err := r.e.Start(); err != nil {
		t.Fatal(err)
	}
	eventually(t, "a fault", func() bool { return r.st.Get().Engineers[id].Fault != "" })
	r.fail("Profiles.ExitIP", "")
	r.idle()
	r.want(r.do(id, "reload"), store.Done)
	before := len(r.calls())
	time.Sleep(400 * time.Millisecond)
	if late := r.calls()[before:]; len(late) != 0 {
		t.Errorf("after the reload: %v", late)
	}
}

// ---- old knowledge and full disks ----

// The check in the background passes, but what it found cannot be written.
func TestFullDiskDoesNotBlockTheHealthy(t *testing.T) {
	dir := t.TempDir()
	r := open(t, dir, true)
	id := r.create("Alex", false)
	r.close()
	r = open(t, dir, false)
	r.e.RetryEvery = 20 * time.Millisecond
	repair := breakDisk(t, dir)
	if err := r.e.Start(); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the exit is checked", func() bool { return slices.Contains(r.calls(), r.call("Profiles.ExitIP", id)) })
	time.Sleep(60 * time.Millisecond)
	if !r.openNet(id) {
		t.Error("a healthy engineer was blocked because the disk is full")
	}
	repair()
	r.idle()
	if c := r.call("Gate.Close", id); slices.Contains(r.calls(), c) {
		t.Errorf("%s was called", c)
	}
	r.consistent()
}

// The exit is really down and the disk is full: blocked now, and back once both work.
func TestFailedRecheckOnAFullDiskRecovers(t *testing.T) {
	dir := t.TempDir()
	r := open(t, dir, true)
	id := r.create("Alex", false)
	r.close()
	r = open(t, dir, false)
	r.e.RetryEvery = 20 * time.Millisecond
	repair := breakDisk(t, dir)
	r.fail("Profiles.ExitIP", "no answer")
	if err := r.e.Start(); err != nil {
		t.Fatal(err)
	}
	eventually(t, "blocked", func() bool { return !r.openNet(id) })
	time.Sleep(60 * time.Millisecond)
	repair()
	eventually(t, "the fault is written", func() bool { return r.st.Get().Engineers[id].Fault != "" })
	r.fail("Profiles.ExitIP", "")
	eventually(t, "open again", func() bool { return r.openNet(id) && r.st.Get().Engineers[id].Fault == "" })
}

// While the daemon still continues another operation, an administrator reloads Alex. The
// reconciliation planned for Alex at the start must not come after it.
func TestStaleReconcileLeavesAReloadAlone(t *testing.T) {
	dir := t.TempDir()
	r := open(t, dir, true)
	id, other := r.create("Alex", false), r.create("Blake", false)
	r.close()
	r = openBoot(t, dir, false, "boot-2")
	r.e.RetryEvery = 100 * time.Millisecond
	err := r.st.Update(func(s *store.State) error { // Blake's reload was cut off
		s.Ops["op_x"] = &store.Op{ID: "op_x", Kind: "follow_on", Engineer: other, State: store.Running, Attempt: 1,
			Created: time.Now(), Steps: []store.Step{{Name: "follow_now", State: store.Pending}}}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	blake, opening, goOn := make(chan struct{}), make(chan struct{}), make(chan struct{})
	r.e.Hook = func(p string) {
		if p == "before step follow_now" {
			<-blake
		}
	}
	n := r.st.Get().Engineers[id].Alloc.Instance
	var once sync.Once
	r.router.Before = func(_ context.Context, call string, i int) error {
		if call == "Gate.Open" && i == n {
			once.Do(func() { close(opening); <-goOn })
		}
		return nil
	}
	if err := r.e.Start(); err != nil {
		t.Fatal(err)
	}
	reload := r.do(id, "reload")
	<-opening
	close(blake)
	time.Sleep(60 * time.Millisecond) // the start comes to Alex and finds them busy
	close(goOn)
	r.want(reload, store.Done)
	block := r.call("Gate.Close", id)
	count := func() (c int) {
		for _, x := range r.calls() {
			if x == block {
				c++
			}
		}
		return c
	}
	before := count()
	time.Sleep(300 * time.Millisecond)
	r.idle()
	if now := count(); now != before {
		t.Errorf("the network was blocked %d more times after the reload was done", now-before)
	}
	r.consistent()
}

// before is the fake router's hook.
type before = func(ctx context.Context, call string, instance int) error

// Whatever holds an engineer, a suspend gets its turn at once and ends the traffic.
func TestSuspendWaitsForNobody(t *testing.T) {
	hang := func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }
	for name, hold := range map[string]func(r *rig, id string, set func(before), reached func()){
		"cleanup in the background": func(r *rig, id string, set func(before), reached func()) {
			r.stiff(id)
			r.fail("Gate.Close", "nft does not answer")
			r.want(r.do(id, "reload"), store.Failed)
			set(func(ctx context.Context, call string, _ int) error {
				if call == "Gate.Close" && !r.suspended(id) {
					reached()
					return hang(ctx)
				}
				return nil
			})
			r.fail("Gate.Close", "") // after that, or the next try may have worked already
		},
		"cleanup after a failed reload": func(r *rig, id string, set func(before), reached func()) {
			var n atomic.Int32
			r.stiff(id)
			set(func(ctx context.Context, call string, _ int) error {
				if call == "Instances.Restart" {
					return errors.New("no")
				}
				if call == "Gate.Close" && !r.suspended(id) && n.Add(1) == 1 {
					reached()
					return hang(ctx)
				}
				return nil
			})
			r.do(id, "reload")
		},
		"old rules being restored": func(r *rig, id string, set func(before), reached func()) {
			var n atomic.Int32
			set(func(ctx context.Context, call string, _ int) error {
				if call != "Rules.Apply" {
					return nil
				}
				if n.Add(1) == 1 {
					return errors.New("no")
				}
				reached()
				return hang(ctx)
			})
			go func() { _, _ = r.e.SetPersonal(id, 0, rule("mine.example.com"), false) }()
		},
		"the allow-list being set": func(r *rig, id string, set func(before), reached func()) {
			setting := make(chan struct{})
			var once sync.Once
			set(func(ctx context.Context, call string, _ int) error {
				switch call {
				case "Network.SetOfficeAccess":
					once.Do(func() { close(setting) })
					return hang(ctx)
				case "Instances.Inspect": // the last thing before the network is opened
					reached()
				}
				return nil
			})
			if _, err := r.e.SetOfficeAccess("admin", store.OfficeAccess{}); err != nil {
				r.t.Fatal(err)
			}
			<-setting
			r.do(id, "reload")
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := open(t, t.TempDir(), true)
			r.e.RetryEvery, r.e.StepTimeout = 20*time.Millisecond, 1500*time.Millisecond
			var now atomic.Value
			now.Store(before(func(context.Context, string, int) error { return nil }))
			r.router.Before = func(ctx context.Context, call string, n int) error { return now.Load().(before)(ctx, call, n) }
			id := r.create("Alex", false)
			held := make(chan struct{})
			var once sync.Once
			hold(r, id, func(b before) { now.Store(b) }, func() { once.Do(func() { close(held) }) })
			<-held
			time.Sleep(20 * time.Millisecond)
			begin := time.Now()
			r.want(r.do(id, "suspend"), store.Done)
			if d := time.Since(begin); d > time.Second {
				t.Errorf("the suspend took %v", d)
			}
			r.router.Edit(func(w *fake.World) {
				if w.WiFi[id].Enabled {
					t.Error("the Wi-Fi password still works")
				}
			})
			if r.openNet(id) {
				t.Error("the network is open")
			}
		})
	}
}

func (r *rig) suspended(id string) bool { return r.st.Get().Engineers[id].State == store.Suspended }

// A call that does not obey its context holds the engineer. The traffic ends nevertheless.
func TestSuspendBlocksPastAStuckCall(t *testing.T) {
	r := open(t, t.TempDir(), true)
	id := r.create("Alex", false)
	stuck, goOn := make(chan struct{}), make(chan struct{})
	r.router.Before = func(_ context.Context, call string, _ int) error {
		if call == "Profiles.Prepare" {
			close(stuck)
			<-goOn
		}
		return nil
	}
	r.do(id, "reload")
	<-stuck
	op := r.do(id, "suspend")
	for end := time.Now().Add(time.Second); r.openNet(id) && time.Now().Before(end); {
		time.Sleep(time.Millisecond)
	}
	if r.openNet(id) {
		t.Error("the network stays open until the stuck call returns")
	}
	close(goOn)
	r.want(op, store.Done)
	r.idle()
	r.consistent()
}

// Cleanup that waits behind a reload gets the engineer before the suspend that took over the
// reload. It must not keep the suspend waiting.
func TestSuspendOvertakesWhoeverWaits(t *testing.T) {
	r := open(t, t.TempDir(), false)
	r.e.RetryEvery, r.e.StepTimeout = 20*time.Millisecond, 1500*time.Millisecond
	stuck, goOn := make(chan struct{}), make(chan struct{})
	var armed, wifi atomic.Bool
	r.router.Before = func(ctx context.Context, call string, _ int) error {
		if !armed.Load() {
			return nil
		}
		switch call {
		case "Profiles.Prepare":
			close(stuck)
			<-goOn
		case "WiFi.Disable":
			wifi.Store(true)
		case "Instances.Stop": // the suspend does this after the Wi-Fi, the cleanup before
			if !wifi.Load() {
				<-ctx.Done()
				return ctx.Err()
			}
		}
		return nil
	}
	if err := r.e.Start(); err != nil {
		t.Fatal(err)
	}
	id := r.create("Alex", false)
	r.stiff(id)
	r.fail("Gate.Close", "nft does not answer")
	r.want(r.do(id, "reload"), store.Failed) // its cleanup is repeated
	armed.Store(true)
	r.fail("Gate.Close", "")
	op, err := r.e.Retry(id, "admin")
	if err != nil {
		t.Skip("the cleanup was faster:", err)
	}
	<-stuck
	time.Sleep(60 * time.Millisecond) // the cleanup waits for its turn now
	begin := time.Now()
	suspend := r.do(id, "suspend")
	close(goOn)
	r.want(suspend, store.Done)
	r.want(op, store.Failed)
	if d := time.Since(begin); d > time.Second {
		t.Errorf("the suspend took %v", d)
	}
}

// A reconciliation could not write its end. While that waits for the disk, everyone is
// reloaded. Its old failure must not be put on an engineer who is online again.
func TestLateFailureIsNotPutOnANewerReload(t *testing.T) {
	dir := t.TempDir()
	r := open(t, dir, true)
	r.e.RetryEvery = 300 * time.Millisecond
	id := r.create("Alex", false)
	full := make(chan func(), 1)
	var once sync.Once
	r.router.Before = func(_ context.Context, call string, _ int) error {
		if call == "Instances.Restart" {
			once.Do(func() { full <- breakDisk(t, dir) })
		}
		return nil
	}
	r.stiff(id)
	reload := r.do(id, "reload")
	repair := <-full
	time.Sleep(30 * time.Millisecond)
	repair()
	all, err := r.e.ReloadAll("admin")
	if err != nil {
		t.Fatal(err)
	}
	r.want(all, store.Done)
	if r.st.Get().Ops[reload].State != store.Running {
		t.Skip("the old reload ended first")
	}
	r.want(reload, store.Failed)
	if f := r.st.Get().Engineers[id].Fault; f != "" || !r.openNet(id) {
		t.Errorf("open %v, fault %q", r.openNet(id), f)
	}
}

// A reload of everyone fails for one, and the disk is full: the fault is written later.
func TestFaultIsWrittenLater(t *testing.T) {
	dir := t.TempDir()
	r := open(t, dir, true)
	r.e.RetryEvery = 20 * time.Millisecond
	id := r.create("Alex", false)
	full := make(chan func(), 1)
	var once sync.Once
	r.router.Before = func(_ context.Context, call string, _ int) error {
		if call == "Instances.Restart" || call == "Instances.Start" { // recovery fails too, so the fault stays
			once.Do(func() { full <- breakDisk(t, dir) }) // it is tried again later
			return errors.New("no")
		}
		return nil
	}
	r.stiff(id)
	op, err := r.e.ReloadAll("admin")
	if err != nil {
		t.Fatal(err)
	}
	repair := <-full
	eventually(t, "closed", func() bool { return !r.openNet(id) })
	time.Sleep(50 * time.Millisecond)
	repair()
	r.want(op, store.Failed)
	eventually(t, "a fault", func() bool { return r.st.Get().Engineers[id].Fault != "" })
}

// New company rules could not be recorded for anyone, so nobody has them. Taking them back
// must not touch, and on a failure block, those who never got them.
func TestCompanyRollbackLeavesTheUntouchedAlone(t *testing.T) {
	dir := t.TempDir()
	r := open(t, dir, true)
	r.e.RetryEvery = 20 * time.Millisecond
	ids := []string{r.create("Alex", false), r.create("Blake", false), r.create("Casey", false)}
	full := make(chan func(), 1)
	var mu sync.Mutex
	got := map[int]bool{} // who was touched
	r.router.Before = func(_ context.Context, call string, i int) error {
		if call != "Rules.Apply" {
			return nil
		}
		mu.Lock()
		defer mu.Unlock()
		if len(got) == 0 {
			full <- breakDisk(t, dir)
		}
		got[i] = true
		if len(got) == 3 {
			return errors.New("no")
		}
		return nil
	}
	op, err := r.e.SetCompanyRules("admin", 0, rule("one.example.com"))
	if err != nil {
		t.Fatal(err)
	}
	repair := <-full
	time.Sleep(60 * time.Millisecond)
	repair()
	r.want(op, store.Failed)
	mu.Lock()
	defer mu.Unlock()
	if len(got) > 2 {
		t.Errorf("someone who never got the new rules was touched: %v", got)
	}
	for _, id := range ids {
		if !r.openNet(id) {
			t.Error("someone was blocked")
		}
	}
}

// The call that closes for a stop hangs and ignores its limit, before or after it has taken effect.
// It leaves the portal, so a suspend or delete must not wait for it. What comes late changes nothing,
// neither then nor after a resume.
func TestHungStopDoesNotHoldASuspend(t *testing.T) {
	for _, kind := range []string{"suspend", "delete"} {
		for _, landed := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, landed %v", kind, landed), func(t *testing.T) {
				r := open(t, t.TempDir(), false)
				var armed atomic.Bool
				var left, blocks atomic.Int32
				late, back := make(chan struct{}), make(chan struct{})
				r.router.Around = func(ctx context.Context, call string, _ int, land func(context.Context) error) error {
					if call != "Gate.Close" || !armed.Load() {
						return land(ctx)
					}
					if fake.AccessOf(ctx) == backend.Blocked {
						if blocks.Add(1) > 1 {
							t.Error("two calls that block at the same time")
						}
						defer blocks.Add(-1)
						return land(ctx)
					}
					if left.Add(1) > 1 {
						return land(ctx)
					}
					defer close(back)
					var err error
					if landed {
						err = land(ctx)
					}
					<-late
					if !landed {
						err = land(context.Background())
					}
					return err
				}
				if err := r.e.Start(); err != nil {
					t.Fatal(err)
				}
				id := r.create("Alex", false)
				armed.Store(true)
				r.do(id, "stop")
				eventually(t, "the stop closes", func() bool { return left.Load() == 1 })
				op := r.do(id, kind)
				eventually(t, "blocked, while the call of the stop still hangs", func() bool {
					blocked := true
					r.router.Edit(func(w *fake.World) {
						for _, n := range w.Nets {
							blocked = blocked && !n.Open && !n.Portal
						}
					})
					return blocked
				})
				r.want(op, store.Done)
				if kind == "delete" {
					// the slot is free, and the late call must not touch whoever has it next
					id = r.create("Blake", false)
				} else {
					r.want(r.do(id, "resume"), store.Done)
				}
				close(late)
				<-back
				r.idle()
				if !r.openNet(id) {
					t.Error("the old stop closed a newer network")
				}
				r.consistent()
			})
		}
	}
}

// A reload that was cut off is continued, and opening the network fails once.
func TestContinuedReloadThatCannotOpenIsReconciled(t *testing.T) {
	dir := t.TempDir()
	r := open(t, dir, true)
	id := r.create("Alex", false)
	r.close()
	r = open(t, dir, false)
	r.e.RetryEvery = 20 * time.Millisecond
	err := r.st.Update(func(s *store.State) error {
		op := &store.Op{ID: "op_x", Kind: "reload", Engineer: id, State: store.Running, Attempt: 1, Created: time.Now()}
		for _, n := range []string{"prepare_profile", "load_profile", "follow", "check_profile", "keep_profile", "open_network"} {
			op.Steps = append(op.Steps, store.Step{Name: n, State: store.Pending})
		}
		s.Ops["op_x"], s.Engineers[id].LastOp = op, "op_x"
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	r.stiff(id)
	var failed atomic.Bool
	r.router.Before = func(_ context.Context, call string, _ int) error {
		if call == "Gate.Open" && !failed.Swap(true) {
			return errors.New("nft does not answer")
		}
		return nil
	}
	if err := r.e.Start(); err != nil {
		t.Fatal(err)
	}
	r.want("op_x", store.Failed)
	eventually(t, "open again", func() bool { return r.openNet(id) && r.st.Get().Engineers[id].Fault == "" })
}

// A core that dies or is replaced by itself after everything was in order: nobody asked for
// anything, and still the network closes, the page says so, and the worker brings it back.
func TestBrokenCoreIsNoticed(t *testing.T) {
	for what, harm := range map[string]func(*fake.Instance){
		"died":      func(i *fake.Instance) { i.Running = false },
		"restarted": func(i *fake.Instance) { i.Starts++ },
	} {
		t.Run(what, func(t *testing.T) {
			r := open(t, t.TempDir(), false)
			r.e.CheckEvery = 20 * time.Millisecond
			if err := r.e.Start(); err != nil {
				t.Fatal(err)
			}
			id := r.create("Alex", false)
			n := r.st.Get().Engineers[id].Alloc.Instance
			r.router.Edit(func(w *fake.World) { w.Calls = nil; harm(w.Instances[n]) })
			eventually(t, "closed and opened again", func() bool {
				ok := false
				r.router.Edit(func(w *fake.World) {
					i := w.Instances[n]
					ok = slices.Contains(w.Calls, fmt.Sprintf("Gate.Close %d", n)) && i.Running && i.Checked == i.Starts
				})
				return ok && r.openNet(id)
			})
			eventually(t, "no fault", func() bool { return r.st.Get().Engineers[id].Fault == "" })
		})
	}
}

// The core is replaced between the check of the exit and the opening: what was checked is not
// what would be opened.
func TestOpensOnlyTheCheckedCore(t *testing.T) {
	dir := t.TempDir()
	r := open(t, dir, true)
	id := r.create("Alex", false)
	r.want(r.do(id, "stop"), store.Done)
	r.close()
	r = open(t, dir, false)
	var once sync.Once
	var bad atomic.Bool
	r.router.Around = func(ctx context.Context, call string, n int, land func(context.Context) error) error {
		if call == "Gate.Open" {
			r.router.Edit(func(w *fake.World) { i := w.Instances[n]; bad.Store(bad.Load() || i.Checked != i.Starts) })
		}
		err := land(ctx)
		if call == "Profiles.ExitIP" {
			once.Do(func() { r.router.Edit(func(w *fake.World) { w.Instances[n].Starts++ }) })
		}
		return err
	}
	if err := r.e.Start(); err != nil {
		t.Fatal(err)
	}
	op := r.do(id, "start")
	eventually(t, "the end of the start", func() bool { return r.st.Get().Ops[op].State != store.Running })
	if bad.Load() {
		t.Error("the network was opened on a core that nobody has checked")
	}
}

// An opening is on its way when the allow-list in force becomes unknown. It must not take effect
// before the stored list is back.
func TestUnknownAllowListHoldsAnOpening(t *testing.T) {
	r := open(t, t.TempDir(), false)
	var armed atomic.Bool
	arrived, land1, hang := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var sets, opens atomic.Int32
	r.router.Around = func(ctx context.Context, call string, _ int, land func(context.Context) error) error {
		if !armed.Load() {
			return land(ctx)
		}
		switch call {
		case "Gate.Open":
			if opens.Add(1) == 1 {
				close(arrived)
				<-land1
			}
		case "Network.SetOfficeAccess":
			if sets.Add(1) == 1 {
				_ = land(ctx)
				return errors.New("no")
			}
			<-hang
		}
		return land(ctx)
	}
	if err := r.e.Start(); err != nil {
		t.Fatal(err)
	}
	id := r.create("Alex", false)
	r.want(r.do(id, "stop"), store.Done)
	armed.Store(true)
	start := r.do(id, "start")
	<-arrived
	_, err := r.e.SetOfficeAccess("admin", store.OfficeAccess{Rev: r.st.Get().Access.Rev,
		Rules: []backend.AccessRule{{Address: "192.0.2.9", Protocol: "tcp", Port: 443}}})
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "the restoration hangs", func() bool { return sets.Load() == 2 })
	close(land1)
	time.Sleep(50 * time.Millisecond)
	if r.openNet(id) {
		t.Error("open while nobody knows which allow-list is in force")
	}
	close(hang)
	r.want(start, store.Done)
	if !r.openNet(id) {
		t.Error("not open although the stored list is back")
	}
}

// Many jobs, one after the other, must not keep the worker from looking at a broken core.
func TestJobsDoNotHideABrokenCore(t *testing.T) {
	r := open(t, t.TempDir(), false)
	r.e.CheckEvery = 100 * time.Millisecond
	if err := r.e.Start(); err != nil {
		t.Fatal(err)
	}
	id := r.create("Alex", false)
	n := r.st.Get().Engineers[id].Alloc.Instance
	r.router.Before = nil
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
					_, _ = r.e.SetPersonal(id, -1, rule("a.example.com"), false)
				}
			}
		})
	}
	r.router.Edit(func(w *fake.World) { w.Calls = nil; w.Instances[n].Starts++ })
	eventually(t, "closed", func() bool { return slices.Contains(r.calls(), fmt.Sprintf("Gate.Close %d", n)) })
	close(stop)
	wg.Wait()
}

// A call hangs for a long time and ignores its limit. No second one is made, the engineer is cut
// off with a reason, and all is well by itself soon after it returns.
func TestHungCallIsMadeOnce(t *testing.T) {
	for _, hung := range []string{"Instances.Inspect", "Instances.Healthy"} {
		t.Run(hung, func(t *testing.T) {
			dir := t.TempDir()
			synctest.Test(t, func(t *testing.T) {
				r := open(t, dir, false)
				var armed atomic.Bool
				var mu sync.Mutex
				out, most, back := 0, 0, make(chan struct{})
				r.router.Around = func(ctx context.Context, call string, _ int, land func(context.Context) error) error {
					if call == hung && armed.Load() {
						mu.Lock()
						out++
						most = max(most, out)
						mu.Unlock()
						defer func() { mu.Lock(); out--; mu.Unlock() }()
						<-back
					}
					return land(ctx)
				}
				if err := r.e.Start(); err != nil {
					t.Fatal(err)
				}
				id := r.create("Alex", false)
				armed.Store(true)
				for minute := range 30 {
					time.Sleep(time.Minute)
					p := r.st.Get().Engineers[id]
					r.e.Health(context.Background(), p)
					if minute > 2 && (r.openNet(id) || p.Fault == "") {
						t.Fatalf("after %d minutes: open=%v, fault %q", minute, r.openNet(id), p.Fault)
					}
				}
				mu.Lock()
				if most != 1 {
					t.Errorf("%d calls at the same time, want 1", most)
				}
				mu.Unlock()
				close(back)
				time.Sleep(3 * time.Minute)
				if !r.openNet(id) || r.st.Get().Engineers[id].Fault != "" {
					t.Error("not back although the call has returned")
				}
			})
		})
	}
}
