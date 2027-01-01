// Package fake is a pretend router for tests and for oc-officed-fake. It follows the
// contract of package backend strictly and complains about what a real router would not
// survive: two engineers on one VLAN, or opening a network whose core is down.
//
// With a file the world outlives the process, like a router's state outlives the daemon.
// Editing "fail" in that file makes a call fail: {"Gate.Close": "message"}.
package fake

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"sort"
	"sync"

	"github.com/txehq/OpenClash/office/internal/backend"
	"github.com/txehq/OpenClash/office/internal/numbering"
	"github.com/txehq/OpenClash/office/internal/rules"
	"github.com/txehq/OpenClash/office/internal/secret"
)

type Instance struct {
	Alloc   numbering.Alloc   `json:"alloc"`
	Running bool              `json:"running"`
	Starts  int               `json:"starts"`  // how often the core was started
	Checked int               `json:"checked"` // the start whose exit was last found good
	Made    int               `json:"made"`    // how many profiles were prepared
	New     int               `json:"new"`     // the one prepared last; 0 is none
	Working int               `json:"working"` // the one that was kept; 0 is none
	Loaded  int               `json:"loaded"`  // the one the running core has loaded
	Bad     int               `json:"bad"`     // one with which no exit works
	Stiff   int               `json:"stiff"`   // one that the core takes only with a restart; -1 is every one
	Good    int               `json:"good"`    // the one whose exit was last found good
	Same    bool              `json:"same"`    // the link gives the working profile again
	Torn    bool              `json:"torn"`    // a Load was cut off: what is loaded is not known
	Links   map[int]string    `json:"links"`   // where each profile came from
	Rules   rules.Set         `json:"rules"`
	Now     map[string]string `json:"now"`
	Nodes   []string          `json:"nodes"` // nodes of its one group, "Main"
}

type Net struct {
	VLAN    int  `json:"vlan"`
	Devices int  `json:"devices"`
	Open    bool `json:"open"`   // everything an engineer may have
	Portal  bool `json:"portal"` // the portal; open includes it
}

type WiFiUser struct {
	VLAN     int    `json:"vlan"`
	Enabled  bool   `json:"enabled"`
	Password string `json:"password"` // the one that works, or worked last
}

type World struct {
	Instances map[int]*Instance    `json:"instances"`
	Nets      map[string]*Net      `json:"nets"` // by CIDR
	WiFi      map[string]*WiFiUser `json:"wifi"` // by engineer id
	Access    []backend.AccessRule `json:"access"`
	Fail      map[string]string    `json:"fail"`
	Calls     []string             `json:"-"`
}

// Router implements every interface of package backend.
type Router struct {
	*shared

	// Around, when set, makes the call: land applies it to the world with the context it is
	// given. So a test decides when a call takes effect, whether it obeys its context, and
	// what it returns.
	Around func(ctx context.Context, call string, instance int, land func(context.Context) error) error

	// Before is called at the start of every call, outside the lock. Tests use it to wait,
	// to count, and to return an error of their own.
	Before func(ctx context.Context, call string, instance int) error
}

// shared is the router itself, which outlives the daemon.
type shared struct {
	mu    sync.Mutex
	file  string
	world World
}

// Again is the same router for another daemon, with hooks of its own.
func (r *Router) Again() *Router { return &Router{shared: r.shared} }

// New makes an empty router, or reads it from file when that exists. file may be empty.
func New(file string) *Router {
	r := &Router{shared: &shared{file: file}}
	r.load()
	return r
}

// Backends is the router as the daemon's full set of parts.
func (r *Router) Backends() backend.Set {
	return backend.Set{Instances: instances{r}, Gate: gate{r}, Network: network{r}, WiFi: wifi{r},
		Profiles: profiles{r}, Rules: ruler{r}, Follow: follow{r}}
}

