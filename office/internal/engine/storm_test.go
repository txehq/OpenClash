package engine_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"log/slog"
	"math/rand/v2"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/txehq/OpenClash/office/internal/backend"
	"github.com/txehq/OpenClash/office/internal/backend/fake"
	"github.com/txehq/OpenClash/office/internal/config"
	"github.com/txehq/OpenClash/office/internal/engine"
	"github.com/txehq/OpenClash/office/internal/live"
	"github.com/txehq/OpenClash/office/internal/numbering"
	"github.com/txehq/OpenClash/office/internal/officelog"
	"github.com/txehq/OpenClash/office/internal/secret"
	"github.com/txehq/OpenClash/office/internal/store"
)

// TestStorm runs random operations on several engineers and on everyone, on a fake clock.
// Calls on the router fail, hang until they are cancelled, ignore that, or finish late, and
// the daemon is killed at random points and started again, sometimes after a reboot.
//
// OC_STORM_SEEDS=100 runs the seeds 1 to 100, OC_STORM_SEEDS=7-7 only seed 7. What goes wrong
// in a call depends on the seed and on which call it is, not on the order in which goroutines
// run. So a seed gives the same storm again, but for what the scheduler decides:
// repeat it with -count when it passes. OC_STORM_TRACE=1 shows every event.
func TestStorm(t *testing.T) {
	from, to := 1, 60
	if v := os.Getenv("OC_STORM_SEEDS"); v != "" {
		a, b, ranged := strings.Cut(v, "-")
		if !ranged {
			a, b = "1", a
		}
		var err1, err2 error
		from, err1 = strconv.Atoi(a)
		to, err2 = strconv.Atoi(b)
		if err := errors.Join(err1, err2); err != nil {
			t.Fatal(err)
		}
	}
	for seed := from; seed <= to; seed++ {
		t.Run(strconv.Itoa(seed), func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			if d, err := os.MkdirTemp("/dev/shm", "storm"); err == nil { // every write is synced
				dir = d
				defer os.RemoveAll(d)
			}
			// a lock held across a call that hangs stops the fake clock for ever
			stuck := time.AfterFunc(30*time.Second, func() {
				buf := make([]byte, 1<<22)
				fmt.Printf("seed %d: the clock stands still: a lock is held across a call\n%s\n", seed, buf[:runtime.Stack(buf, true)])
				os.Exit(1)
			})
			defer stuck.Stop()
			synctest.Test(t, func(t *testing.T) {
				s := &storm{t: t, seed: uint64(seed), dir: dir, router: fake.New(""), rng: rand.New(rand.NewPCG(uint64(seed), 1)),
					healed: make(chan struct{}), begun: time.Now(), people: map[string]*person{}, count: map[string]int{}, inflight: map[int]string{}}
				s.run()
			})
		})
	}
}

const (
	closeCall, openCall = "Gate.Close", "Gate.Open"

	crashBound   = 3 * time.Minute   // until a core that broke by itself is noticed and the network closed
	gateBound    = 15 * time.Second  // from an accepted stop, or the last trouble with the gate, until it is closed
	startBound   = time.Minute       // for a daemon that starts
	cleanBound   = 150 * time.Second // for one operation on an engineer without faults; a reload waits twice behind others
	outsideBound = 4 * time.Minute   // until a change from outside is undone; a look can get no answer three times
	calmBound    = 6 * time.Minute   // for everything, once the faults stop
)

type storm struct {
	t      *testing.T
	seed   uint64
	rng    *rand.Rand // of the driver only
	dir    string
	router *fake.Router
	begun  time.Time
	healed chan struct{} // closed when the faults stop
	wg     sync.WaitGroup
	lives  int
	shared bool // what concerns everyone has faults too
	disk   bool // the disk is full at times

	foreign time.Time // when something outside last put in another allow-list
	stuck   int       // how many of the next calls for the list fail; the last one hangs
	stuckAt time.Time // when one last failed, for this or any other reason

	slowest time.Duration // operation of an engineer without faults

	mu       sync.Mutex
	d        *life
	people   map[string]*person
	count    map[string]int // of each call, for its plan
	now      int            // counts events
	trace    []string
	seen     map[string]bool
	inflight map[int]string
	ops      []*watched
}

// person is what the test expects of an engineer.
type person struct {
	id, name string
	instance int
	faulty   bool
	cut      bool                    // a stop, suspend or delete was accepted, and no start or resume since
	cutAt    time.Time               // when, or when the daemon started
	barred   bool                    // it was a suspend or delete, so the portal is closed too
	trouble  [backend.Open]time.Time // the last fault of a call that closes the network, by what it leaves
	opened   int                     // event at which the network was last opened
	reason   int                     // event that last gave a reason to close it
	crashed  time.Time               // when the core last broke by itself
	outside  time.Time               // when something outside last changed the network
	gone     bool                    // their network went together with a change of the allow-list
	doubt    bool                    // and the daemon was told
	openAt   time.Time               // when the network was last opened
	paused   time.Time               // until then the core refuses connections, because it applies a profile
}

type watched struct {
	excused bool // see excused
	op, id  string
	at      time.Time
	over    bool
}

// life is one daemon from its start to its kill.
type life struct {
	s     *storm
	e     *engine.Engine
	st    *store.Store
	dir   string
	dead  chan struct{}  // closed by the kill
	kill  int            // events until the kill; 0 is never
	ready bool           // Start has returned
	out   map[string]int // calls that have not returned, by method and instance
	at    time.Time
}

func (s *storm) say(format string, a ...any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.trace = append(s.trace, fmt.Sprintf("%9.3f ", time.Since(s.begun).Seconds())+fmt.Sprintf(format, a...))
}

