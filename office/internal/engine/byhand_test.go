package engine_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/txehq/OpenClash/office/internal/backend/fake"
	"github.com/txehq/OpenClash/office/internal/config"
	"github.com/txehq/OpenClash/office/internal/engine"
	"github.com/txehq/OpenClash/office/internal/store"
)

func manual() config.Config {
	c := automatic()
	c.WiFiByHand = true
	return c
}

func scenarioConfig(name string) config.Config {
	if strings.HasPrefix(name, "by_hand") {
		return manual()
	}
	return automatic()
}

func openByHand(t testing.TB) *rig { return openWith(t, t.TempDir(), true, "boot-1", manual()) }

// workInOmada is a person who does what the step says, but for confirming it. It returns the step, or
// "" when there is none any more.
func workInOmada(e *engine.Engine, router *fake.Router, id string, enter bool) string {
	p := e.Store.Get().Engineers[id]
	if p == nil {
		return ""
	}
	step := e.ByHand(p)
	if step == nil {
		return ""
	}
	if step.Do == "remove" {
		if enter {
			router.Edit(func(w *fake.World) { delete(w.WiFi, id) })
		}
		return step.ID
	}
	password, seen, err := e.ShowWiFiPassword(id, "admin")
	if err != nil || seen == "" {
		return ""
	}
	if enter {
		router.Edit(func(w *fake.World) {
			w.WiFi[id] = &fake.WiFiUser{VLAN: step.VLAN, Enabled: true, Password: password.Reveal()}
		})
	}
	return seen
}

// person does and confirms everything there is to do.
func (r *rig) person() {
	r.t.Helper()
	for id := range r.st.Get().Engineers {
		if step := workInOmada(r.e, r.router, id, true); step != "" {
			if _, err := r.e.ConfirmWiFi(id, "admin", step); err != nil {
				r.t.Fatalf("%s: %v", step, err)
			}
		}
	}
}

func (r *rig) todo(id string) *engine.WiFiStep { return r.e.ByHand(r.st.Get().Engineers[id]) }

// wifiWrong compares what the daemon says of an engineer's Wi-Fi password with what the controller has.
func wifiWrong(w *fake.World, p *store.Engineer) string {
	u := w.WiFi[p.ID]
	on := u != nil && u.Enabled
	same := on && u.Password == p.WiFiPassword.Reveal()
	switch {
	case p.NoWiFi:
		if u != nil {
			return "they have no Wi-Fi password, and there is one"
		}
	case p.WiFiByHand && p.WiFiEntry == store.EntryGood:
		if !same || p.WiFiPending {
			return fmt.Sprintf("the password counts as confirmed: on=%v same=%v pending=%v", on, same, p.WiFiPending)
		}
	case p.WiFiByHand:
		if p.WiFiEntry == store.EntryNone && u != nil {
			return "the password counts as not there, and it is"
		}
	case p.State == store.Suspended:
		if on {
			return "suspended, and the password works"
		}
	case p.State == store.Online || p.State == store.Stopped:
		if !same || p.WiFiPending {
			return fmt.Sprintf("on=%v same=%v pending=%v", on, same, p.WiFiPending)
		}
	}
	return ""
}

func (r *rig) opState(op string) string {
	if o := r.st.Get().Ops[op]; o != nil {
		return o.State
	}
	return ""
}

func (r *rig) noWiFiCalls() {
	r.t.Helper()
	for _, c := range r.calls() {
		if strings.HasPrefix(c, "WiFi.") {
			r.t.Errorf("the router called the controller: %s", c)
		}
	}
}

