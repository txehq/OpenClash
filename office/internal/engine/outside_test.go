package engine_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/txehq/OpenClash/office/internal/backend"
	"github.com/txehq/OpenClash/office/internal/backend/fake"
	"github.com/txehq/OpenClash/office/internal/store"
)

func watching(t *testing.T) *rig {
	t.Helper()
	r := open(t, t.TempDir(), false)
	r.e.CheckEvery, r.e.RetryEvery = 20*time.Millisecond, 20*time.Millisecond
	if err := r.e.Start(); err != nil {
		t.Fatal(err)
	}
	return r
}

func (r *rig) net(id string, fn func(w *fake.World, cidr string)) {
	a := r.st.Get().Engineers[id].Alloc
	r.router.Edit(func(w *fake.World) { w.Calls = nil; fn(w, a.CIDR.String()) })
}

func (r *rig) netNow(id string) (out backend.Access, there bool) {
	a := r.st.Get().Engineers[id].Alloc
	r.router.Edit(func(w *fake.World) {
		if n := w.Nets[a.CIDR.String()]; n != nil {
			there = true
			if n.Open {
				out = backend.Open
			} else if n.Portal {
				out = backend.PortalOnly
			}
		}
	})
	return out, there
}

func (r *rig) logged(action, result string) (n int) {
	for _, l := range entries(r.t, r) {
		if l.Action == action && l.Result == result && l.By == "system" && l.Who == "Alex" {
			n++
		}
	}
	return n
}

// Something outside takes the network of someone online away. It comes back, the same core goes on,
// and nobody else notices.
func TestOutsideTakesANetworkAway(t *testing.T) {
	for what, harm := range map[string]func(*fake.World, string){
		"the interface":   func(w *fake.World, c string) { delete(w.Nets, c) },
		"the whole table": func(w *fake.World, c string) { delete(w.Nets, c); w.Access = nil },
		"blocked":         func(w *fake.World, c string) { w.Nets[c].Open, w.Nets[c].Portal = false, false },
		"portal only":     func(w *fake.World, c string) { w.Nets[c].Open = false },
	} {
		t.Run(what, func(t *testing.T) {
			r := watching(t)
			list := []backend.AccessRule{{Address: "192.0.2.9", Protocol: "tcp", Port: 443}}
			op, err := r.e.SetOfficeAccess("admin", store.OfficeAccess{Rules: list})
			if err != nil {
				t.Fatal(err)
			}
			r.want(op, store.Done)
			id, other := r.create("Alex", false), r.create("Blake", false)
			starts := 0
			r.instance(id, func(i *fake.Instance) { starts = i.Starts })
			r.net(id, harm)
			eventually(t, "it is back", func() bool { a, _ := r.netNow(id); return a == backend.Open && r.st.Get().Engineers[id].Fault == "" })
			eventually(t, "it is in the log", func() bool { return r.logged("repaired_after_outside_change", "done") == 1 })
			eventually(t, "the allow-list is back", func() bool {
				same := false
				r.router.Edit(func(w *fake.World) { same = slices.Equal(w.Access, list) })
				return same && r.e.AccessInForce()
			})
			r.instance(id, func(i *fake.Instance) {
				if i.Starts != starts {
					t.Error("the core was started again")
				}
			})
			if slices.Contains(r.calls(), r.call("Gate.Close", other)) {
				t.Error("somebody else was interrupted")
			}
			r.consistent()
		})
	}
}

// Something outside opens the network of someone who is cut off.
func TestOutsideOpensANetwork(t *testing.T) {
	for kind, want := range map[string]backend.Access{"stop": backend.PortalOnly, "suspend": backend.Blocked} {
		t.Run(kind, func(t *testing.T) {
			r := watching(t)
			id := r.create("Alex", false)
			r.want(r.do(id, kind), store.Done)
			r.net(id, func(w *fake.World, c string) { w.Nets[c].Open, w.Nets[c].Portal = true, true })
			eventually(t, "closed again", func() bool { a, _ := r.netNow(id); return a == want })
			eventually(t, "it is in the log", func() bool { return r.logged("closed_after_outside_change", "done") == 1 })

			// it cannot be closed: the page says so as long as it lasts
			r.fail("Gate.Close", "nft does not answer")
			r.net(id, func(w *fake.World, c string) { w.Nets[c].Open, w.Nets[c].Portal = true, true })
			eventually(t, "the page says so", func() bool { return strings.Contains(r.e.Outside(id), "something outside") })
			r.fail("Gate.Close", "")
			eventually(t, "closed, and the page says no more", func() bool {
				a, _ := r.netNow(id)
				return a == want && r.e.Outside(id) == ""
			})

			// taken away: it is there again, with the access they should have
			r.net(id, func(w *fake.World, c string) { delete(w.Nets, c) })
			eventually(t, "it is back", func() bool { a, there := r.netNow(id); return there && a == want })
			r.consistent()
		})
	}
}