// wrong reports a broken promise, each kind once for a seed.
func (s *storm) wrong(kind, format string, a ...any) {
	s.say("WRONG %s: "+format, append([]any{kind}, a...)...)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.seen == nil {
		s.seen = map[string]bool{}
	}
	if s.seen[kind] {
		return
	}
	s.seen[kind] = true
	s.t.Errorf("seed %d at %.3fs: %s: %s; in flight: %v", s.seed, time.Since(s.begun).Seconds(), kind, fmt.Sprintf(format, a...), s.inflight)
	if n := len(s.trace); os.Getenv("OC_STORM_TRACE") == "" {
		s.t.Logf("before that:\n%s", strings.Join(s.trace[max(0, n-40):], "\n"))
	}
}

func isDead(d *life) bool {
	select {
	case <-d.dead:
		return true
	default:
		return false
	}
}

// point is a moment at which the daemon can die. A goroutine of a dead daemon ends at its next
// one, so nothing it does reaches the disk or the router any more.
func (d *life) point(string) {
	d.s.mu.Lock()
	if d.kill > 0 {
		if d.kill--; d.kill == 0 {
			close(d.dead)
		}
	}
	d.s.mu.Unlock()
	if isDead(d) {
		runtime.Goexit()
	}
}

// plan is what happens in one call.
type plan struct {
	wait  time.Duration
	fault string
	late  time.Duration
}

func (s *storm) plan(call string, instance int, faulty bool) plan {
	s.mu.Lock()
	key := fmt.Sprint(call, instance)
	s.count[key]++
	h := fnv.New64a()
	fmt.Fprint(h, key, s.count[key])
	s.mu.Unlock()
	r := rand.New(rand.NewPCG(s.seed, h.Sum64()))
	p := plan{wait: time.Duration(1+r.IntN(400)) * time.Millisecond}
	if call == closeCall || call == openCall {
		p.wait = time.Duration(1+r.IntN(5)) * time.Millisecond
	}
	p.late = time.Duration(1+r.IntN(400)) * time.Second
	if faulty && r.IntN(100) < 30 {
		p.fault = []string{"fails", "fails", "fails after all", "hangs", "hangs", "ignores", "ignores", "lingers"}[r.IntN(8)]
	}
	return p
}

// personOf finds who has the instance now; someone who was deleted may have had it before.
func (s *storm) personOf(now *store.State, instance int) *person {
	for id, p := range s.people {
		if p.instance == instance && now.Engineers[id] != nil {
			return p
		}
	}
	return nil
}

func sharedCall(instance int) bool { return instance == 0 || instance == 10 }