// Setup goes on without the confirmation, and says what to do.
func TestByHandSetup(t *testing.T) {
	r := openByHand(t)
	id, op, err := r.e.Create(context.Background(), "admin", engine.NewEngineer{Name: "Alex", Email: "alex@example.com", Link: link})
	if err != nil {
		t.Fatal(err)
	}
	o := r.want(op, store.Waiting)
	p := r.st.Get().Engineers[id]
	if p.State != store.Online || !r.openNet(id) {
		t.Errorf("the network waits for the password: %s, open %v", p.State, r.openNet(id))
	}
	for _, st := range o.Steps {
		if want := map[bool]string{true: store.Waiting, false: store.Done}[st.Name == "create_wifi"]; st.State != want {
			t.Errorf("%s is %s", st.Name, st.State)
		}
	}
	step := r.todo(id)
	if step == nil || step.Do != "add" || step.VLAN != 401 || step.WiFiName != "Office-Eng" || !strings.HasPrefix(step.Entry, "oc-401-") {
		t.Fatalf("the step: %+v", step)
	}
	text := strings.Join(step.Todo, "\n")
	for _, want := range []string{"Network Config > Profile > PPSK", "Office-Eng", step.Entry, "VLAN Assignment: 401"} {
		if !strings.Contains(text, want) {
			t.Errorf("the step does not name %q:\n%s", want, text)
		}
	}
	if b, _ := json.Marshal(step); strings.Contains(string(b), p.WiFiPassword.Reveal()) {
		t.Error("the password is in the step")
	}
	_, err = r.e.ConfirmWiFi(id, "admin", step.ID)
	wantCode(t, err, "not_shown")
	for range 2 { // as often as it is needed
		if pw, seen, err := r.e.ShowWiFiPassword(id, "admin"); err != nil || pw != p.WiFiPassword || seen != step.ID {
			t.Fatalf("%v %q", err, seen)
		}
	}
	r.person()
	r.want(op, store.Done)
	if r.todo(id) != nil {
		t.Error("the step is still there")
	}
	_, _, err = r.e.ShowWiFiPassword(id, "admin")
	wantCode(t, err, "already_shown")
	_, err = r.e.ConfirmWiFi(id, "admin", step.ID)
	wantCode(t, err, "step_changed")
	r.noWiFiCalls()
	r.consistent()
	if strings.Contains(r.log.String(), p.WiFiPassword.Reveal()) {
		t.Error("the password is in the system log")
	}
	var actions []string
	for _, l := range entries(t, r) {
		actions = append(actions, l.Action+" "+l.Result)
	}
	if got := strings.Join(actions, ", "); got != "confirm_wifi_added done, show_wifi_password done, show_wifi_password done, show_wifi_password done, create waiting" {
		t.Errorf("the 90-day log: %s", got)
	}
}

// Suspend blocks at once, and says that the password still works. So does the page after a restart.
func TestByHandSuspend(t *testing.T) {
	dir := t.TempDir()
	r := openWith(t, dir, true, "boot-1", manual())
	id, other := r.create("Alex", false), r.create("Blake", false)
	r.person()
	op := r.do(id, "suspend")
	o := r.want(op, store.Waiting)
	if r.openNet(id) || r.st.Get().Engineers[id].State != store.Suspended {
		t.Error("not blocked")
	}
	said := false
	for _, st := range o.Steps {
		if st.Name == "disable_wifi" {
			said = st.State == store.Waiting && strings.Contains(st.Message, "the password still works on the Wi-Fi until its entry is removed")
		} else if st.State != store.Done {
			t.Errorf("%s is %s", st.Name, st.State)
		}
	}
	if !said {
		t.Errorf("it does not say that the password still works: %+v", o.Steps)
	}
	// nobody else waits for it
	r.want(r.do(other, "reload"), store.Done)
	shared, err := r.e.SetCompanyRules("admin", 0, rule("c.example.com"))
	if err != nil {
		t.Fatal(err)
	}
	r.want(shared, store.Done)
	r.close()

	r = openWith(t, dir, true, "boot-2", manual())
	r.idle()
	if step := r.todo(id); step == nil || step.Do != "remove" || r.opState(op) != store.Waiting {
		t.Fatalf("after a restart: %+v, %s", step, r.opState(op))
	}
	_, err = r.e.Retry(id, "admin")
	wantCode(t, err, "nothing_to_retry")
	r.person()
	r.want(op, store.Done)
	// the password goes in again with the resume, and the network does not wait for it
	back := r.do(id, "resume")
	r.want(back, store.Waiting)
	if step := r.todo(id); step == nil || step.Do != "add" || !r.openNet(id) {
		t.Errorf("after the resume: %+v", step)
	}
	_, err = r.e.ConfirmWiFi(id, "admin", r.todo(id).ID)
	wantCode(t, err, "not_shown")
	r.person()
	r.want(back, store.Done)
	r.noWiFiCalls()
	r.consistent()
}

