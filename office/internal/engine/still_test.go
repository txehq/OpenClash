package engine_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/txehq/OpenClash/office/internal/backend/fake"
	"github.com/txehq/OpenClash/office/internal/engine"
	"github.com/txehq/OpenClash/office/internal/store"
)

// still is what may still work, or "unknown".
func (r *rig) still(id string) string {
	list, known := r.e.MayStillWork(r.st.Get().Engineers[id])
	if !known {
		return "unknown"
	}
	return strings.Join(list, " ")
}

// After a suspend that failed it changes when a later try works, which the operation never says.
func TestMayStillWork(t *testing.T) {
	dir := t.TempDir()
	r := open(t, dir, true)
	r.e.RetryEvery = 20 * time.Millisecond
	id := r.create("Alex", false)
	if got := r.still(id); got != "unknown" {
		t.Errorf("online: %q", got)
	}
	r.want(r.do(id, "stop"), store.Done)
	if got := r.still(id); got != "" {
		t.Errorf("stopped: %q", got)
	}
	r.want(r.do(id, "start"), store.Done)
	r.fail("Gate.Close", "nft does not answer")
	r.fail("WiFi.Disable", "the controller does not answer")
	op := r.do(id, "suspend")
	r.want(op, store.Blocked)
	if got := r.still(id); got != "network wifi_password" {
		t.Errorf("nothing worked: %q", got)
	}
	r.fail("Gate.Close", "")
	eventually(t, "the network is closed", func() bool { return r.still(id) == "wifi_password" })
	r.fail("WiFi.Disable", "")
	eventually(t, "nothing works", func() bool { return r.still(id) == "" })
	if r.opState(op) != store.Blocked {
		t.Error("the operation changed by itself")
	}
	r.close()

	// after a start it is not known before the first try
	hold := make(chan struct{})
	r = open(t, dir, false)
	r.router.Before = func(_ context.Context, call string, _ int) error {
		if call == "WiFi.Disable" {
			<-hold
		}
		return nil
	}
	if err := r.e.Start(); err != nil {
		t.Fatal(err)
	}
	if got := r.still(id); got != "unknown" {
		t.Errorf("before the first try: %q", got)
	}
	close(hold)
	eventually(t, "it is known", func() bool { return r.still(id) == "" })
}

// An online engineer with a fault whose network cannot be closed.
func TestMayStillWorkWithAFault(t *testing.T) {
	r := open(t, t.TempDir(), true)
	r.e.CheckEvery = 20 * time.Millisecond
	id := r.create("Alex", false)
	r.fail("Gate.Close", "nft does not answer")
	r.fail("Instances.Start", "no")
	eventually(t, "noticed", func() bool {
		r.instance(id, func(i *fake.Instance) { i.Running = false })
		return r.st.Get().Engineers[id].Fault != ""
	})
	if got := r.still(id); got != "network" {
		t.Errorf("open with a fault: %q", got)
	}
	r.fail("Gate.Close", "")
	eventually(t, "closed", func() bool { return r.still(id) == "" })
}

func TestMayStillWorkByHand(t *testing.T) {
	r := openByHand(t)
	id := r.create("Alex", false)
	r.person()
	r.want(r.do(id, "suspend"), store.Waiting)
	if got := r.still(id); got != "wifi_password" {
		t.Errorf("nobody has removed it: %q", got)
	}
	r.person()
	if got := r.still(id); got != "" {
		t.Errorf("removed: %q", got)
	}
	// without a password there is none to remove
	other, op, err := r.e.Create(context.Background(), "admin", engine.NewEngineer{Name: "Blake", Email: "blake@example.com", Link: link, NoWiFi: true})
	if err != nil {
		t.Fatal(err)
	}
	r.want(op, store.Done)
	r.want(r.do(other, "suspend"), store.Done)
	if got := r.still(other); got != "" {
		t.Errorf("without Wi-Fi: %q", got)
	}
}