// around carries out a call of the engine on the router.
func (d *life) around(ctx context.Context, call string, instance int, land func(context.Context) error) error {
	s := d.s
	d.point("call")
	now := d.st.Get() // not under s.mu: the store calls point with its own lock held
	s.mu.Lock()
	p := s.personOf(now, instance)
	faulty := p != nil && p.faulty || sharedCall(instance) && s.shared
	s.now++
	me := s.now
	key := fmt.Sprint(call, " ", instance)
	if call == closeCall { // one that blocks must not wait for one that leaves the portal
		key += " " + fake.AccessOf(ctx).String()
	}
	s.inflight[me] = fmt.Sprintf("%s, since %.3f", key, time.Since(s.begun).Seconds())
	d.out[key]++
	out := d.out[key]
	s.mu.Unlock()
	if out > 1 { // however long one hangs, and whatever it ignores
		s.wrong("calls pile up", "%d calls of %s have not returned", out, key)
	}
	select {
	case <-s.healed:
		faulty = false
	default:
	}
	pl := s.plan(call, instance, faulty)
	s.mu.Lock()
	if call == "Network.SetOfficeAccess" && s.stuck > 0 {
		if s.stuck--; s.stuck > 0 {
			pl.fault = "fails"
		} else {
			pl.fault, pl.late = "ignores", time.Duration(20+me%100)*time.Second
		}
		s.count["list "+pl.fault]++
		select {
		case <-s.healed:
			pl.fault = ""
		default:
		}
	}
	s.mu.Unlock()
	s.say("  %s %d %s", call, instance, pl.fault)
	trouble := func() {
		if pl.fault == "" {
			return
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		s.now++
		if call == "Network.SetOfficeAccess" {
			s.stuckAt = time.Now()
		}
		for _, q := range s.people {
			if q == p || sharedCall(instance) {
				q.reason = s.now
			}
		}
		if p != nil && call == closeCall {
			p.trouble[fake.AccessOf(ctx)] = time.Now()
		}
	}
	trouble()
	defer func() {
		trouble()
		s.mu.Lock()
		delete(s.inflight, me)
		d.out[key]--
		s.mu.Unlock()
		d.point("called")
	}()
	wait := func(w time.Duration) { // whatever the context says
		select {
		case <-time.After(w):
		case <-s.healed:
		case <-d.dead:
		}
	}
	if p != nil && call == "Profiles.ExitIP" && pl.late%(5*time.Second) == 0 { // replaced while it is asked
		defer s.replace(p)
	}
	hit := func(ctx context.Context) error {
		d.point("land")
		return s.hit(d, p, call, instance, func() error { return land(ctx) })
	}
	select {
	case <-time.After(pl.wait):
	case <-ctx.Done():
		return ctx.Err()
	}
	no := &backend.Error{Message: call + " failed on purpose"}
	if p != nil && slices.Contains([]string{"Instances.Healthy", "Rules.InForce", "Profiles.ExitIP"}, call) {
		s.mu.Lock()
		paused := time.Now().Before(p.paused)
		s.mu.Unlock()
		if paused { // this is no reason to close anything
			s.say("  %s %d refused for a moment", call, instance)
			return errors.New("connection refused")
		}
	}
	switch pl.fault {
	case "fails":
		return no
	case "fails after all":
		if call == "Profiles.Keep" { // an error means that nothing has changed
			return no
		}
		_ = hit(ctx)
		return no
	case "hangs":
		select {
		case <-ctx.Done():
		case <-s.healed:
		}
		if call == "Instances.Load" { // it was cut off halfway
			s.router.Edit(func(w *fake.World) {
				if i := w.Instances[instance]; i != nil {
					i.Torn = true
				}
			})
		}
		return errors.Join(no, ctx.Err())
	case "ignores":
		wait(pl.late)
		return hit(context.Background())
	case "lingers":
		err := hit(ctx)
		wait(pl.late)
		return err
	}
	return hit(ctx)
}

// hit lets a call take effect, and looks at what it did.
func (s *storm) hit(d *life, p *person, call string, instance int, land func() error) error {
	wasCut, wasBarred, wasOpen, hadPortal := false, false, false, false
	s.mu.Lock()
	if p != nil {
		wasCut, wasBarred = p.cut, p.barred
	}
	s.mu.Unlock()
	if p != nil {
		wasOpen, hadPortal = s.reach(p.id)
	}
	err := land()
	if err != nil || p == nil {
		return err
	}
	s.say("  %s %d landed", call, instance)
	broke, unchecked, bad, stiff := false, false, false, false // on the way; never ask the router under s.mu
	s.router.Edit(func(w *fake.World) {
		if i := w.Instances[instance]; i != nil {
			broke = call == openCall && i.Checked != i.Starts
			unchecked = call == openCall && i.Good != i.Loaded
			bad = i.Working != 0 && i.Working == i.Bad
			stiff = i.Stiff != 0 && (i.Stiff == i.New || i.Stiff == i.Loaded)
		}
	})
	if call == openCall {
		s.allowed(d, p)
	}
	if unchecked {
		s.wrong("opened on a profile nobody checked", "%s", p.name)
	}
	if bad {
		s.wrong("a bad profile was kept", "%s", p.name)
	}
	s.mu.Lock()
	if call == "Instances.Load" {
		p.paused = time.Now().Add(time.Duration(s.now%4000) * time.Millisecond)
	}
	s.now++
	if call == "Network.Inspect" && p.gone {
		p.doubt = true
	}
	if call == "Network.Inspect" || call == "Network.Ensure" { // it is there again before anybody looked
		p.gone = false
	}
	unset := !s.stuckAt.IsZero() && time.Since(s.stuckAt) < calmBound // then everyone is closed
	reason, opened, crashed, outside := p.reason, p.opened, p.crashed, p.outside
	if p.openAt.After(crashed) && p.openAt.Sub(crashed) < 2*crashBound {
		crashed = p.openAt // the core broke before the call took effect
	}
	if call == openCall {
		p.opened, p.openAt = s.now, time.Now()
		if broke {
			p.reason = s.now + 1
		}
		if p.openAt.Sub(crashed) < 2*crashBound {
			crashed = p.openAt
		}
	}
	s.mu.Unlock()
	if _, portal := s.reach(p.id); wasBarred && portal && !hadPortal && time.Since(outside) > outsideBound {
		s.wrong("portal after a suspend", "%s was suspended or deleted before, and %s lets them reach the portal", p.name, call)
	}
	if call == openCall && wasCut {
		s.wrong("opened after a stop", "%s was stopped, suspended or deleted before, and %s takes effect", p.name, call)
	}
	if eng := d.st.Get().Engineers[p.id]; call == closeCall && wasOpen && !wasCut && reason < opened && !s.disk && !stiff && !unset && eng != nil &&
		eng.State == store.Online && !s.waiting(d, p.id) {
		s.wrong("closed for no reason", "%s was online and healthy, and nothing has happened since the network was opened", p.name)
	}
	s.router.Edit(func(w *fake.World) {
		i := w.Instances[instance]
		for _, n := range w.Nets {
			if eng := d.st.Get().Engineers[p.id]; eng != nil && i != nil && n.VLAN == eng.Alloc.VLAN && n.Open && i.Running && i.Checked != i.Starts &&
				time.Since(crashed) > crashBound && time.Since(outside) > outsideBound {
				s.wrong("open without a check", "after %s the network of %s is open on a core whose exit was not checked", call, p.name)
			}
		}
	})
	return nil
}

// allowed looks at the office allow-list when a network opens: it is the stored one, the one an
// administrator is setting, or empty.
//
// A list from outside is noticed at the next look only, but at once by who finds that their network is gone.
func (s *storm) allowed(d *life, p *person) {
	state := d.st.Get()
	ok := [][]backend.AccessRule{nil, state.Access.Rules}
	for _, o := range state.Ops {
		if o.State == store.Running && o.Access != nil {
			ok = append(ok, o.Access.Rules)
		}
	}
	var now []backend.AccessRule
	s.router.Edit(func(w *fake.World) { now = slices.Clone(w.Access) })
	s.mu.Lock()
	unseen := slices.Contains(now, foreign) && !p.doubt && time.Since(s.foreign) < outsideBound
	if p.doubt && !slices.Contains(now, foreign) {
		p.doubt = false
	}
	s.mu.Unlock()
	if unseen {
		return
	}
	if !slices.ContainsFunc(ok, func(l []backend.AccessRule) bool { return fmt.Sprint(l) == fmt.Sprint(now) }) {
		s.wrong("opened with a withdrawn allow-list", "%v is in force, stored is %v", now, state.Access.Rules)
	}
}

// excused remembers that an operation ran while the allow-list could not be set.
func (s *storm) excused(op string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, w := range s.ops {
		w.excused = w.excused || w.op == op
	}
}

// waiting says that something an administrator asked for still has to be done for id.
func (s *storm) waiting(d *life, id string) bool {
	for _, o := range d.st.Get().Ops {
		if o.State != store.Running || o.By == "system" || o.Kind == "reload" || o.Kind == "change_subscription" || o.Kind == "reload_all" { // they leave it open
			continue
		}
		if o.Engineer == id {
			return true
		}
		for _, st := range o.Steps {
			if strings.HasSuffix(st.Name, ":"+id) && (st.State == store.Pending || st.State == store.Running) {
				return true
			}
		}
	}
	return false
}

// reach says what someone can reach now.
func (s *storm) reach(id string) (open, portal bool) {
	if eng := s.life().st.Get().Engineers[id]; eng != nil {
		s.router.Edit(func(w *fake.World) {
			if n := w.Nets[eng.Alloc.CIDR.String()]; n != nil {
				open, portal = n.Open, n.Portal
			}
		})
	}
	return open, portal
}

func (s *storm) life() *life {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.d
}

// slowReader is a router whose state can be as slow to read as anything else.
type slowReader struct{ d *life }

func (r slowReader) Snapshot(ctx context.Context) (live.Snapshot, error) {
	err := r.d.around(ctx, "Live.Snapshot", 0, func(ctx context.Context) error { return ctx.Err() })
	return live.Snapshot{}, err
}
func (r slowReader) RouterAddrs() ([]netip.Addr, error) {
	return nil, r.d.around(context.Background(), "Live.RouterAddrs", 0, func(context.Context) error { return nil })
}

func (s *storm) start(dir, boot string) {
	st, err := store.Open(filepath.Join(dir, "state"))
	if err != nil {
		s.t.Fatal(err)
	}
	d := &life{s: s, st: st, dir: dir, dead: make(chan struct{}), at: time.Now(), out: map[string]int{}}
	if s.rng.IntN(3) == 0 { // soon, such as while it starts
		d.kill = 1 + s.rng.IntN(150)
	}
	router := s.router.Again()
	router.Around = d.around
	d.e = engine.New(engine.Options{BootID: boot, Store: st, Log: officelog.Open(filepath.Join(dir, "state", "log.jsonl"), time.Now),
		Config: config.Default(), Backends: router.Backends(), Live: slowReader{d}, Now: time.Now, Logger: slog.New(slog.DiscardHandler)})
	d.st.Hook, d.e.Hook, d.e.Log.Hook = d.point, d.point, d.point
	s.mu.Lock()
	s.d = d
	s.now++
	for id, p := range s.people { // what was being accepted when it died is known only now
		eng := st.Get().Engineers[id]
		if eng == nil {
			delete(s.people, id)
			continue
		}
		p.reason, p.cutAt = s.now, time.Now()
		p.cut = eng.State == store.Stopped || eng.State == store.Suspended || eng.State == store.Deleting
		for _, o := range st.Get().Ops {
			if o.Engineer == id && o.State == store.Running && (o.Kind == "start" || o.Kind == "resume") {
				p.cut = false
			}
		}
		p.barred = p.cut && eng.State != store.Stopped
	}
	for _, w := range s.ops {
		w.at = time.Now()
	}
	s.mu.Unlock()
	s.meet(d)
	s.say("START %d", s.lives)
	s.lives++
	began := time.Now()
	if !s.ask(d, startBound, "Start", func() { _ = d.e.Start() }) {
		return
	}
	s.say("started after %v", time.Since(began))
	s.mu.Lock()
	d.ready = true
	s.mu.Unlock()
}

// meet adds the engineers the store knows and the test does not.
func (s *storm) meet(d *life) {
	all := d.st.Get().Engineers
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, eng := range all {
		if s.people[id] == nil {
			n := eng.Alloc.Instance
			s.people[id] = &person{id: id, name: eng.Name, instance: n, faulty: s.faulty(n), reason: s.now}
		}
	}
}

// faulty decides for an instance, so that it is known before the engineer is.
func (s *storm) faulty(instance int) bool {
	return rand.New(rand.NewPCG(s.seed, uint64(instance))).IntN(2) == 0
}

// ask makes a request of the daemon. It returns false when the daemon died meanwhile.
func (s *storm) ask(d *life, bound time.Duration, what string, fn func()) bool {
	done := make(chan struct{})
	s.wg.Add(1)
	go func() { defer s.wg.Done(); fn(); close(done) }()
	select {
	case <-done:
	case <-d.dead:
		return false
	case <-time.After(bound):
		s.wrong("no answer", "%s has not returned after %v", what, bound)
	}
	return true
}

func (s *storm) pick(from ...string) string { return from[s.rng.IntN(len(from))] }

// request is one thing an administrator or an engineer does.
func (s *storm) request() {
	d := s.life()
	state := d.st.Get()
	var ids []string
	for id := range state.Engineers {
		ids = append(ids, id)
	}
	slices.SortFunc(ids, func(a, b string) int { return state.Engineers[a].Alloc.Slot - state.Engineers[b].Alloc.Slot })
	n := s.rng.IntN(100)
	if len(ids) == 0 || n < 12 && len(ids) < 5 {
		name := fmt.Sprintf("Eng%d", s.rng.IntN(1e6))
		link := engine.NewEngineer{Name: name, Email: strings.ToLower(name) + "@example.com", Link: link, Follow: s.rng.IntN(2) == 0}
		s.wg.Add(1)
		go func() { // it may wait for the router's state, and others must not wait for it
			defer s.wg.Done()
			id, op, err := d.e.Create(context.Background(), "admin", link)
			s.say("create %s: %v", name, err)
			s.meet(d)
			s.watch(op, id, err)
		}()
		return
	}
	if n < 30 {
		s.everyone(d)
		return
	}
	id := ids[s.rng.IntN(len(ids))]
	s.meet(d)
	s.mu.Lock()
	p := s.people[id]
	s.mu.Unlock()
	if p == nil {
		return
	}
	kinds := map[string][]string{
		store.Online:          {"stop", "stop", "suspend", "suspend", "reload", "reload", "reload", "reload", "delete", "follow_on", "follow_off", "personal", "personal", "retry", "link", "link", "wifi"},
		store.Stopped:         {"start", "start", "start", "suspend", "retry", "retry", "delete", "link", "link", "wifi"},
		store.Suspended:       {"resume", "resume", "resume", "retry", "retry", "delete", "link", "wifi"},
		store.SetupIncomplete: {"retry", "retry", "link", "delete"},
		store.Deleting:        {"retry"},
	}[state.Engineers[id].State]
	kind := s.pick(kinds...)
	if kind == "personal" {
		list := rule(fmt.Sprintf("p%d.example.com", s.rng.IntN(1000)))
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			defer s.giveReason(p)
			s.giveReason(p)
			old, err := d.st.LoadRules(id)
			if err == nil {
				_, err = d.e.SetPersonal(id, old.Rev, list, false)
			}
			s.say("personal rules of %s: %v", p.name, err)
		}()
		return
	}
	opens := kind == "start" || kind == "resume"
	if last := state.Ops[state.Engineers[id].LastOp]; kind == "retry" && last != nil {
		opens = last.Kind == "start" || last.Kind == "resume"
	}
	gentle := kind == "reload" || kind == "link"
	if last := state.Ops[state.Engineers[id].LastOp]; kind == "retry" && last != nil {
		gentle = last.Kind == "reload" || strings.HasPrefix(last.Kind, "change_subscription")
	}
	if state.Engineers[id].State == store.SetupIncomplete { // no profile has passed its checks yet
		gentle = false
	}
	if gentle {
		s.nextProfile(p)
	} else {
		s.giveReason(p)
	}
	s.mu.Lock()
	was, wasAt, wasBarred := p.cut, p.cutAt, p.barred
	if opens {
		p.cut, p.barred = false, false
	}
	s.mu.Unlock()
	s.ask(d, time.Second, kind, func() {
		var op string
		var err error
		switch kind {
		case "retry":
			op, err = d.e.Retry(id, "admin")
		case "link":
			op, err = d.e.ChangeSubscription(id, "admin", secret.Text(fmt.Sprintf("%s&n=%d", newLink, len(state.Ops))))
		case "wifi":
			if _, err = d.e.ShowWiFiPassword(id, "admin"); err != nil {
				op, err = d.e.ReplaceWiFiPassword(id, "admin")
			} else {
				err = errors.New("it was shown")
			}
		default:
			op, err = d.e.Begin(id, kind, "admin", func(e *store.Engineer) error {
				if strings.HasPrefix(kind, "follow") {
					e.Follow = kind == "follow_on"
				}
				return nil
			})
		}
		s.say("%s %s: %v %v", kind, p.name, op, err)
		s.mu.Lock()
		switch {
		case err != nil:
			p.cut, p.cutAt, p.barred = was, wasAt, wasBarred
		case kind == "stop" || kind == "suspend" || kind == "delete":
			p.cut, p.cutAt, p.barred = true, time.Now(), kind != "stop"
			for _, w := range s.ops {
				w.over = w.over || w.id == id // it took over
			}
		}
		if !gentle {
			s.now++
			p.reason = s.now
		}
		s.mu.Unlock()
		s.watch(op, id, err)
	})
}