// A network that cannot be made again stays closed and is tried after a pause, and the core runs on.
func TestOutsideRepairThatFails(t *testing.T) {
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		r := open(t, dir, true)
		id := r.create("Alex", false)
		starts := 0
		r.instance(id, func(i *fake.Instance) { starts = i.Starts })
		r.fail("Network.Ensure", "no")
		r.net(id, func(w *fake.World, c string) { delete(w.Nets, c) })
		time.Sleep(10*time.Minute + time.Second)
		n := 0
		for _, c := range r.calls() {
			if c == r.call("Network.Ensure", id) {
				n++
			}
		}
		if n < 8 || n > 22 {
			t.Errorf("%d tries in ten minutes", n)
		}
		if f := r.st.Get().Engineers[id].Fault; !strings.Contains(f, "could not be repaired") {
			t.Errorf("the page says %q", f)
		}
		if got := r.logged("repaired_after_outside_change", "failed"); got != 1 {
			t.Errorf("%d entries in the log", got)
		}
		r.fail("Network.Ensure", "")
		time.Sleep(3 * time.Minute)
		if a, _ := r.netNow(id); a != backend.Open || r.st.Get().Engineers[id].Fault != "" {
			t.Errorf("%v, %q", a, r.st.Get().Engineers[id].Fault)
		}
		r.instance(id, func(i *fake.Instance) {
			if i.Starts != starts {
				t.Errorf("the core was started %d times more", i.Starts-starts)
			}
		})
		r.close()
	})
}

// Looks without an answer: two do nothing, the third closes. A read of one engineer that hangs keeps
// nobody else's network from being looked at.
func TestOutsideNoAnswer(t *testing.T) {
	for _, call := range []string{"Gate.State", "Network.Inspect"} {
		t.Run(call, func(t *testing.T) {
			dir := t.TempDir()
			synctest.Test(t, func(t *testing.T) {
				r := open(t, dir, false)
				var left, hung atomic.Int32
				r.router.Before = func(ctx context.Context, c string, n int) error {
					if c != call || n != 11 {
						return nil
					}
					if hung.Load() > 0 {
						<-ctx.Done()
						return ctx.Err()
					}
					if left.Add(-1) >= 0 {
						return errors.New("no answer")
					}
					return nil
				}
				if err := r.e.Start(); err != nil {
					t.Fatal(err)
				}
				id, other := r.create("Alex", false), r.create("Blake", false)
				r.router.Edit(func(w *fake.World) { w.Calls = nil })
				left.Store(2)
				time.Sleep(5 * time.Minute)
				if slices.Contains(r.calls(), r.call("Gate.Close", id)) {
					t.Error("closed because two looks got no answer")
				}
				hung.Store(1)
				time.Sleep(time.Minute)
				r.net(other, func(w *fake.World, c string) { delete(w.Nets, c) })
				time.Sleep(time.Minute + time.Second)
				if a, _ := r.netNow(other); a != backend.Open {
					t.Error("another engineer's network was not looked at")
				}
				time.Sleep(2 * time.Minute)
				if a, _ := r.netNow(id); a == backend.Open || !strings.Contains(r.st.Get().Engineers[id].Fault, "cannot be read") && !strings.Contains(r.st.Get().Engineers[id].Fault, "repaired") {
					t.Errorf("nobody knows, and it is %v: %q", a, r.st.Get().Engineers[id].Fault)
				}
				hung.Store(0)
				time.Sleep(3 * time.Minute)
				if a, _ := r.netNow(id); a != backend.Open || r.st.Get().Engineers[id].Fault != "" {
					t.Errorf("after it answers: %v, %q", a, r.st.Get().Engineers[id].Fault)
				}
				r.close()
			})
		})
	}
}

// After a start of the daemon a healthy engineer stays online while another's network cannot be read.
func TestStartWithASlowNeighbour(t *testing.T) {
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		r := open(t, dir, true)
		id := r.create("Alex", false)
		r.create("Blake", false)
		r.close()
		r = open(t, dir, false)
		r.router.Before = func(ctx context.Context, c string, n int) error {
			if n == 12 && (c == "Gate.State" || c == "Network.Inspect") {
				<-ctx.Done()
				return ctx.Err()
			}
			return nil
		}
		if err := r.e.Start(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(5 * time.Minute)
		if slices.Contains(r.calls(), r.call("Gate.Close", id)) {
			t.Error("closed for a neighbour")
		}
		r.close()
	})
}