func (r *shared) load() {
	calls := r.world.Calls
	if r.file != "" {
		if b, err := os.ReadFile(r.file); err == nil {
			r.world = World{}
			if err := json.Unmarshal(b, &r.world); err != nil {
				panic("fake router file: " + err.Error())
			}
		}
	}
	r.world.Calls = calls
	w := &r.world
	if w.Instances == nil {
		w.Instances = map[int]*Instance{}
	}
	if w.Nets == nil {
		w.Nets = map[string]*Net{}
	}
	if w.WiFi == nil {
		w.WiFi = map[string]*WiFiUser{}
	}
	if w.Fail == nil {
		w.Fail = map[string]string{}
	}
}

// Detach ends the use of the file. A call that the daemon no longer waits for changes only the
// memory of this router afterwards.
func (r *shared) Detach() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.file = ""
}

// Edit reads or changes the world.
func (r *shared) Edit(fn func(*World)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.load()
	fn(&r.world)
	r.save()
}

func (r *shared) save() {
	if r.file == "" {
		return
	}
	b, err := json.MarshalIndent(r.world, "", " ")
	if err == nil {
		if err = os.WriteFile(r.file+".tmp", b, 0o600); err == nil {
			err = os.Rename(r.file+".tmp", r.file)
		}
	}
	if err != nil {
		panic("fake router file: " + err.Error())
	}
}

func (r *Router) call(ctx context.Context, name string, instance int, fn func(*World) error) error {
	if r.Before != nil {
		if err := r.Before(ctx, name, instance); err != nil {
			return err
		}
	}
	land := func(ctx context.Context) error { return r.land(ctx, name, instance, fn) }
	if r.Around != nil {
		return r.Around(ctx, name, instance, land)
	}
	return land(ctx)
}

func (r *Router) land(ctx context.Context, name string, instance int, fn func(*World) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	var err error
	r.Edit(func(w *World) {
		w.Calls = append(w.Calls, fmt.Sprintf("%s %d", name, instance))
		if m, ok := w.Fail[name]; ok {
			err = &backend.Error{Message: m}
			return
		}
		err = fn(w)
	})
	return err
}

func bad(format string, a ...any) error { return &backend.Error{Message: fmt.Sprintf(format, a...)} }

func (w *World) instance(a numbering.Alloc) (*Instance, error) {
	i, ok := w.Instances[a.Instance]
	if !ok {
		return nil, bad("instance %d does not exist", a.Instance)
	}
	return i, nil
}

func (w *World) running(a numbering.Alloc) (*Instance, error) {
	i, err := w.instance(a)
	if err == nil && !i.Running {
		err = bad("instance %d is not running", a.Instance)
	}
	return i, err
}

type instances struct{ *Router }

func (f instances) Ensure(ctx context.Context, a numbering.Alloc) error {
	return f.call(ctx, "Instances.Ensure", a.Instance, func(w *World) error {
		for n, o := range w.Instances {
			if n != a.Instance && (o.Alloc.FakeIP == a.FakeIP || o.Alloc.Ports == a.Ports || o.Alloc.Mark == a.Mark) {
				return bad("instance %d has the numbers of instance %d", a.Instance, n)
			}
		}
		i, ok := w.Instances[a.Instance]
		if !ok {
			i = &Instance{Nodes: []string{"node-1", "node-2"}, Now: map[string]string{"Main": "node-1"}}
			w.Instances[a.Instance] = i
		}
		i.Alloc = a
		return nil
	})
}

func (f instances) Start(ctx context.Context, a numbering.Alloc) error {
	return f.call(ctx, "Instances.Start", a.Instance, func(w *World) error {
		i, err := w.instance(a)
		if err != nil {
			return err
		}
		if i.Running && i.Loaded == i.Working && !i.Torn {
			return nil
		}
		return w.restart(a, backend.Working)
	})
}

// profile is the number of a version.
func (w *World) profile(a numbering.Alloc, v backend.Version) (int, error) {
	i, err := w.instance(a)
	if err != nil {
		return 0, err
	}
	n := i.Working
	if v == backend.New {
		n = i.New
	}
	if n == 0 {
		return 0, bad("instance %d has no %s profile", a.Instance, v)
	}
	return n, nil
}