// nextProfile decides what is wrong with the profile that is prepared next, if anything.
func (s *storm) nextProfile(p *person) {
	what := s.rng.IntN(6)
	s.router.Edit(func(w *fake.World) {
		if i := w.Instances[p.instance]; i != nil && i.Made > 0 && i.Working > 0 {
			switch what {
			case 0:
				i.Bad = i.Made + 1
			case 1:
				if i.Stiff != i.New && i.Stiff != i.Loaded { // or it may be on its way in or out of the core
					i.Stiff = i.Made + 1
				}
			}
		}
	})
	s.say("the next profile of %s: %d", p.name, what)
}

func (s *storm) giveReason(p *person) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.now++
	p.reason = s.now
}

func (s *storm) watch(op, id string, err error) {
	if err == nil {
		s.mu.Lock()
		defer s.mu.Unlock()
		p := s.people[id]
		for _, w := range s.ops {
			w.over = w.over || w.op == op // a retry is the same operation, and its time begins anew
		}
		s.ops = append(s.ops, &watched{op: op, id: id, at: time.Now(),
			over: p != nil && time.Since(p.crashed) < crashBound}) // it may fail for this
	}
}

// crash breaks the core of someone: it dies, or procd or a person starts it again.
func (s *storm) crash() {
	state := s.life().st.Get()
	s.mu.Lock()
	var who []*person
	for id, p := range s.people {
		if state.Engineers[id] != nil {
			who = append(who, p)
		}
	}
	s.mu.Unlock()
	if len(who) == 0 {
		return
	}
	slices.SortFunc(who, func(a, b *person) int { return a.instance - b.instance })
	p, dies := who[s.rng.IntN(len(who))], s.rng.IntN(2) == 0
	hurt := false
	s.router.Edit(func(w *fake.World) {
		if i := w.Instances[p.instance]; i != nil && i.Running {
			hurt = true
			if i.Starts++; dies {
				i.Running = false
			}
		}
	})
	if !hurt {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.now++
	p.reason, p.crashed = s.now, time.Now()
	for _, w := range s.ops {
		w.over = w.over || w.id == p.id // it may fail for this
	}
	s.trace = append(s.trace, fmt.Sprintf("%9.3f CRASH of %s, %d, stays down: %v", time.Since(s.begun).Seconds(), p.name, p.instance, dies))
}

// outside is something on the router that is not the daemon: it takes a network away or opens one, or
// flushes the whole table.
func (s *storm) outside() {
	state := s.life().st.Get()
	what := s.rng.IntN(7) // 5 and 6 put another allow-list in, 6 takes a network away with it
	s.mu.Lock()
	var who []*person
	for id, p := range s.people {
		if state.Engineers[id] != nil {
			who = append(who, p)
		}
	}
	s.mu.Unlock()
	if len(who) == 0 {
		return
	}
	slices.SortFunc(who, func(a, b *person) int { return a.instance - b.instance })
	if p := who[s.rng.IntN(len(who))]; what > 0 {
		who = []*person{p}
	}
	s.mu.Lock() // before it happens, so that nobody is blamed for it
	s.now++
	if what >= 5 {
		s.foreign, s.stuck = time.Now(), 0
		for _, p := range s.people {
			p.gone, p.doubt = false, false
		}
		if s.rng.IntN(2) == 0 { // and then it cannot be set, and the emptying hangs
			s.stuck = 4
		}
	}
	for _, p := range who {
		p.reason, p.outside = s.now, time.Now()
		for _, w := range s.ops {
			w.over = w.over || w.id == p.id
		}
	}
	s.mu.Unlock()
	s.router.Edit(func(w *fake.World) {
		if what == 0 {
			w.Access = nil
		}
		if what >= 5 {
			w.Access = append(slices.Clone(state.Access.Rules), foreign)
		}
		for _, p := range who {
			a := state.Engineers[p.id].Alloc
			n := w.Nets[a.CIDR.String()]
			switch {
			case n == nil || n.VLAN != a.VLAN:
			case what == 5:
			case what == 0 || what == 1 || what == 6:
				delete(w.Nets, a.CIDR.String())
				s.mu.Lock()
				p.gone = what == 6
				s.mu.Unlock()
			case what == 2:
				n.Open, n.Portal = false, false
			case what == 3:
				n.Open = false
			default:
				n.Open, n.Portal = true, true
			}
		}
	})
	s.say("OUTSIDE %d, %d engineers, the first %s", what, len(who), who[0].name)
}

// replace is procd starting the core again with the working profile while a new one is checked.
func (s *storm) replace(p *person) {
	did := false
	s.router.Edit(func(w *fake.World) {
		if i := w.Instances[p.instance]; i != nil && i.Running && i.Working != 0 && i.Loaded != i.Working {
			did = true
			i.Starts++
			i.Loaded = i.Working
		}
	})
	if did {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.now++
		p.reason, p.crashed = s.now, time.Now()
		for _, w := range s.ops {
			w.over = w.over || w.id == p.id
		}
		s.trace = append(s.trace, fmt.Sprintf("%9.3f REPLACED %s, %d", time.Since(s.begun).Seconds(), p.name, p.instance))
	}
}

// everyone is a request that concerns all engineers.
func (s *storm) everyone(d *life) {
	kind := s.pick("reload all", "reload all", "company rules", "company rules", "allow-list", "select", "look", "control")
	if kind != "reload all" {
		s.mu.Lock()
		for _, p := range s.people {
			s.now++
			p.reason = s.now
		}
		s.mu.Unlock()
	}
	v := s.rng.IntN(250)
	s.ask(d, 15*time.Minute, kind, func() {
		state := d.st.Get()
		var err error
		switch kind {
		case "reload all":
			_, err = d.e.ReloadAll("admin")
		case "company rules":
			_, err = d.e.SetCompanyRules("admin", state.Company.Rev, rule(fmt.Sprintf("c%d.example.com", v)))
		case "allow-list":
			_, err = d.e.SetOfficeAccess("admin", store.OfficeAccess{Rev: state.Access.Rev,
				Rules: []backend.AccessRule{{Address: fmt.Sprintf("192.0.2.%d", v+1), Protocol: "tcp", Port: 443}}})
		case "select":
			_, err = d.e.SelectControl(context.Background(), "admin", backend.Selection{Group: "Main", Node: fmt.Sprintf("node-%d", v%3+1)})
		case "control":
			what := v % 4
			s.router.Edit(func(w *fake.World) {
				i := w.Instances[numbering.ControlInstance]
				if i != nil && i.Working > 0 && what == 0 {
					i.Bad = i.Made + 1
				}
				if i != nil && what == 1 {
					i.Stiff = i.Made + 1
				}
			})
			_, err = d.e.SetControlProfile(context.Background(), "admin", newLink)
		case "look":
			for _, eng := range state.Engineers {
				d.e.Health(context.Background(), eng)
			}
			_, err = d.e.ControlGroups(context.Background())
		}
		s.say("%s: %v", kind, err)
	})
}

// check looks at what must always be true.
func (s *storm) check() {
	d := s.life()
	state := d.st.Get()
	s.mu.Lock()
	people, ready := slices.Collect(func(yield func(person) bool) {
		for _, p := range s.people {
			if !yield(*p) {
				return
			}
		}
	}), d.ready
	stuckAt := s.stuckAt
	var ops []watched
	for _, w := range s.ops {
		ops = append(ops, *w)
	}
	// a call that closes and has not returned excuses only itself, not one for the other position
	troubled := map[string]bool{}
	for _, c := range s.inflight {
		key, _, _ := strings.Cut(c, ",")
		troubled[key] = true
	}
	closing := func(p person) (hangs bool, trouble time.Time) {
		to := backend.PortalOnly
		if p.barred {
			to = backend.Blocked
		}
		return troubled[fmt.Sprint(closeCall, " ", p.instance, " ", to)], p.trouble[to]
	}
	s.mu.Unlock()
	stays := false
	s.router.Edit(func(w *fake.World) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if slices.Contains(w.Access, foreign) && time.Since(s.foreign) > calmBound {
			for _, n := range w.Nets {
				stays = stays || n.Open
			}
		}
	})
	if stays {
		s.wrong("the foreign list stays", "somebody is online with an allow-list that something outside put in %v ago", time.Since(s.foreign))
	}
	for _, p := range people {
		since := p.cutAt
		hangs, trouble := closing(p)
		if trouble.After(since) {
			since = trouble
		}
		if time.Since(p.outside) < outsideBound {
			continue
		}
		if p.cut && ready && !hangs && time.Since(since) > gateBound {
			open, portal := s.reach(p.id)
			if open {
				s.wrong("still open", "%s was stopped, suspended or deleted %v ago and is still online; closing could have worked for %v",
					p.name, time.Since(p.cutAt), time.Since(since))
			}
			if p.barred && portal {
				s.wrong("portal still open", "%s was suspended or deleted %v ago; closing could have worked for %v", p.name, time.Since(p.cutAt), time.Since(since))
			}
		}
	}
	s.router.Edit(func(w *fake.World) {
		for _, p := range people {
			eng := state.Engineers[p.id]
			since := p.crashed
			hangs, trouble := closing(p)
			for _, t := range []time.Time{trouble, d.at} {
				if t.After(since) {
					since = t
				}
			}
			if eng == nil || p.faulty || s.shared || hangs || time.Since(since) < crashBound || time.Since(p.outside) < outsideBound {
				continue
			}
			n, i := w.Nets[eng.Alloc.CIDR.String()], w.Instances[p.instance]
			if n != nil && i != nil && n.Open && (!i.Running || i.Checked != i.Starts) {
				s.wrong("open on a broken core", "%s is open since the core broke %v ago", p.name, time.Since(p.crashed))
			}
		}
	})
	for _, w := range ops {
		o := state.Ops[w.op]
		if w.over || o == nil || s.shared {
			continue
		}
		var p *person
		for i := range people {
			if people[i].id == w.id {
				p = &people[i]
			}
		}
		if p == nil || p.faulty {
			continue
		}
		text := fmt.Sprintf("%s of %s, who has no faults: %+v", o.Kind, p.name, o.Steps)
		if !stuckAt.IsZero() && time.Since(stuckAt) < calmBound { // nothing opens while the list cannot be set
			s.excused(w.op)
			continue
		}
		if w.excused {
			continue
		}
		if o.State == store.Running && ready {
			s.slowest = max(s.slowest, time.Since(w.at))
		}
		if o.State == store.Running && ready && time.Since(w.at) > cleanBound {
			s.wrong("delayed by others", "after %v: %s", time.Since(w.at), text)
		}
		if (o.State == store.Failed || o.State == store.Blocked) && !strings.Contains(text, "took over") && !strings.Contains(text, "no answer through instance") &&
			!strings.Contains(text, "instance 10 is not running") { // the control instance, after a boot or while it is changed
			s.wrong("failed because of others", "%s", text)
		}
	}
}