// A confirmation is for what was on the page, not for what has come since.
func TestByHandConfirmsOnlyWhatWasSeen(t *testing.T) {
	r := openByHand(t)
	id := r.create("Alex", false)
	first := workInOmada(r.e, r.router, id, true)
	op, err := r.e.ReplaceWiFiPassword(id, "admin")
	if err != nil {
		t.Fatal(err)
	}
	r.want(op, store.Waiting)
	_, err = r.e.ConfirmWiFi(id, "admin", first)
	wantCode(t, err, "step_changed")
	step := r.todo(id)
	if step.Do != "replace" || !strings.Contains(step.Until, "the old Wi-Fi password still works") {
		t.Errorf("the old password counts as gone: %+v", step)
	}
	// removed by someone while it is resumed: the password is still to be added
	r.person()
	r.want(r.do(id, "suspend"), store.Waiting)
	gone := workInOmada(r.e, r.router, id, true)
	r.router.Before = func(_ context.Context, call string, _ int) error {
		if call == "Network.Ensure" {
			if _, err := r.e.ConfirmWiFi(id, "admin", gone); err != nil {
				t.Errorf("during the resume: %v", err)
			}
			gone = "done"
		}
		return nil
	}
	back := r.do(id, "resume")
	r.want(back, store.Waiting)
	r.router.Before = nil
	if step := r.todo(id); gone != "done" || step == nil || step.Do != "add" {
		t.Errorf("after the resume: %+v", step)
	}
	r.person()
	r.want(back, store.Done)
	r.consistent()
}

// The slot of someone deleted is not given out while their password may lead there.
func TestByHandDeleteKeepsTheSlot(t *testing.T) {
	dir := t.TempDir()
	r := openWith(t, dir, true, "boot-1", manual())
	id := r.create("Alex", false)
	r.person()
	op := r.do(id, "delete")
	o := r.want(op, store.Waiting)
	if last := o.Steps[len(o.Steps)-1]; last.Name != "release_slot" || last.State != store.Pending {
		t.Errorf("the last step is %+v", last)
	}
	p := r.st.Get().Engineers[id]
	if p == nil || p.State != store.Deleting || p.Email != "" || p.Subscription != "" || p.WiFiPassword != "" {
		t.Fatalf("what is left: %+v", p)
	}
	if step := r.todo(id); step == nil || step.Do != "remove" || !strings.Contains(step.Until, "slot 1 and VLAN 401 stay taken") {
		t.Errorf("the step: %+v", step)
	}
	// the same person may come back at once, and gets another slot
	again := r.create("Alex", false)
	if got := r.st.Get().Engineers[again].Alloc.Slot; got != 2 {
		t.Errorf("slot %d was given out", got)
	}
	// something else takes the instance's number meanwhile: it is not ours any more
	r.router.Edit(func(w *fake.World) { w.Instances[p.Alloc.Instance] = &fake.Instance{Running: true} })
	r.close()
	r = openWith(t, dir, true, "boot-1", manual())
	r.idle()
	r.person()
	eventually(t, "the slot is free", func() bool { return r.st.Get().Engineers[id] == nil })
	r.router.Edit(func(w *fake.World) {
		if i := w.Instances[p.Alloc.Instance]; i == nil || !i.Running {
			t.Error("another's instance was touched")
		}
		delete(w.Instances, p.Alloc.Instance)
	})
	next := r.create("Casey", false)
	if got := r.st.Get().Engineers[next].Alloc.Slot; got != 1 {
		t.Errorf("slot %d, not the free one", got)
	}
}