func (w *World) restart(a numbering.Alloc, v backend.Version) error {
	n, err := w.profile(a, v)
	if err != nil {
		return err
	}
	if net := w.Nets[a.CIDR.String()]; net != nil && net.Open {
		return bad("instance %d is restarted while its network is open", a.Instance)
	}
	i := w.Instances[a.Instance]
	i.Running, i.Loaded, i.Torn = true, n, false
	i.Starts++
	return nil
}

func (f instances) Restart(ctx context.Context, a numbering.Alloc, v backend.Version) error {
	return f.call(ctx, "Instances.Restart", a.Instance, func(w *World) error { return w.restart(a, v) })
}

func (f instances) Load(ctx context.Context, a numbering.Alloc, v backend.Version, s rules.Set) error {
	return f.call(ctx, "Instances.Load", a.Instance, func(w *World) error {
		i, err := w.running(a)
		if err != nil {
			return err
		}
		n, err := w.profile(a, v)
		if err != nil {
			return err
		}
		if i.Stiff == -1 || n == i.Stiff || i.Loaded == i.Stiff {
			return backend.ErrRestart
		}
		i.Loaded, i.Rules, i.Torn = n, s, false
		return nil
	})
}

func (f instances) Stop(ctx context.Context, a numbering.Alloc) error {
	return f.call(ctx, "Instances.Stop", a.Instance, func(w *World) error {
		if i, ok := w.Instances[a.Instance]; ok {
			i.Running = false
		}
		return nil
	})
}

func (f instances) Healthy(ctx context.Context, a numbering.Alloc) error {
	return f.call(ctx, "Instances.Healthy", a.Instance, func(w *World) error {
		_, err := w.running(a)
		return err
	})
}

func (f instances) Inspect(ctx context.Context, a numbering.Alloc) (out backend.Running, err error) {
	err = f.call(ctx, "Instances.Inspect", a.Instance, func(w *World) error {
		if i, ok := w.Instances[a.Instance]; ok && i.Running {
			out = backend.Running{Process: fmt.Sprintf("start %d", i.Starts), Config: fmt.Sprintf("profile %d, %v", i.Loaded, i.Alloc)}
			if i.Torn {
				out.Config = ""
			}
		}
		return nil
	})
	return out, err
}

func (f instances) Remove(ctx context.Context, a numbering.Alloc) error {
	return f.call(ctx, "Instances.Remove", a.Instance, func(w *World) error {
		delete(w.Instances, a.Instance)
		return nil
	})
}

type gate struct{ *Router }

type accessKey struct{}
type listKey struct{}

// ListOf is the list of a call of SetOfficeAccess, like AccessOf.
func ListOf(ctx context.Context) []backend.AccessRule {
	list, _ := ctx.Value(listKey{}).([]backend.AccessRule)
	return list
}

// AccessOf says what a call of Gate.Set is for; ctx is the one that Around or Before got.
func AccessOf(ctx context.Context) backend.Access {
	access, _ := ctx.Value(accessKey{}).(backend.Access)
	return access
}

func (f gate) Set(ctx context.Context, a numbering.Alloc, access backend.Access, current func() bool) error {
	name, open := "Gate.Close", access == backend.Open
	if open {
		name = "Gate.Open"
	}
	ctx = context.WithValue(ctx, accessKey{}, access)
	return f.call(ctx, name, a.Instance, func(w *World) error {
		if !current() {
			return backend.ErrStale
		}
		n, ok := w.Nets[a.CIDR.String()]
		if open {
			if !ok {
				return bad("network %s does not exist", a.CIDR)
			}
			if _, err := w.running(a); err != nil {
				return err
			}
		}
		if ok {
			n.Open, n.Portal = open, access >= backend.PortalOnly
		}
		return nil
	})
}

