package engine_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/txehq/OpenClash/office/internal/backend"
	"github.com/txehq/OpenClash/office/internal/backend/fake"
	"github.com/txehq/OpenClash/office/internal/engine"
	"github.com/txehq/OpenClash/office/internal/store"
)

var (
	office1 = backend.AccessRule{Address: "192.0.2.9", Protocol: "tcp", Port: 443}
	foreign = backend.AccessRule{Address: "192.0.2.77", Protocol: "tcp", Port: 22}
)

// inBubble runs fn with an office allow-list of one entry. around gets every call after that.
func inBubble(t *testing.T, around func(r *rig, ctx context.Context, call string, n int, land func(context.Context) error) error, fn func(r *rig)) {
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		r := open(t, dir, false)
		r.router.Around = func(ctx context.Context, call string, n int, land func(context.Context) error) error {
			return around(r, ctx, call, n, land)
		}
		if err := r.e.Start(); err != nil {
			t.Fatal(err)
		}
		op, err := r.e.SetOfficeAccess("admin", store.OfficeAccess{Rules: []backend.AccessRule{office1}})
		if err != nil {
			t.Fatal(err)
		}
		r.want(op, store.Done)
		fn(r)
		r.close()
	})
}

// Something outside takes a network away and puts in another allow-list. Nothing opens before the
// stored list, or none, was set after that, whoever wants to open.
func TestNothingOpensOnADoubtfulList(t *testing.T) {
	for what, down := range map[string]string{"repair": "", "start": "stop", "resume": "suspend"} {
		t.Run(what, func(t *testing.T) {
			var mu sync.Mutex
			slow := false
			inBubble(t, func(r *rig, ctx context.Context, call string, _ int, land func(context.Context) error) error {
				mu.Lock()
				wait := slow
				mu.Unlock()
				if call == "Network.SetOfficeAccess" && wait {
					time.Sleep(7 * time.Second)
				}
				if call == "Gate.Open" {
					r.router.Edit(func(w *fake.World) {
						if slices.Contains(w.Access, foreign) {
							t.Error("opened with the foreign list")
						}
					})
				}
				return land(ctx)
			}, func(r *rig) {
				id := r.create("Alex", false)
				if down != "" {
					r.want(r.do(id, down), store.Done)
				}
				time.Sleep(time.Second)
				mu.Lock()
				slow = true
				mu.Unlock()
				r.net(id, func(w *fake.World, c string) { delete(w.Nets, c); w.Access = []backend.AccessRule{office1, foreign} })
				if down != "" {
					r.want(r.do(id, what), store.Done)
				}
				time.Sleep(2 * time.Minute)
				if a, _ := r.netNow(id); a != backend.Open || r.st.Get().Engineers[id].Fault != "" {
					t.Errorf("afterwards %v, %q", a, r.st.Get().Engineers[id].Fault)
				}
			})
		})
	}
}

// The same while an engineer is being set up: their network was made, and is gone before it is opened.
func TestSetupOnADoubtfulList(t *testing.T) {
	for _, after := range []string{"Profiles.ExitIP", "Network.Ensure", "a failed Network.Ensure"} {
		t.Run("after "+after, func(t *testing.T) {
			var mu sync.Mutex
			done := false
			inBubble(t, func(r *rig, ctx context.Context, call string, _ int, land func(context.Context) error) error {
				if call == "Network.SetOfficeAccess" {
					time.Sleep(7 * time.Second)
				}
				if call == "Gate.Open" {
					r.router.Edit(func(w *fake.World) {
						if slices.Contains(w.Access, foreign) {
							t.Error("opened with the foreign list")
						}
					})
				}
				err := land(ctx)
				mu.Lock()
				defer mu.Unlock()
				if strings.HasSuffix(after, call) && !done {
					done = true
					failed := after != call // it has worked all the same
					r.router.Edit(func(w *fake.World) {
						if w.Access = []backend.AccessRule{office1, foreign}; !failed {
							clear(w.Nets)
						}
					})
					if failed {
						err = errors.New("no answer")
					}
				}
				return err
			}, func(r *rig) {
				id, op, err := r.e.Create(context.Background(), "admin", engine.NewEngineer{Name: "Alex", Email: "alex@example.com", Link: link})
				if err != nil {
					t.Fatal(err)
				}
				time.Sleep(3 * time.Second)
				if r.st.Get().Ops[op].State == store.Failed {
					if _, err := r.e.Retry(id, "admin"); err != nil {
						t.Fatal(err)
					}
				}
				r.want(op, store.Done)
			})
		})
	}
}