// A password nobody was shown cannot be in the controller, so nobody has to remove it.
func TestByHandNothingToRemove(t *testing.T) {
	r := openByHand(t)
	id := r.create("Alex", false)
	r.want(r.do(id, "suspend"), store.Done)
	if r.todo(id) != nil {
		t.Errorf("a step for nothing: %+v", r.todo(id))
	}
	op := r.do(id, "delete")
	if r.wait(op); r.st.Get().Engineers[id] != nil {
		t.Error("the deletion waits for nothing")
	}
	// seen and not confirmed: it may be there
	id = r.create("Blake", false)
	workInOmada(r.e, r.router, id, false)
	r.want(r.do(id, "delete"), store.Waiting)
}

// Wired and tagged devices need no step at all, and a password can be added later.
func TestWithoutWiFi(t *testing.T) {
	for name, cfg := range map[string]config.Config{"by hand": manual(), "automatic": automatic()} {
		t.Run(name, func(t *testing.T) {
			r := openWith(t, t.TempDir(), true, "boot-1", cfg)
			id, op, err := r.e.Create(context.Background(), "admin", engine.NewEngineer{Name: "Alex", Email: "alex@example.com", Link: link, NoWiFi: true})
			if err != nil {
				t.Fatal(err)
			}
			r.want(op, store.Done)
			for _, kind := range []string{"suspend", "resume", "stop", "start"} {
				r.want(r.do(id, kind), store.Done)
			}
			_, _, err = r.e.ShowWiFiPassword(id, "admin")
			wantCode(t, err, "no_wifi")
			r.noWiFiCalls()
			r.consistent()
			if op, err = r.e.ReplaceWiFiPassword(id, "admin"); err != nil {
				t.Fatal(err)
			}
			if cfg.WiFiByHand {
				r.want(op, store.Waiting)
				if step := r.todo(id); step == nil || step.Do != "add" {
					t.Errorf("the step: %+v", step)
				}
				r.person()
			}
			r.want(op, store.Done)
			r.consistent()
			r.want(r.do(id, "stop"), store.Done)
		})
	}
	// without the name of the Wi-Fi only they can be added
	cfg := manual()
	cfg.WiFiName = ""
	r := openWith(t, t.TempDir(), true, "boot-1", cfg)
	_, _, err := r.e.Create(context.Background(), "admin", engine.NewEngineer{Name: "Alex", Email: "alex@example.com", Link: link})
	wantCode(t, err, "config")
	id, op, err := r.e.Create(context.Background(), "admin", engine.NewEngineer{Name: "Alex", Email: "alex@example.com", Link: link, NoWiFi: true})
	if err != nil {
		t.Fatal(err)
	}
	r.want(op, store.Done)
	_, err = r.e.ReplaceWiFiPassword(id, "admin")
	wantCode(t, err, "config")
}

// From automatic to by hand nothing is lost, even when the controller did not answer.
func TestFromAutomaticToByHand(t *testing.T) {
	dir := t.TempDir()
	r := open(t, dir, true)
	good, suspended, replaced := r.create("Alex", false), r.create("Blake", false), r.create("Casey", false)
	r.want(r.do(suspended, "suspend"), store.Done)
	r.fail("WiFi.Ensure", "the controller does not answer")
	r.fail("WiFi.Disable", "the controller does not answer")
	op, err := r.e.ReplaceWiFiPassword(replaced, "admin")
	if err != nil {
		t.Fatal(err)
	}
	r.want(op, store.Failed)
	stuck := r.createFails("Dana")
	r.close()

	r = openWith(t, dir, true, "boot-1", manual())
	r.idle()
	for id, want := range map[string]string{good: "", suspended: "remove", replaced: "replace", stuck: "add"} {
		got := ""
		if step := r.todo(id); step != nil {
			got = step.Do
		}
		if p := r.st.Get().Engineers[id]; got != want || !p.WiFiByHand {
			t.Errorf("%s: %q, want %q", p.Name, got, want)
		}
	}
	if !r.openNet(good) {
		t.Error("somebody was interrupted")
	}
	if _, err := r.e.Retry(stuck, "admin"); err != nil {
		t.Fatal(err)
	}
	r.idle()
	r.person()
	r.want(r.do(good, "suspend"), store.Waiting)
	r.noWiFiCalls()
	r.person()
	r.consistent()
}