// settled says what is not as it should be when nothing goes wrong any more.
func (s *storm) settled() (left []string) {
	d := s.life()
	state := d.st.Get()
	no := func(format string, a ...any) { left = append(left, fmt.Sprintf(format, a...)) }
	for _, o := range state.Ops {
		if o.State == store.Running {
			no("%s still runs: %+v", o.Kind, o.Steps)
		}
	}
	s.router.Edit(func(w *fake.World) {
		for id, eng := range state.Engineers {
			if eng.State == store.SetupIncomplete || eng.State == store.Deleting { // they wait for a retry
				if n := w.Nets[eng.Alloc.CIDR.String()]; n != nil && (n.Open || n.Portal) {
					no("%s is %s, but open=%v portal=%v", eng.Name, eng.State, n.Open, n.Portal)
				}
				if i := w.Instances[eng.Alloc.Instance]; i != nil && i.Running {
					no("%s is %s, but the core runs", eng.Name, eng.State)
				}
				continue
			}
			net, inst, wifi := w.Nets[eng.Alloc.CIDR.String()], w.Instances[eng.Alloc.Instance], w.WiFi[id]
			if net == nil || inst == nil || wifi == nil {
				no("%s (%s) lacks a part: %v %v %v", eng.Name, eng.State, net, inst, wifi)
				continue
			}
			if wifi.Enabled && (wifi.Password != eng.WiFiPassword.Reveal() || eng.WiFiPending) {
				no("%s has another Wi-Fi password than stored, pending %v", eng.Name, eng.WiFiPending)
			}
			up := eng.State == store.Online
			if net.VLAN != eng.Alloc.VLAN {
				no("%s has VLAN %d, not %d", eng.Name, net.VLAN, eng.Alloc.VLAN)
			}
			if net.Portal != (eng.State != store.Suspended) {
				no("%s is %s, but portal=%v", eng.Name, eng.State, net.Portal)
			}
			if net.Open != up || inst.Running != up || wifi.Enabled != (eng.State != store.Suspended) || eng.Fault != "" && up {
				no("%s is %s, fault %q, but open=%v running=%v wifi=%v", eng.Name, eng.State, eng.Fault, net.Open, inst.Running, wifi.Enabled)
			}
			if from := inst.Links[inst.Working]; from != eng.Subscription.Reveal() || eng.Keeping != "" {
				no("%s has the profile of %q and the link %q", eng.Name, from, eng.Subscription.Reveal())
			}
			if up && (inst.Loaded != inst.Working || inst.Torn) {
				no("%s runs profile %d, and %d is the working one", eng.Name, inst.Loaded, inst.Working)
			}
			p, err := d.st.LoadRules(id)
			if err != nil {
				no("%v", err)
			}
			if up && (fmt.Sprint(inst.Rules.Personal) != fmt.Sprint(p.Rules) || fmt.Sprint(inst.Rules.Company) != fmt.Sprint(state.Company.Rules)) {
				no("%s runs rules %v, stored are %v and %v", eng.Name, inst.Rules, state.Company.Rules, p.Rules)
			}
		}
		if c := w.Instances[numbering.ControlInstance]; state.Profile.Subscription != "" && (!c.Running || c.Loaded != c.Working || c.Torn || state.Profile.Fault != "") {
			no("the control instance: fault %q, %+v", state.Profile.Fault, *c)
		}
		if c := w.Instances[numbering.ControlInstance]; state.Profile.Subscription == "" && state.Control != nil && !state.Control.Reserved && c != nil && c.Running {
			no("the control instance runs, and no profile of it was accepted")
		}
		if c := w.Instances[numbering.ControlInstance]; state.Profile.Subscription != "" && c.Links[c.Working] != state.Profile.Subscription.Reveal() {
			no("the control instance has the profile of %q", c.Links[c.Working])
		}
		if !d.e.AccessInForce() {
			no("the stored allow-list is not in force")
		}
		if fmt.Sprint(w.Access) != fmt.Sprint(state.Access.Rules) {
			no("the allow-list in force is %v, stored is %v", w.Access, state.Access.Rules)
		}
	})
	return left
}

