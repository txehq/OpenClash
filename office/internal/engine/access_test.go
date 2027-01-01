package engine_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/txehq/OpenClash/office/internal/backend"
	"github.com/txehq/OpenClash/office/internal/backend/fake"
	"github.com/txehq/OpenClash/office/internal/engine"
	"github.com/txehq/OpenClash/office/internal/store"
)

func (r *rig) access(id string) backend.Access {
	a, err := r.router.Backends().Gate.State(context.Background(), r.st.Get().Engineers[id].Alloc)
	if err != nil {
		r.t.Error(err)
	}
	return a
}

// Who has no internet can still open the portal and see why, but not who was suspended, is being
// deleted or was never set up.
func TestWhoReachesThePortal(t *testing.T) {
	r := open(t, t.TempDir(), true)
	r.e.RetryEvery = time.Hour
	id := r.create("Alex", false)
	is := func(when string, want backend.Access) {
		t.Helper()
		if got := r.access(id); got != want {
			t.Errorf("%s: %s, want %s", when, got, want)
		}
	}
	is("online", backend.Open)
	r.want(r.do(id, "stop"), store.Done)
	is("stopped", backend.PortalOnly)
	r.fail("Instances.Start", "the core does not start")
	r.want(r.do(id, "start"), store.Failed)
	is("a start that failed", backend.PortalOnly)
	r.want(r.do(id, "suspend"), store.Done)
	is("suspended from stopped", backend.Blocked)
	r.want(r.do(id, "resume"), store.Failed)
	is("a resume that failed", backend.Blocked)
	r.fail("Instances.Start", "")
	r.want(r.do(id, "resume"), store.Done)
	is("resumed", backend.Open)

	r.fail("Profiles.ExitIP", "no answer")
	r.want(r.do(id, "reload"), store.Failed)
	is("a fault", backend.PortalOnly)
	r.fail("WiFi.Delete", "the controller does not answer")
	r.want(r.do(id, "delete"), store.Blocked)
	is("a delete during a fault", backend.Blocked)

	blake, op, err := r.e.Create(context.Background(), "admin", engine.NewEngineer{Name: "Blake", Email: "blake@example.com", Link: link})
	if err != nil {
		t.Fatal(err)
	}
	r.want(op, store.Failed)
	id = blake
	is("not set up", backend.Blocked)
}

// A suspend comes while the call of a stop is on its way. That call would leave the portal: it
// must change nothing when it takes effect after the suspend.
func TestSuspendDuringAStopEndsBlocked(t *testing.T) {
	r := open(t, t.TempDir(), false)
	var armed atomic.Bool
	stuck, late := make(chan struct{}), make(chan struct{})
	r.router.Around = func(ctx context.Context, call string, _ int, land func(context.Context) error) error {
		if call == "Gate.Close" && armed.Swap(false) {
			close(stuck)
			<-late
			return land(context.Background())
		}
		return land(ctx)
	}
	if err := r.e.Start(); err != nil {
		t.Fatal(err)
	}
	id := r.create("Alex", false)
	armed.Store(true)
	r.do(id, "stop")
	<-stuck
	op := r.do(id, "suspend")
	close(late)
	r.want(op, store.Done)
	if a := r.access(id); a != backend.Blocked {
		t.Errorf("it ends %s", a)
	}
	r.consistent()
}

// The same after a reboot, when the network was blocked already: the late call must not go up again,
// not even for a moment.
func TestLateCallGivesNobodyThePortal(t *testing.T) {
	dir := t.TempDir()
	r := open(t, dir, true)
	id := r.create("Alex", false)
	r.want(r.do(id, "stop"), store.Done)
	r.close()
	r = openBoot(t, dir, false, "boot-2")
	r.router.Edit(func(w *fake.World) { clear(w.Nets) })
	var ensured atomic.Bool
	stuck, late, after := make(chan struct{}), make(chan struct{}), make(chan backend.Access, 1)
	r.router.Around = func(ctx context.Context, call string, _ int, land func(context.Context) error) error {
		if call == "Gate.Close" && ensured.Swap(false) { // the one that gives the new network its portal
			close(stuck)
			<-late
			err := land(context.Background())
			after <- r.access(id)
			return err
		}
		err := land(ctx)
		if call == "Network.Ensure" {
			ensured.Store(true)
		}
		return err
	}
	if err := r.e.Start(); err != nil {
		t.Fatal(err)
	}
	<-stuck
	op := r.do(id, "suspend")
	close(late)
	if a := <-after; a != backend.Blocked {
		t.Errorf("the late call left it %s", a)
	}
	r.want(op, store.Done)
	r.consistent()
}

// A start creates the network anew and then fails: the person is stopped, with the portal.
func TestFailedStartOnANewNetworkLeavesThePortal(t *testing.T) {
	r := open(t, t.TempDir(), true)
	id := r.create("Alex", false)
	r.want(r.do(id, "stop"), store.Done)
	r.router.Edit(func(w *fake.World) { clear(w.Nets) })
	r.fail("Instances.Healthy", "no answer")
	r.want(r.do(id, "start"), store.Failed)
	if a := r.access(id); a != backend.PortalOnly {
		t.Errorf("it ends %s", a)
	}
}

// A reboot removes the networks, and a new one is blocked. Who is stopped gets the portal back, and
// so does someone who cannot be brought online.
func TestPortalAfterAReboot(t *testing.T) {
	dir := t.TempDir()
	r := open(t, dir, true)
	ids := []string{r.create("Alex", false), r.create("Blake", false), r.create("Casey", false)}
	r.want(r.do(ids[0], "stop"), store.Done)
	r.want(r.do(ids[1], "suspend"), store.Done)
	r.close()
	r = openBoot(t, dir, false, "boot-2")
	r.router.Edit(func(w *fake.World) { clear(w.Nets) })
	r.fail("Instances.Start", "the core does not start")
	if err := r.e.Start(); err != nil {
		t.Fatal(err)
	}
	for i, want := range []backend.Access{backend.PortalOnly, backend.Blocked, backend.PortalOnly} {
		eventually(t, want.String(), func() bool { return r.access(ids[i]) == want })
	}
	r.idle()
	for i, want := range []backend.Access{backend.PortalOnly, backend.Blocked, backend.PortalOnly} {
		if a := r.access(ids[i]); a != want {
			t.Errorf("%d ends %s, want %s", i, a, want)
		}
	}
}