func (f gate) State(ctx context.Context, a numbering.Alloc) (access backend.Access, err error) {
	err = f.call(ctx, "Gate.State", a.Instance, func(w *World) error {
		switch n := w.Nets[a.CIDR.String()]; {
		case n != nil && n.Open:
			access = backend.Open
		case n != nil && n.Portal:
			access = backend.PortalOnly
		}
		return nil
	})
	return access, err
}

type network struct{ *Router }

func (f network) Ensure(ctx context.Context, a numbering.Alloc) error {
	return f.call(ctx, "Network.Ensure", a.Instance, func(w *World) error {
		for c, n := range w.Nets {
			if c != a.CIDR.String() && n.VLAN == a.VLAN {
				return bad("VLAN %d already belongs to %s", a.VLAN, c)
			}
		}
		if n, ok := w.Nets[a.CIDR.String()]; ok {
			n.VLAN = a.VLAN
		} else {
			w.Nets[a.CIDR.String()] = &Net{VLAN: a.VLAN}
		}
		return nil
	})
}

func (f network) Inspect(ctx context.Context, a numbering.Alloc) (complete bool, err error) {
	err = f.call(ctx, "Network.Inspect", a.Instance, func(w *World) error {
		n, ok := w.Nets[a.CIDR.String()]
		complete = ok && n.VLAN == a.VLAN
		return nil
	})
	return complete, err
}

func (f network) Devices(ctx context.Context, a numbering.Alloc) (n int, err error) {
	err = f.call(ctx, "Network.Devices", a.Instance, func(w *World) error {
		net := w.Nets[a.CIDR.String()]
		if net == nil {
			return bad("network %s does not exist", a.CIDR)
		}
		n = net.Devices
		return nil
	})
	return n, err
}

func (f network) Remove(ctx context.Context, a numbering.Alloc) error {
	return f.call(ctx, "Network.Remove", a.Instance, func(w *World) error {
		delete(w.Nets, a.CIDR.String())
		return nil
	})
}

func (f network) SetOfficeAccess(ctx context.Context, list []backend.AccessRule) error {
	ctx = context.WithValue(ctx, listKey{}, list)
	return f.call(ctx, "Network.SetOfficeAccess", 0, func(w *World) error {
		w.Access = slices.Clone(list)
		return nil
	})
}

type wifi struct{ *Router }

func (f wifi) set(ctx context.Context, call string, u backend.WiFiUser, on bool) error {
	return f.call(ctx, call, u.VLAN, func(w *World) error {
		for id, o := range w.WiFi {
			if id != u.ID && o.VLAN == u.VLAN {
				return bad("two Wi-Fi passwords lead to VLAN %d", u.VLAN)
			}
		}
		if on && u.Password == "" {
			return bad("the Wi-Fi password is empty")
		}
		w.WiFi[u.ID] = &WiFiUser{VLAN: u.VLAN, Enabled: on, Password: u.Password.Reveal()}
		return nil
	})
}

func (f wifi) Ensure(ctx context.Context, u backend.WiFiUser) error {
	return f.set(ctx, "WiFi.Ensure", u, true)
}

func (f wifi) Disable(ctx context.Context, u backend.WiFiUser) error {
	return f.set(ctx, "WiFi.Disable", u, false)
}

func (f wifi) Delete(ctx context.Context, u backend.WiFiUser) error {
	return f.call(ctx, "WiFi.Delete", u.VLAN, func(w *World) error {
		delete(w.WiFi, u.ID)
		return nil
	})
}

type profiles struct{ *Router }

func (f profiles) Prepare(ctx context.Context, a numbering.Alloc, link secret.Text) error {
	return f.call(ctx, "Profiles.Prepare", a.Instance, func(w *World) error {
		i, err := w.instance(a)
		if err != nil {
			return err
		}
		if link == "" {
			return bad("there is no subscription link")
		}
		if i.Same {
			i.New = i.Working
			return nil
		}
		i.Made++
		i.New = i.Made
		if i.Links == nil {
			i.Links = map[int]string{}
		}
		i.Links[i.New] = link.Reveal()
		return nil
	})
}