// bury takes what a dead daemon left on the disk to a new one.
func (s *storm) bury(d *life) string {
	synctest.Wait() // whatever was being renamed is
	dir := filepath.Join(s.dir, strconv.Itoa(s.lives))
	if err := os.CopyFS(dir, os.DirFS(d.dir)); err != nil {
		s.t.Fatal(err)
	}
	s.say("KILLED")
	s.end(d)
	return dir
}

func (s *storm) end(d *life) {
	s.wg.Add(1)
	go func() { defer s.wg.Done(); d.e.Close(); d.st.Close() }()
}

func (s *storm) run() {
	defer func() {
		if os.Getenv("OC_STORM_TRACE") != "" {
			s.t.Logf("the slowest operation of an engineer without faults took %v", s.slowest)
			s.t.Logf("every event:\n%s", strings.Join(s.trace, "\n"))
		}
	}()
	s.shared = s.rng.IntN(4) == 0
	if s.shared {
		s.disk = s.rng.IntN(2) == 0
	}
	repair := func() {}
	s.router.AddControl()
	stopLooking := make(chan struct{})
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		for {
			select {
			case <-time.After(time.Second):
				if s.life() != nil {
					s.check()
				}
			case <-stopLooking:
				return
			}
		}
	}()
	boot := 1
	s.start(filepath.Join(s.dir, "first"), "boot-1")
	again := func() {
		repair()
		dir := s.bury(s.d)
		if s.rng.IntN(3) == 0 {
			boot++
			s.say("REBOOT")
			set := s.d.st.Get().Profile.Subscription != ""
			s.router.Edit(func(w *fake.World) {
				w.Nets, w.Access = nil, nil
				for n, i := range w.Instances {
					i.Running = n == numbering.ControlInstance && !set // the daemon starts it
				}
			})
		}
		s.start(dir, fmt.Sprintf("boot-%d", boot))
	}
	for range 30 + s.rng.IntN(30) {
		pause := time.Duration(s.rng.IntN(30000)) * time.Millisecond
		if s.rng.IntN(3) == 0 { // one right after the other
			pause = time.Duration(s.rng.IntN(1500)) * time.Millisecond
		}
		select {
		case <-time.After(pause):
		case <-s.d.dead:
		}
		if isDead(s.d) {
			again()
			continue
		}
		if s.rng.IntN(15) == 0 {
			s.mu.Lock()
			if s.d.kill == 0 {
				s.d.kill = 1 + s.rng.IntN(60)
			}
			s.mu.Unlock()
		}
		if s.rng.IntN(10) == 0 {
			s.crash()
		}
		if s.rng.IntN(8) == 0 {
			s.outside()
		}
		s.request()
		switch {
		case !s.disk:
		case s.rng.IntN(3) == 0:
			s.say("the disk works")
			repair()
			repair = func() {}
		case s.rng.IntN(6) == 0:
			repair()
			s.say("the disk is full")
			synctest.Wait() // nothing is being written
			_ = os.Remove(filepath.Join(s.d.dir, "state", "state.json.tmp"))
			repair = sync.OnceFunc(breakDisk(s.t, s.d.dir))
		}
	}
	repair()
	// no more faults and no more kills
	s.mu.Lock()
	s.d.kill = 0
	s.mu.Unlock()
	close(s.healed)
	s.say("HEALED")
	for isDead(s.d) {
		again()
		s.mu.Lock()
		s.d.kill = 0
		s.mu.Unlock()
	}
	for end := time.Now().Add(calmBound); ; time.Sleep(time.Second) {
		left := s.settled()
		if len(left) == 0 {
			break
		}
		if time.Now().After(end) {
			s.wrong("not settled", "%v after the last fault: %s", calmBound, strings.Join(left, "; "))
			break
		}
	}
	time.Sleep(2 * time.Minute) // and it stays so
	if left := s.settled(); len(left) > 0 {
		s.wrong("unsettled again", "%s", strings.Join(left, "; "))
	}
	close(stopLooking)
	s.end(s.d)
	s.wg.Wait()
	synctest.Wait()
	if left := bubble(); len(left) > 1 {
		s.wrong("goroutines left", "%s", strings.Join(left[1:], "\n\n"))
	}
}

// bubble is the stack of every goroutine of this storm, this one first.
func bubble() (out []string) {
	buf := make([]byte, 1<<22)
	n := runtime.Stack(buf, true)
	for n == len(buf) { // it was cut; each seed that waits its turn is in it too
		buf = make([]byte, 2*len(buf))
		n = runtime.Stack(buf, true)
	}
	os.Stderr.WriteString(fmt.Sprintf("DUMP %d\n", n))
	all := strings.Split(string(buf[:n]), "\n\n")
	_, mine, _ := strings.Cut(strings.SplitN(all[0], "\n", 2)[0], "synctest bubble ")
	mine, _, _ = strings.Cut(mine, "]")
	for _, g := range all {
		head, _, _ := bytes.Cut([]byte(g), []byte("\n"))
		if strings.Contains(g, "synctest.Run(") || strings.Contains(g, "testingSynctestTest(") && !strings.Contains(g, ".(*storm).run(") {
			continue // the harness
		}
		if strings.Contains(string(head), "synctest bubble "+mine+"]") || strings.Contains(string(head), "synctest bubble "+mine+",") {
			out = append(out, g)
		}
	}
	return out
}