// createFails is somebody whose setup fails at the Wi-Fi password.
func (r *rig) createFails(name string) string {
	r.t.Helper()
	id, op, err := r.e.Create(context.Background(), "admin", engine.NewEngineer{Name: name, Email: strings.ToLower(name) + "@example.com", Link: link})
	if err != nil {
		r.t.Fatal(err)
	}
	r.want(op, store.Failed)
	return id
}

// From by hand to automatic only those change of whom the controller surely has nothing: an entry that
// a person made could be called anything.
func TestFromByHandToAutomatic(t *testing.T) {
	dir := t.TempDir()
	r := openWith(t, dir, true, "boot-1", manual())
	good, unseen := r.create("Alex", false), r.create("Blake", false)
	step := workInOmada(r.e, r.router, good, true)
	if _, err := r.e.ConfirmWiFi(good, "admin", step); err != nil {
		t.Fatal(err)
	}
	r.close()

	r = open(t, dir, true)
	eventually(t, "the unseen password is in the controller", func() bool { p := r.st.Get().Engineers[unseen]; return !p.WiFiByHand && !p.WiFiPending })
	for _, o := range r.st.Get().Ops {
		if o.State != store.Done {
			t.Errorf("%s still waits: %+v", o.Kind, o.Steps)
		}
	}
	if !r.st.Get().Engineers[good].WiFiByHand {
		t.Error("an entry that a person made was taken over")
	}
	r.want(r.do(good, "suspend"), store.Waiting)
	r.person()
	r.want(r.do(good, "resume"), store.Done)
	if p := r.st.Get().Engineers[good]; p.WiFiByHand || p.WiFiPending {
		t.Errorf("after a suspend and a resume: %+v", p.WiFiByHand)
	}
	r.consistent()
}

// A version without a part for the controller works by hand whatever is set, says so, and adds nobody.
func TestAutomaticIsRefusedWithoutThePart(t *testing.T) {
	dir := t.TempDir()
	r := open(t, dir, true)
	id := r.create("Alex", false)
	r.e.Close()
	parts := r.router.Backends()
	parts.WiFi = nil
	r.e = engine.New(engine.Options{BootID: "boot-1", Store: r.st, Log: r.e.Log, Config: automatic(), Backends: parts, Live: r.live, Now: time.Now, Logger: r.e.Logger})
	if err := r.e.Start(); err != nil {
		t.Fatal(err)
	}
	defer r.e.Close()
	said := false
	for _, p := range r.e.Preflight(context.Background()) {
		said = said || p.Field == "wifi_passwords"
	}
	if !said {
		t.Error("the check does not say it")
	}
	_, _, err := r.e.Create(context.Background(), "admin", engine.NewEngineer{Name: "Blake", Email: "blake@example.com", Link: link})
	wantCode(t, err, "config")
	r.want(r.do(id, "suspend"), store.Waiting)
	r.person()
}

// The disk is full when the way changes: the blocking does not wait for it, and nothing is claimed.
func TestHandOverWithABrokenDisk(t *testing.T) {
	dir := t.TempDir()
	r := open(t, dir, true)
	id := r.create("Alex", false)
	r.close()
	r = openWith(t, dir, false, "boot-1", manual())
	repair := breakDisk(t, dir)
	r.e.RetryEvery = 20 * time.Millisecond
	if err := r.e.Start(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if !r.openNet(id) {
		t.Error("a full disk cut somebody off")
	}
	repair()
	r.want(r.do(id, "suspend"), store.Waiting)
	r.person()
	r.noWiFiCalls()
	r.consistent()
}

// The state file of the version before has none of the new fields.
func TestStateFromBefore(t *testing.T) {
	dir := t.TempDir()
	r := open(t, dir, true)
	id := r.create("Alex", false)
	r.close()
	b, err := os.ReadFile(filepath.Join(dir, "state", "state.json"))
	if err != nil || strings.Contains(string(b), "wifi_by_hand") || strings.Contains(string(b), "wifi_entry") {
		t.Fatalf("%v: the automatic way writes the new fields", err)
	}
	r = openWith(t, dir, true, "boot-1", manual())
	eventually(t, "taken over", func() bool { p := r.st.Get().Engineers[id]; return p.WiFiByHand && p.WiFiEntry == store.EntryGood })
}