// A fault that came and went while the disk was full must not come back with the disk.
func TestAFaultThatIsOverIsNotWrittenLater(t *testing.T) {
	dir := t.TempDir()
	r := open(t, dir, true)
	id := r.create("Alex", false)
	r.idle()
	repair := breakDisk(t, dir)
	later := r.e.SetFaults(id, "reconcile failed at open_network", "")
	repair()
	if err := later(); err != nil {
		t.Fatal(err)
	}
	if f := r.st.Get().Engineers[id].Fault; f != "" {
		t.Errorf("the page still says %q", f)
	}
}

// Something outside opens or removes a network just before the person is started: no core starts
// behind an open gate, and the start works.
func TestOutsideJustBeforeAStart(t *testing.T) {
	for what, harm := range map[string]func(*fake.World, string){
		"opened":  func(w *fake.World, c string) { w.Nets[c].Open, w.Nets[c].Portal = true, true },
		"removed": func(w *fake.World, c string) { delete(w.Nets, c) },
	} {
		for down, up := range map[string]string{"stop": "start", "suspend": "resume"} {
			t.Run(what+" "+up, func(t *testing.T) {
				r := open(t, t.TempDir(), true)
				id := r.create("Alex", false)
				r.want(r.do(id, down), store.Done)
				r.idle()
				r.net(id, harm)
				r.want(r.do(id, up), store.Done)
				r.consistent()
			})
		}
	}
}

// Something outside opens the network of someone who is being suspended while a call of the worker
// hangs. That waits for nothing.
func TestOutsideOpensWhileTheWorkerHangs(t *testing.T) {
	r := open(t, t.TempDir(), false)
	r.e.CheckEvery = 20 * time.Millisecond
	var armed atomic.Bool
	in, hold := make(chan struct{}), make(chan struct{})
	r.router.Around = func(ctx context.Context, call string, _ int, land func(context.Context) error) error {
		if call == "Instances.Stop" && armed.Swap(false) {
			close(in)
			<-hold
		}
		return land(ctx)
	}
	if err := r.e.Start(); err != nil {
		t.Fatal(err)
	}
	id := r.create("Alex", false)
	armed.Store(true)
	op := r.do(id, "suspend")
	<-in
	r.net(id, func(w *fake.World, c string) { w.Nets[c].Open, w.Nets[c].Portal = true, true })
	eventually(t, "closed", func() bool { a, _ := r.netNow(id); return a == backend.Blocked })
	close(hold)
	r.want(op, store.Done)
	r.consistent()
}

// The network is gone and the core has lost its rules: it isn't opened on that core as it is.
func TestOutsideRepairNeedsTheCheckedCore(t *testing.T) {
	r := open(t, t.TempDir(), false)
	r.e.CheckEvery, r.e.RetryEvery = 20*time.Millisecond, 20*time.Millisecond
	var bad atomic.Bool
	r.router.Around = func(ctx context.Context, call string, n int, land func(context.Context) error) error {
		if call == "Gate.Open" {
			r.router.Edit(func(w *fake.World) { bad.Store(bad.Load() || len(w.Instances[n].Rules.Personal) == 0) })
		}
		return land(ctx)
	}
	if err := r.e.Start(); err != nil {
		t.Fatal(err)
	}
	id := r.create("Alex", false)
	if _, err := r.e.SetPersonal(id, 0, rule("a.example.com"), false); err != nil {
		t.Fatal(err)
	}
	r.idle()
	bad.Store(false)
	n := r.st.Get().Engineers[id].Alloc.Instance
	r.net(id, func(w *fake.World, c string) { w.Instances[n].Rules.Personal = nil; delete(w.Nets, c) })
	eventually(t, "it is back", func() bool { a, _ := r.netNow(id); return a == backend.Open })
	if bad.Load() {
		t.Error("opened on a core without the person's rules")
	}
	eventually(t, "no fault", func() bool { return r.st.Get().Engineers[id].Fault == "" })
	r.consistent()
}