// The stored list cannot be set three times, and then the emptying hangs and ignores its limit. From
// the third failure on nothing opens. Who is online stays so for ten seconds, and is closed then.
func TestEmptyingHangs(t *testing.T) {
	var mu sync.Mutex
	broken, began := false, time.Time{}
	release := make(chan struct{})
	opened := map[int]time.Time{}
	inBubble(t, func(r *rig, ctx context.Context, call string, n int, land func(context.Context) error) error {
		mu.Lock()
		now := broken
		if call == "Gate.Open" {
			opened[n] = time.Now()
		}
		mu.Unlock()
		if call == "Network.SetOfficeAccess" && now {
			if len(fake.ListOf(ctx)) > 0 {
				return errors.New("no")
			}
			mu.Lock()
			if began.IsZero() {
				began = time.Now()
			}
			mu.Unlock()
			<-release
		}
		return land(ctx)
	}, func(r *rig) {
		release = make(chan struct{}) // of this bubble
		id, other := r.create("Alex", false), r.create("Blake", false)
		r.want(r.do(other, "stop"), store.Done)
		n := r.st.Get().Engineers[other].Alloc.Instance
		r.net(id, func(w *fake.World, _ string) { w.Access = []backend.AccessRule{office1, foreign} })
		mu.Lock()
		broken, opened = true, map[int]time.Time{}
		mu.Unlock()
		for range 300 {
			time.Sleep(time.Second)
			mu.Lock()
			done := !began.IsZero()
			mu.Unlock()
			if done {
				break
			}
		}
		if began.IsZero() {
			t.Error("never emptied")
		}
		r.do(other, "start")
		time.Sleep(time.Until(began.Add(9 * time.Second)))
		if a, _ := r.netNow(id); a != backend.Open {
			t.Error("closed before the emptying had its time")
		}
		time.Sleep(3 * time.Second)
		if a, _ := r.netNow(id); a == backend.Open {
			t.Error("still open although nobody knows which list is in force")
		}
		time.Sleep(time.Minute)
		if r.e.AccessInForce() {
			t.Error("the list is said to be in force")
		}
		mu.Lock()
		if at, ok := opened[n]; ok {
			t.Errorf("opened %v after the emptying began", at.Sub(began))
		}
		broken = false
		mu.Unlock()
		close(release)
		time.Sleep(3 * time.Minute)
		if a, _ := r.netNow(id); a != backend.Open || !r.e.AccessInForce() {
			t.Errorf("afterwards %v", a)
		}
	})
}

// Two failures, a change by an administrator that succeeds, and one failure more are not three in a row.
func TestASuccessBeginsTheCountAnew(t *testing.T) {
	var mu sync.Mutex
	left, emptied := 0, 0
	inBubble(t, func(_ *rig, ctx context.Context, call string, _ int, land func(context.Context) error) error {
		if call == "Network.SetOfficeAccess" {
			mu.Lock()
			defer mu.Unlock()
			if len(fake.ListOf(ctx)) == 0 {
				emptied++
			}
			if left > 0 {
				left--
				return errors.New("no")
			}
		}
		return land(ctx)
	}, func(r *rig) {
		r.create("Alex", false)
		fails := func(n int) {
			mu.Lock()
			left, emptied = n, 0
			mu.Unlock()
			for range 200 {
				time.Sleep(500 * time.Millisecond)
				mu.Lock()
				done := left == 0
				mu.Unlock()
				if done {
					return
				}
			}
			t.Error("not tried")
		}
		fails(2)
		op, err := r.e.SetOfficeAccess("admin", store.OfficeAccess{Rev: 1, Rules: []backend.AccessRule{office1, foreign}})
		if err != nil {
			t.Fatal(err)
		}
		r.want(op, store.Done)
		fails(1)
		time.Sleep(time.Second)
		if emptied != 0 {
			t.Error("the list was emptied after one failure")
		}
	})
}