func (f profiles) Keep(ctx context.Context, a numbering.Alloc) error {
	return f.call(ctx, "Profiles.Keep", a.Instance, func(w *World) error {
		n, err := w.profile(a, backend.New)
		if err == nil {
			w.Instances[a.Instance].Working = n
		}
		return err
	})
}

func (f profiles) ExitIP(ctx context.Context, a numbering.Alloc) (string, error) {
	return fmt.Sprintf("203.0.113.%d", a.Slot), f.call(ctx, "Profiles.ExitIP", a.Instance, func(w *World) error {
		i, err := w.running(a)
		if err == nil && i.Loaded == i.Bad {
			err = bad("no answer through instance %d", a.Instance)
		}
		if err == nil {
			i.Checked, i.Good = i.Starts, i.Loaded
		}
		return err
	})
}

type ruler struct{ *Router }

func (f ruler) Apply(ctx context.Context, a numbering.Alloc, s rules.Set) error {
	return f.call(ctx, "Rules.Apply", a.Instance, func(w *World) error {
		i, err := w.running(a)
		if err == nil {
			i.Rules = s
		}
		return err
	})
}

func (f ruler) InForce(ctx context.Context, a numbering.Alloc, s rules.Set) (same bool, err error) {
	err = f.call(ctx, "Rules.InForce", a.Instance, func(w *World) error {
		i, err := w.running(a)
		// as text: a list read from the file may be nil where the other is empty
		same = err == nil && fmt.Sprint(i.Rules) == fmt.Sprint(s)
		return err
	})
	return same, err
}

func (f ruler) ProfileTarget(ctx context.Context, a numbering.Alloc, _ string) (string, error) {
	return rules.Proxy, f.call(ctx, "Rules.ProfileTarget", a.Instance, func(w *World) error {
		_, err := w.running(a)
		return err
	})
}

type follow struct{ *Router }

func (f follow) Groups(ctx context.Context, a numbering.Alloc) ([]backend.Group, error) {
	out := []backend.Group{}
	err := f.call(ctx, "Follow.Groups", a.Instance, func(w *World) error {
		i, err := w.running(a)
		if err != nil {
			return err
		}
		for g, n := range i.Now {
			out = append(out, backend.Group{Name: g, Now: n, Options: slices.Clone(i.Nodes)})
		}
		sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
		return nil
	})
	return out, err
}

func (f follow) Select(ctx context.Context, a numbering.Alloc, s backend.Selection) error {
	return f.call(ctx, "Follow.Select", a.Instance, func(w *World) error {
		i, err := w.running(a)
		if err != nil {
			return err
		}
		if _, ok := i.Now[s.Group]; !ok || !slices.Contains(i.Nodes, s.Node) {
			return bad("the control instance has no such group or node")
		}
		i.Now[s.Group] = s.Node
		return nil
	})
}

func (f follow) Copy(ctx context.Context, from, to numbering.Alloc) ([]string, error) {
	var missing []string
	err := f.call(ctx, "Follow.Copy", to.Instance, func(w *World) error {
		src, err := w.running(from)
		if err != nil {
			return err
		}
		dst, err := w.running(to)
		if err != nil {
			return err
		}
		for g, n := range src.Now {
			if _, ok := dst.Now[g]; ok && slices.Contains(dst.Nodes, n) {
				dst.Now[g] = n
			} else {
				missing = append(missing, g)
			}
		}
		sort.Strings(missing)
		return nil
	})
	return missing, err
}

// AddControl makes the control instance, running, if there is none, for whoever needs its groups
// without setting it up.
func (r *Router) AddControl() {
	r.Edit(func(w *World) {
		if w.Instances[numbering.ControlInstance] == nil {
			w.Instances[numbering.ControlInstance] = &Instance{Running: true, Made: 1, New: 1, Working: 1, Loaded: 1,
				Nodes: []string{"node-1", "node-2", "node-3"}, Now: map[string]string{"Main": "node-2"}}
		}
	})
}