// The allow-list cannot be set again. Something outside may have put in another one, so after the
// third failure it is emptied, and when not even that works everyone is blocked.
func TestOutsideAllowListThatCannotBeSet(t *testing.T) {
	for _, emptied := range []bool{true, false} {
		t.Run(map[bool]string{true: "emptied", false: "not even emptied"}[emptied], func(t *testing.T) {
			dir := t.TempDir()
			synctest.Test(t, func(t *testing.T) {
				r := open(t, dir, false)
				var left atomic.Int32
				var stored atomic.Value
				stored.Store(0)
				r.router.Around = func(ctx context.Context, call string, _ int, land func(context.Context) error) error {
					if call == "Network.SetOfficeAccess" && left.Load() > 0 {
						if left.Add(-1); !emptied || stored.Swap(stored.Load().(int)+1).(int) < 3 {
							return errors.New("nft does not answer")
						}
					}
					return land(ctx)
				}
				if err := r.e.Start(); err != nil {
					t.Fatal(err)
				}
				list := []backend.AccessRule{{Address: "192.0.2.9", Protocol: "tcp", Port: 443}}
				op, err := r.e.SetOfficeAccess("admin", store.OfficeAccess{Rules: list})
				if err != nil {
					t.Fatal(err)
				}
				r.want(op, store.Done)
				id := r.create("Alex", false)
				other := append(slices.Clone(list), backend.AccessRule{Address: "192.0.2.77", Protocol: "tcp", Port: 22})
				r.net(id, func(w *fake.World, _ string) { w.Access = other })
				left.Store(2) // twice is no reason to take anything away
				time.Sleep(3 * time.Minute)
				if slices.Contains(r.calls(), r.call("Gate.Close", id)) || !r.e.AccessInForce() {
					t.Error("two failures had an effect")
				}
				r.net(id, func(w *fake.World, _ string) { w.Access = other })
				stored.Store(0)
				left.Store(1000)
				time.Sleep(100 * time.Second)
				a, _ := r.netNow(id)
				var now []backend.AccessRule
				r.router.Edit(func(w *fake.World) { now = w.Access })
				if emptied && (a != backend.Open || len(now) > 1) || !emptied && a == backend.Open || !emptied && r.e.AccessInForce() {
					t.Errorf("%v with the list %v, in force: %v", a, now, r.e.AccessInForce())
				}
				left.Store(0)
				time.Sleep(3 * time.Minute)
				if a, _ := r.netNow(id); a != backend.Open || !r.e.AccessInForce() {
					t.Errorf("afterwards: %v", a)
				}
				r.close()
			})
		})
	}
}

// A repair that takes longer than the time between two looks, and fails, is followed by a pause.
func TestOutsideSlowRepairLeavesRoom(t *testing.T) {
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		r := open(t, dir, false)
		var slow atomic.Bool
		r.router.Before = func(ctx context.Context, c string, _ int) error {
			if c == "Network.Ensure" && slow.Load() {
				time.Sleep(70 * time.Second)
				return errors.New("no")
			}
			return nil
		}
		if err := r.e.Start(); err != nil {
			t.Fatal(err)
		}
		id := r.create("Alex", false)
		r.want(r.do(id, "stop"), store.Done)
		slow.Store(true)
		r.net(id, func(w *fake.World, c string) { delete(w.Nets, c) })
		time.Sleep(90 * time.Second)
		op := r.do(id, "follow_on")
		time.Sleep(150 * time.Second)
		if s := r.st.Get().Ops[op].State; s == store.Running {
			t.Error("the change still waits for the repairs")
		}
		slow.Store(false)
		time.Sleep(80 * time.Second)
		r.close()
	})
}

// As long as nobody can read a network it stays closed. It isn't opened and closed in turn.
func TestOutsideUnreadableStaysClosed(t *testing.T) {
	for _, call := range []string{"Gate.State", "Network.Inspect"} {
		t.Run(call, func(t *testing.T) {
			dir := t.TempDir()
			synctest.Test(t, func(t *testing.T) {
				r := open(t, dir, false)
				var hung atomic.Bool
				r.router.Before = func(ctx context.Context, c string, _ int) error {
					if c == call && hung.Load() {
						<-ctx.Done()
						return ctx.Err()
					}
					return nil
				}
				if err := r.e.Start(); err != nil {
					t.Fatal(err)
				}
				id := r.create("Alex", false)
				r.want(r.do(id, "suspend"), store.Done)
				hung.Store(true)
				r.net(id, func(*fake.World, string) {})
				r.do(id, "resume")
				time.Sleep(15 * time.Minute)
				for _, c := range r.calls() {
					if c == r.call("Gate.Open", id) {
						t.Error("opened although nobody can read it")
						break
					}
				}
				hung.Store(false)
				time.Sleep(time.Minute)
				r.close()
			})
		})
	}
}