// After a start of the daemon the looks are spread over the minute, and never many at once. Those that
// hang keep nobody else from being looked at, and waiting for a place is no missing answer.
func TestLooksAreSpread(t *testing.T) {
	const many = 24
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		r := open(t, dir, true)
		var ids []string
		for i := range many {
			ids = append(ids, r.create(fmt.Sprintf("Eng%02d", i), false))
		}
		r.close()
		r = open(t, dir, false)
		var mu sync.Mutex
		now, most, quarters, hung, begun := 0, 0, map[int]int{}, 0, time.Now()
		r.router.Around = func(ctx context.Context, call string, n int, land func(context.Context) error) error {
			if call != "Gate.State" && call != "Network.Inspect" {
				return land(ctx)
			}
			mu.Lock()
			since, stuck := time.Since(begun), n-10 <= hung
			if since > 5*time.Second { // the start looks at everyone at once
				now++
				most = max(most, now)
				quarters[int(since/(15*time.Second))]++
			}
			mu.Unlock()
			defer func() {
				if since > 5*time.Second {
					mu.Lock()
					now--
					mu.Unlock()
				}
			}()
			if stuck {
				<-ctx.Done()
				return ctx.Err()
			}
			time.Sleep(900 * time.Millisecond)
			return land(ctx)
		}
		if err := r.e.Start(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(65 * time.Second)
		mu.Lock()
		for q := range 4 {
			if quarters[q] < many/4 || quarters[q] > 2*many {
				t.Errorf("looks in each quarter of the first minute: %v", quarters)
				break
			}
		}
		if most > 16 {
			t.Errorf("%d looks at once", most)
		}
		hung = many - 2
		mu.Unlock()
		r.router.Edit(func(w *fake.World) { w.Calls = nil })
		last := ids[many-1]
		r.net(last, func(w *fake.World, c string) { delete(w.Nets, c) })
		time.Sleep(100 * time.Second)
		if a, _ := r.netNow(last); a != backend.Open {
			t.Error("those that hang keep the others from being looked at")
		}
		if slices.Contains(r.calls(), r.call("Gate.Close", ids[many-2])) {
			t.Error("waiting for a place counted as a missing answer")
		}
		mu.Lock()
		hung = 0
		mu.Unlock()
		time.Sleep(time.Minute)
		r.close()
		time.Sleep(2 * time.Second) // for the looks that were on their way
	})
}

// The network of somebody who is cut off cannot be read: the page says so until it can, and the log
// has one entry.
func TestUnreadableWhileCutOff(t *testing.T) {
	for _, kind := range []string{"stop", "suspend"} {
		t.Run(kind, func(t *testing.T) {
			var mu sync.Mutex
			hung := false
			inBubble(t, func(_ *rig, ctx context.Context, call string, _ int, land func(context.Context) error) error {
				mu.Lock()
				stuck := hung && call == "Network.Inspect"
				mu.Unlock()
				if stuck {
					return errors.New("no")
				}
				return land(ctx)
			}, func(r *rig) {
				id := r.create("Alex", false)
				r.want(r.do(id, kind), store.Done)
				mu.Lock()
				hung = true
				mu.Unlock()
				time.Sleep(10 * time.Minute)
				if !strings.Contains(r.e.Outside(id), "cannot be read") {
					t.Errorf("the page says %q", r.e.Outside(id))
				}
				if n := r.logged("network_unreadable", "failed"); n != 1 {
					t.Errorf("%d entries in the log", n)
				}
				mu.Lock()
				hung = false
				mu.Unlock()
				time.Sleep(2 * time.Minute)
				if r.e.Outside(id) != "" {
					t.Errorf("the page still says %q", r.e.Outside(id))
				}
			})
		})
	}
}

// A call that has succeeded is a success, also when its context has ended by the time somebody looks.
func TestAResultCounts(t *testing.T) {
	for range 100 {
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		done <- nil
		cancel()
		if err := engine.ResultOr(ctx, done); err != nil {
			t.Fatal(err)
		}
	}
}
