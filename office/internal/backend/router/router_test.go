//go:build linux

package router

import (
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/txehq/OpenClash/office/internal/backend"
	"github.com/txehq/OpenClash/office/internal/numbering"
)

var one = numbering.Alloc{Slot: 1, Instance: 11, VLAN: 401, CIDR: netip.MustParsePrefix("10.40.1.0/24"), Gateway: netip.MustParseAddr("10.40.1.1"),
	Iface: "oceng1", Mark: 0x4001, Table: 0x4001, Ports: numbering.Ports{HTTP: 20010, Redir: 20012, DNS: 20014, TProxy: 20015}, FakeIP: netip.MustParsePrefix("198.19.8.0/21")}

// kernel stands in for the sets of the gate and for the connections.
type kernel struct {
	sync.Mutex
	sets    map[string]map[string]bool
	gone    bool
	flows   []flow
	writing func()
}

func (k *kernel) gate(p Portal) *Gate {
	return &Gate{
		write: func(add, del []element) error {
			if k.writing != nil {
				k.writing()
			}
			k.Lock()
			defer k.Unlock()
			if k.gone {
				return syscall.ENOENT
			}
			for _, e := range add {
				k.sets[e.set][e.iface] = true
			}
			for _, e := range del {
				delete(k.sets[e.set], e.iface)
			}
			return nil
		},
		read: func(set string) (map[string]bool, error) {
			k.Lock()
			defer k.Unlock()
			if k.gone {
				return nil, syscall.ENOENT
			}
			out := map[string]bool{}
			for i := range k.sets[set] {
				out[i] = true
			}
			return out, nil
		},
		end: func(_ context.Context, how func(flow) ending) error {
			k.flows = slices.DeleteFunc(k.flows, func(f flow) bool { return how(f) != keep })
			return nil
		},
		ports: func() Portal { return p },
	}
}

func newKernel() *kernel {
	return &kernel{sets: map[string]map[string]bool{"open": {}, "portal": {}, "gateways": {"oceng1": true, "oceng2": true}}}
}

func always() bool { return true }

func TestGateStates(t *testing.T) {
	k := newKernel()
	g := k.gate(Portal{})
	ctx := context.Background()
	for _, to := range []backend.Access{backend.Open, backend.PortalOnly, backend.Blocked, backend.PortalOnly, backend.Open, backend.Blocked} {
		if err := g.Set(ctx, one, to, always); err != nil {
			t.Fatalf("%v: %v", to, err)
		}
		if s, err := g.State(ctx, one); s != to || err != nil {
			t.Errorf("%v: state %v, %v", to, s, err)
		}
	}
	for _, to := range []backend.Access{backend.Open, backend.PortalOnly, backend.Blocked} {
		if err := g.Set(ctx, one, to, func() bool { return false }); !errors.Is(err, backend.ErrStale) {
			t.Errorf("%v, no longer wanted: %v", to, err)
		}
	}
	if len(k.sets["open"])+len(k.sets["portal"]) != 0 {
		t.Errorf("a stale call changed something: %v", k.sets)
	}
}

// A network, or the whole table, that does not exist is blocked: to close it works, to open it does not.
func TestGateWithoutNetwork(t *testing.T) {
	three := one
	three.Iface = "oceng3"
	for _, gone := range []bool{false, true} {
		k := newKernel()
		k.gone = gone
		g := k.gate(Portal{})
		for _, to := range []backend.Access{backend.Open, backend.PortalOnly, backend.Blocked} {
			if err := g.Set(context.Background(), three, to, always); (err != nil) != (to == backend.Open) {
				t.Errorf("table gone %v, %v: %v", gone, to, err)
			}
			if s, err := g.State(context.Background(), three); s != backend.Blocked || err != nil {
				t.Errorf("table gone %v, after %v: %v %v", gone, to, s, err)
			}
		}
		if len(k.sets["open"])+len(k.sets["portal"]) != 0 {
			t.Errorf("elements were left: %v", k.sets)
		}
	}
}

// Going down ends the connections of this engineer that are no longer allowed, and no others.
func TestGateEndsConnections(t *testing.T) {
	gw, web := one.Gateway, netip.MustParseAddr("192.0.2.9")
	page := flow{src: netip.MustParseAddr("10.40.1.50"), dst: gw, to: gw, proto: 6, dstPort: 443, port: 19443}
	core := flow{src: netip.MustParseAddr("10.40.1.50"), dst: web, to: gw, proto: 6, dstPort: 443, port: 20012}
	udp := flow{src: netip.MustParseAddr("10.40.1.50"), dst: web, to: web, proto: 17, dstPort: 19443, port: 19443}
	name := flow{src: netip.MustParseAddr("10.40.1.50"), dst: web, to: gw, proto: 17, dstPort: 53, port: 19053}
	lease := flow{src: netip.MustParseAddr("10.40.1.50"), dst: gw, to: gw, proto: 17, dstPort: 67, port: 67}
	other := flow{src: netip.MustParseAddr("10.40.2.50"), dst: web, to: web, proto: 6, dstPort: 443, port: 20022}
	all := []flow{page, core, udp, name, lease, other}
	on := Portal{Enabled: true, Port: 19443, HTTPPort: 19080, DNS: 19053}
	for _, c := range []struct {
		to   backend.Access
		p    Portal
		want []flow
	}{
		{backend.Open, on, all}, {backend.PortalOnly, on, []flow{page, name, other}}, {backend.Blocked, on, []flow{other}},
		{backend.PortalOnly, Portal{Port: 19443, HTTPPort: 19080}, []flow{other}},
	} {
		k := newKernel()
		k.flows = slices.Clone(all)
		if err := k.gate(c.p).Set(context.Background(), one, c.to, always); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(k.flows, c.want) {
			t.Errorf("%v, portal on %v: %v are left", c.to, c.p.Enabled, k.flows)
		}
	}
}

// A kernel in which connections come back, with the same id as the real one often gives them.
func TestSweep(t *testing.T) {
	src := netip.MustParseAddr("10.40.1.50")
	named := func(s string) flow { return flow{src: src, tuple: []byte(s), id: []byte("1")} }
	for _, c := range []struct {
		what         string
		to           ending
		back         int // how often it is there again
		busy         int // how often the kernel cannot delete it
		asked, lists int // wanted
		fails        bool
	}{
		{"nothing to do", keep, 0, 0, 0, 1, false},
		{"back at once", once, 1000, 0, 1, 1, false},
		{"busy, then back", once, 1000, 3, 4, 4, false},
		{"always busy", once, 1000, 1000, 20, 21, true},
		{"back though refused", gone, 2, 0, 3, 4, false},
		{"back for ever though refused", gone, 1000, 0, 20, 21, true},
	} {
		there, asked, lists := true, 0, 0
		err := sweep(context.Background(), func(f flow) ending {
			if string(f.tuple) == "a" {
				return c.to
			}
			return keep
		}, func(each func(flow)) error {
			lists++
			each(named("a"))
			each(flow{}) // the kernel was interrupted, and begins anew
			if there {
				each(named("a"))
			}
			each(named("b"))
			return nil
		}, func(f flow) error {
			if asked++; string(f.tuple) != "a" {
				t.Errorf("%s: %s was deleted", c.what, f.tuple)
			}
			if asked <= c.busy {
				return syscall.EBUSY
			}
			there = asked-c.busy <= c.back
			return nil
		})
		if (err != nil) != c.fails || asked != c.asked || lists != c.lists {
			t.Errorf("%s: %v, deleted %d times, listed %d times", c.what, err, asked, lists)
		}
	}
	refused := errors.New("no")
	if err := sweep(context.Background(), func(flow) ending { return once }, func(each func(flow)) error { each(named("a")); return nil },
		func(flow) error { return refused }); !errors.Is(err, refused) {
		t.Error(err)
	}
}

// An opening that was decided before a closing never comes after it.
func TestGateOrder(t *testing.T) {
	k := newKernel()
	g := k.gate(Portal{})
	var epoch struct {
		sync.Mutex
		n int
	}
	now := func() int { epoch.Lock(); defer epoch.Unlock(); return epoch.n }
	for range 300 {
		mine := now()
		var w sync.WaitGroup
		w.Add(1)
		go func() {
			defer w.Done()
			_ = g.Set(context.Background(), one, backend.Open, func() bool { return now() == mine })
		}()
		epoch.Lock()
		epoch.n++
		epoch.Unlock()
		if err := g.Set(context.Background(), one, backend.Blocked, always); err != nil {
			t.Fatal(err)
		}
		w.Wait()
		if s, _ := g.State(context.Background(), one); s != backend.Blocked {
			t.Fatal("an older opening came after the closing")
		}
	}
}

// An opening whose questions to the kernel hang, before or after the change, holds up no suspend.
func TestGateWhileAQuestionHangs(t *testing.T) {
	for _, set := range []string{"gateways", "open"} {
		k := newKernel()
		g := k.gate(Portal{})
		hangs, resume, left := make(chan struct{}), make(chan struct{}), make(chan error)
		read := g.read
		var once sync.Once
		g.read = func(s string) (map[string]bool, error) {
			first := false
			if s == set {
				once.Do(func() { first = true })
			}
			if first {
				close(hangs)
				<-resume
			}
			return read(s)
		}
		var suspended atomic.Bool
		go func() {
			left <- g.Set(context.Background(), one, backend.Open, func() bool { return !suspended.Load() })
		}()
		<-hangs
		suspended.Store(true)
		done := make(chan error)
		go func() { done <- g.Set(context.Background(), one, backend.Blocked, always) }()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(2 * time.Second):
			t.Errorf("the suspend waits for an opening that reads %q", set)
		}
		close(resume)
		if err := <-left; !errors.Is(err, backend.ErrStale) {
			t.Errorf("the older opening says %v", err)
		}
		if s, _ := g.State(context.Background(), one); s != backend.Blocked {
			t.Errorf("%v after the suspend", s)
		}
	}
}

func TestOvertaken(t *testing.T) {
	for rule, want := range map[string]bool{
		`{"priority":0,"src":"all","table":"local"}`:                                                     false,
		`{"priority":400,"src":"all","fwmark":"0x162","table":"354"}`:                                    false,
		`{"priority":400,"src":"all","fwmark":"0x4001","table":"7"}`:                                     true,
		`{"priority":400,"src":"all","fwmark":"0x0","fwmask":"0xff","table":"7"}`:                        true,
		`{"priority":100,"src":"all","table":"7"}`:                                                       true,
		`{"priority":100,"not":null,"src":"all","fwmark":"0xca6c","table":"51820"}`:                      true,
		`{"priority":100,"src":"10.0.0.0","srclen":8,"table":"7"}`:                                       true,
		`{"priority":100,"src":"192.0.2.0","srclen":24,"table":"7"}`:                                     false,
		`{"priority":100,"src":"192.0.2.7","table":"7"}`:                                                 false,
		`{"priority":100,"src":"all","iif":"br-lan","table":"7"}`:                                        false,
		`{"priority":100,"src":"all","dst":"198.51.100.0","dstlen":24,"table":"7"}`:                      false,
		`{"priority":401,"src":"all","iif":"oceng1","fwmark":"0x4001","table":"16385"}`:                  true,
		`{"priority":401,"src":"all","iif":"oceng1","fwmark":"0x4001","table":"16385","protocol":"204"}`: false,
		`{"priority":401,"src":"all","iif":"oceng1","fwmark":"0x4001","table":"7","protocol":"204"}`:     true,
		`{"priority":399,"src":"all","table":"7","protocol":"204"}`:                                      true,
		`{"priority":401,"src":"all","table":"7"}`:                                                       true,
		`{"priority":402,"src":"all","table":"7"}`:                                                       true,
		`{"priority":403,"src":"all","table":"7"}`:                                                       true,
		`{"priority":403,"src":"all","iif":"oceng2","action":"prohibit","protocol":"204"}`:               false,
		`{"priority":404,"src":"all","dst":"10.40.1.0","dstlen":24,"iif":"lo","protocol":"204"}`:         false,
		`{"priority":32766,"src":"all","table":"main"}`:                                                  false,
	} {
		var raw map[string]any
		if err := json.Unmarshal([]byte(rule), &raw); err != nil {
			t.Fatal(err)
		}
		if why := overtakes([]map[string]any{raw}, one, oneNumbers); (why != "") != want {
			t.Errorf("%s: %q", rule, why)
		}
	}
}

// A stop whose work hangs, here the end of the connections, holds up no suspend.
func TestGateWhileAnotherHangs(t *testing.T) {
	k := newKernel()
	g := k.gate(Portal{})
	ctx, cancel := context.WithCancel(context.Background())
	hangs, left := make(chan struct{}), make(chan error)
	end := g.end
	var once sync.Once
	g.end = func(c context.Context, how func(flow) ending) error {
		first := false
		once.Do(func() { first = true })
		if first {
			close(hangs)
			<-c.Done()
			return c.Err()
		}
		return end(c, how)
	}
	if err := g.Set(ctx, one, backend.Open, always); err != nil {
		t.Fatal(err)
	}
	go func() { left <- g.Set(ctx, one, backend.PortalOnly, always) }()
	<-hangs
	done := make(chan error)
	go func() { done <- g.Set(context.Background(), one, backend.Blocked, always) }()
	select {
	case err := <-done:
		if s, _ := g.State(context.Background(), one); err != nil || s != backend.Blocked {
			t.Errorf("%v %v", s, err)
		}
	case <-time.After(5 * time.Second):
		t.Error("the suspend waits for the stop that hangs")
	}
	cancel()
	<-left
}

func TestTableWithoutPortal(t *testing.T) {
	on := script(0x4000, Portal{Enabled: true, Port: 19443, HTTPPort: 19080, DNS: 19053})
	offed := script(0x4000, Portal{Port: 19443, HTTPPort: 19080, DNS: 19053})
	for _, p := range []string{"19443", "19080", "19053", "portal:"} {
		if !strings.Contains(on, p) || strings.Contains(offed, p) {
			t.Errorf("%s: with the portal %v, without %v", p, strings.Contains(on, p), strings.Contains(offed, p))
		}
	}
	for _, w := range []string{"PASS", "CORES", "PRIVATE", "OCENG", "PORT_"} {
		if strings.Contains(on, w) {
			t.Errorf("%s was not filled in", w)
		}
	}
	if !strings.Contains(on, "meta mark 0x14000-0x140fe ct direction original goto core") || !strings.Contains(on, "meta mark set 0x24000") {
		t.Error("the marks are not those of the mark base")
	}
	if !strings.HasPrefix(on, "add table inet oc_office { comment \"made by openclash-office\"; }\nflush table inet oc_office\n") || strings.Contains(on, "delete") {
		t.Error("an update must keep the sets, or the gate changes with it")
	}
}

// What nft lists for an engineer's elements is what was asked for.
func TestParseSets(t *testing.T) {
	sets, err := parseSets([]byte(`{"nftables":[{"metainfo":{"version":"1.1.1"}},{"table":{"family":"inet","name":"oc_office"}},
{"set":{"family":"inet","name":"open","table":"oc_office","type":"ifname","handle":1,"elem":["oceng1"]}},
{"set":{"name":"src","type":["ifname","ipv4_addr"],"flags":["interval"],"elem":[{"concat":["oceng1",{"prefix":{"addr":"10.40.1.0","len":24}}]}]}},
{"set":{"name":"gateways","elem":[{"concat":["oceng1","10.40.1.1"]}]}},
{"set":{"name":"cidrs","elem":[{"prefix":{"addr":"10.40.1.0","len":24}}]}},
{"set":{"name":"pool","elem":[{"concat":["oceng1",{"prefix":{"addr":"198.19.8.0","len":21}}]}]}},
{"set":{"name":"own","elem":[{"concat":["oceng1",16385]}]}},
{"set":{"name":"office"}},
{"set":{"name":"ports","elem":[{"range":[20010,20019]}]}},{"map":{"name":"to_mark","map":"mark","elem":[["oceng1",16385]]}},{"map":{"name":"to_redir","elem":[["oceng1",20012]]}},
{"map":{"name":"to_tproxy","elem":[["oceng1",20015]]}},{"map":{"name":"to_dns","elem":[["oceng1",20014]]}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	for set, want := range elements(one) {
		if !reflect.DeepEqual(sets[set], []string{want}) {
			t.Errorf("%s: %q, want %q", set, sets[set], want)
		}
		if !belongs(one, set, want) {
			t.Errorf("%s: %q is not taken for this engineer's", set, want)
		}
	}
	if _, err := parseSets([]byte(`{"nftables":[{"set":{"name":"x","elem":[{"other":[1,2]}]}}]}`)); err == nil {
		t.Error("an entry that cannot be read was passed over")
	}
}

func onDisk(t *testing.T, files map[string]string) *Network {
	t.Helper()
	dir := t.TempDir()
	for name, text := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return &Network{ConfigDir: dir, RunDir: filepath.Join(dir, "run"), FW4Dir: filepath.Join(dir, "fw4"), FW4Lock: filepath.Join(dir, "lock"),
		SysDir: filepath.Join(dir, "sys"), ProcDir: filepath.Join(dir, "proc"), turn: make(chan struct{}, 1),
		end: func(context.Context, func(flow) ending) error { return nil }, noOffload: func() error { return nil },
		run: func(_ context.Context, _, name string, args ...string) ([]byte, error) {
			t.Errorf("this ran: %s %v", name, args)
			return nil, errors.New("no")
		}}
}

// What can be refused is refused before anything is run.
func TestRefusedBeforeTheFirstChange(t *testing.T) {
	good := func() map[string]string {
		return map[string]string{"network": "config interface 'lan'\n\toption device 'br-lan'\n", "firewall": "config defaults\n\toption input 'REJECT'\n",
			"sys/br-lan/bridge/vlan_filtering": "0\n"}
	}
	for what, c := range map[string]struct{ file, text, want string }{
		"auto_includes":  {"firewall", "config defaults\n\toption auto_includes '0'\n", "auto_includes"},
		"VLAN filtering": {"sys/br-lan/bridge/vlan_filtering", "1\n", "filters VLANs"},
		"no bridge":      {"network", "config interface 'lan'\n\toption device 'br-other'\n", "br-other is not there"},
		"portal ports":   {"oc-office", "config portal\n\toption enabled '1'\n\toption port '19080'\n", "must differ"},
		"portal port":    {"oc-office", "config portal\n\toption enabled '1'\n\toption dns_port '53'\n", "dns_port"},
		"portal host":    {"oc-office", "config office\n\toption portal_host 'a/b'\n", "not a name"},
	} {
		files := good()
		files[c.file] = c.text
		var said *backend.Error
		if err := onDisk(t, files).Ensure(context.Background(), one); !errors.As(err, &said) || !strings.Contains(said.Message, c.want) {
			t.Errorf("%s: %v", what, err)
		}
	}
	for what, change := range map[string]func(*numbering.Alloc){
		"another's interface": func(a *numbering.Alloc) { a.Iface = "br-lan" }, "the control instance": func(a *numbering.Alloc) { a.Slot, a.Iface = 0, "" },
		"a mark with our bits": func(a *numbering.Alloc) { a.Mark |= passBit },
	} {
		a := one
		change(&a)
		if err := onDisk(t, good()).Ensure(context.Background(), a); err == nil {
			t.Errorf("%s was accepted", what)
		}
	}
}

func TestPortalSettings(t *testing.T) {
	p, err := onDisk(t, map[string]string{"oc-office": "config office 'office'\n\toption portal_host 'portal.example.net'\nconfig portal 'portal'\n\toption enabled '1'\n\toption dns_port '19153'\n"}).portal()
	if want := (Portal{true, "portal.example.net", 19443, 19080, 19153, 20000}); p != want || err != nil {
		t.Errorf("%+v, %v", p, err)
	}
	for _, files := range []map[string]string{nil, {"oc-office": "config office\n"}, {"oc-office": "config portal\n\toption enabled '0'\n"}} {
		if p, err := onDisk(t, files).portal(); p.Enabled || err != nil {
			t.Errorf("%v: %+v, %v", files, p, err)
		}
	}
}

func TestDevices(t *testing.T) {
	entry := func(last, local byte) string {
		return string([]byte{2, 0, 0, 0, 0, last, 1, local, 0, 0, 0, 0, 0, 0, 0, 0})
	}
	files := map[string]string{"network": "config interface 'lan'\n\toption device 'br-lan'\n", "sys/br-lan/brforward": entry(1, 1) + entry(7, 0) + entry(8, 0) + entry(9, 0)}
	n := onDisk(t, files)
	n.turn <- struct{}{} // another call runs
	n.run = func(context.Context, string, string, ...string) ([]byte, error) {
		return []byte(`[{"dst":"10.40.1.50","lladdr":"02:00:00:00:00:07","state":["STALE"]},{"dst":"10.40.1.51","lladdr":"02:00:00:00:00:07","state":["STALE"]},
{"dst":"10.40.1.52","lladdr":"02:00:00:00:00:08","state":["REACHABLE"]},{"dst":"10.40.1.53","lladdr":"02:00:00:00:00:66","state":["STALE"]},{"dst":"10.40.1.54","state":["FAILED"]}]`), nil
	}
	if c, err := n.Devices(context.Background(), one); c != 2 || err != nil {
		t.Errorf("%d %v", c, err)
	}
	n.run = func(context.Context, string, string, ...string) ([]byte, error) { return nil, errors.New("no device") }
	if _, err := n.Devices(context.Background(), one); err == nil {
		t.Error("no number, and no error")
	}
	delete(files, "sys/br-lan/brforward")
	files["sys/br-lan/x"] = ""
	if _, err := onDisk(t, files).Devices(context.Background(), one); err == nil {
		t.Error("no bridge, and no error")
	}
}

func TestDHCPConfig(t *testing.T) {
	n := onDisk(t, nil)
	t1 := n.dhcpConfig(one, 7, Portal{DNS: 19053, Host: "portal.example.net"})
	for _, l := range []string{"interface=oceng1", "bind-interfaces", "port=0", "dhcp-range=10.40.1.10,10.40.1.250,255.255.255.0,1h"} {
		if !slices.Contains(strings.Split(t1, "\n"), l) {
			t.Errorf("no line %s", l)
		}
	}
	if strings.Contains(t1, "address=") || t1 == n.dhcpConfig(one, 8, Portal{}) {
		t.Error("the portal is off, and a new interface must start it again")
	}
	if t2 := n.dhcpConfig(one, 7, Portal{Enabled: true, DNS: 19053, Host: "portal.example.net"}); !strings.Contains(t2, "\nport=19053\n") ||
		!strings.Contains(t2, "\naddress=/portal.example.net/10.40.1.1\n") || strings.Contains(t2, "server=/") {
		t.Errorf("%s", t2)
	}
}

const liveInput = `table inet fw4 {
	chain input { # handle 1
		type filter hook input priority filter; policy drop;
		iif "lo" accept comment "!fw4: Accept traffic from loopback" # handle 20
%s		ct state vmap { established : accept, related : accept } comment "!fw4: Handle inbound flows" # handle 21
		jump handle_reject # handle 30
	}
}
`

// Rules in the running firewall: added once, before fw4's own, an older mark replaced, and only ours go.
func TestFW4Rules(t *testing.T) {
	n := onDisk(t, nil)
	old := "\t\tiifname \"oceng*\" meta mark 0x00029000 accept comment \"" + fw4Comment + "\" # handle 55\n"
	live := old
	var scripts []string
	n.run = func(_ context.Context, stdin, name string, args ...string) ([]byte, error) {
		switch {
		case name == "nft" && slices.Equal(args, []string{"-a", "-s", "list", "chain", "inet", "fw4", "input"}):
			return []byte(strings.Replace(liveInput, "%s", live, 1)), nil
		case name == "nft" && slices.Equal(args, []string{"-a", "-s", "list", "chain", "inet", "fw4", "forward"}):
			return nil, &commandError{text: "Error: No such file or directory", err: errors.New("exit status 1")}
		case name == "nft" && slices.Equal(args, []string{"-f", "-"}):
			scripts = append(scripts, stdin)
			return nil, nil
		}
		t.Errorf("this ran: %s %v", name, args)
		return nil, nil
	}
	ctx := context.Background()
	if err := n.openFW4(ctx, 0x24000); err != nil {
		t.Fatal(err)
	}
	rule := `iifname "oceng*" meta mark 0x00024000 accept comment "` + fw4Comment + `"`
	want := "delete rule inet fw4 input handle 55\ninsert rule inet fw4 input position 21 " + rule + "\n"
	if len(scripts) != 1 || scripts[0] != want {
		t.Fatalf("%q, want %q", scripts, want)
	}
	live = "\t\t" + rule + " # handle 56\n"
	rules, loaded, err := n.liveFW4(ctx, "input")
	if !n.fw4Right(map[string]fw4Live{"input": {rules, loaded}}, 0x24000) || err != nil {
		t.Errorf("not complete: %v", err)
	}
	if err := n.openFW4(ctx, 0x24000); err != nil || len(scripts) != 1 {
		t.Errorf("a second time: %v, %q", err, scripts)
	}
	if err := n.closeFW4(ctx); err != nil || len(scripts) != 2 || scripts[1] != "delete rule inet fw4 input handle 56\n" {
		t.Errorf("closing: %v, %q", err, scripts)
	}
	if _, err := os.Stat(n.FW4Dir); !os.IsNotExist(err) {
		t.Error("the files are still there")
	}
}

// A reload of fw4 holds the lock: wait for it, but not for ever.
func TestFW4Busy(t *testing.T) {
	n := onDisk(t, nil)
	f, err := os.Create(n.FW4Lock)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer cancel()
	if err := n.openFW4(ctx, 0x24000); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("%v", err)
	}
}

// fakeSets is the nft command for a table of ours with these sets.
type fakeSets struct {
	sets    map[string][]string
	scripts []string
	comment string
}

func (k *fakeSets) run(_ context.Context, stdin, name string, args ...string) ([]byte, error) {
	if name != "nft" {
		return []byte(map[string]string{"ip": "[]", "ubus": "{}"}[name]), nil
	}
	if stdin == "" {
		doc := []any{map[string]any{"table": map[string]string{"name": table, "comment": k.comment}}}
		for name, elem := range k.sets {
			doc = append(doc, map[string]any{"set": map[string]any{"name": name, "elem": elem}})
		}
		return json.Marshal(map[string]any{"nftables": doc})
	}
	k.scripts = append(k.scripts, stdin)
	for _, l := range strings.Split(strings.TrimSpace(stdin), "\n") {
		w := strings.Fields(l)
		if set := w[4]; w[0] == "flush" {
			k.sets[set] = nil
		} else {
			_, e, _ := strings.Cut(l, "{ ")
			k.sets[set] = append(k.sets[set], strings.Split(strings.ReplaceAll(strings.TrimSuffix(e, " }"), `"`, ""), ", ")...)
		}
	}
	return nil, nil
}

func TestOfficeAccess(t *testing.T) {
	n := onDisk(t, nil)
	const web, old, quicS = "192.168.7.5 . tcp . 80", "192.168.7.5 . tcp . 443", "192.0.2.9 . udp . 443"
	k := &fakeSets{comment: madeBy, sets: map[string][]string{"cidrs": {"10.40.1.0/24"}, "office": {old, web}}}
	n.run = k.run
	src, host := netip.MustParseAddr("10.40.1.50"), netip.MustParseAddr("192.168.7.5")
	ended := flow{src: src, dst: host, to: host, proto: 6, dstPort: 443, port: 443}
	stays := flow{src: src, dst: host, to: host, proto: 6, dstPort: 80, port: 80}
	core := flow{src: src, dst: netip.MustParseAddr("192.0.2.9"), to: one.Gateway, proto: 6, dstPort: 443, port: 20012}
	// a service with a public address, that an earlier daemon took off the list
	public := flow{src: src, dst: netip.MustParseAddr("203.0.113.9"), to: netip.MustParseAddr("203.0.113.9"), proto: 6, dstPort: 22, port: 22}
	quic := flow{src: src, dst: netip.MustParseAddr("192.0.2.9"), to: netip.MustParseAddr("192.0.2.9"), proto: 17, dstPort: 443, port: 443}
	others := quic
	others.src = netip.MustParseAddr("192.168.7.99")
	flows := []flow{ended, stays, core, public}
	cut := errors.New("cut off")
	hangs := func(context.Context, func(flow) ending) error { return cut }
	ends := map[ending][]flow{}
	works := func(_ context.Context, how func(flow) ending) error {
		ends = map[ending][]flow{}
		flows = slices.DeleteFunc(flows, func(f flow) bool { ends[how(f)] = append(ends[how(f)], f); return how(f) != keep })
		return nil
	}
	n.end = hangs
	rule := backend.AccessRule{Address: "192.168.7.5", Protocol: "tcp", Port: 80}
	list := []backend.AccessRule{rule}
	if err := n.SetOfficeAccess(context.Background(), list); !errors.Is(err, cut) {
		t.Fatal(err)
	}
	n.end = works
	if err := n.SetOfficeAccess(context.Background(), list); err != nil { // the list is right, its work is not done
		t.Fatal(err)
	}
	if len(k.scripts) != 1 || !slices.Equal(k.sets["office"], []string{web}) || len(k.sets["joining"]) != 0 {
		t.Errorf("%q", k.scripts)
	}
	if !reflect.DeepEqual(flows, []flow{stays, core}) {
		t.Errorf("connections left: %v", flows)
	}
	flows = append(flows, quic, others)
	if err := n.SetOfficeAccess(context.Background(), list); err != nil || len(flows) != 4 {
		t.Errorf("UDP of the core was ended: %v, %v", flows, err)
	}
	// its destination joins the list: until the old connection has ended, the service is shut
	n.end = hangs
	more := append(list, backend.AccessRule{Address: "192.0.2.9", Protocol: "udp", Port: 443})
	if err := n.SetOfficeAccess(context.Background(), more); !errors.Is(err, cut) || !slices.Equal(k.sets["joining"], []string{quicS}) {
		t.Errorf("%v, joining %q", err, k.sets["joining"])
	}
	n.settled.Store(nil) // as after a new start of the daemon
	n.end = works
	if err := n.SetOfficeAccess(context.Background(), more); err != nil || len(k.sets["joining"]) != 0 || !slices.Equal(k.sets["office"], []string{quicS, web}) {
		t.Errorf("%v %v", err, k.sets)
	}
	if !reflect.DeepEqual(flows, []flow{stays, core, others}) {
		t.Errorf("connections left: %v", flows)
	}
	// a UDP service that goes is known by the list it was on
	flows = []flow{stays, core, quic}
	if err := n.SetOfficeAccess(context.Background(), list); err != nil || !reflect.DeepEqual(flows, []flow{stays, core}) {
		t.Errorf("connections left: %v, %v", flows, err)
	}
	if len(ends[once]) != 1 || len(ends[gone]) != 0 { // the next packet goes to the core
		t.Errorf("a UDP service left the list: %v", ends)
	}
	// while a service joins, nothing reaches it but DNS, which never does
	name := flow{src: src, dst: host, to: one.Gateway, proto: 17, dstPort: 53, port: 20014}
	flows = []flow{stays, core, quic, name}
	all := append(list, backend.AccessRule{Address: "192.0.2.9", Protocol: "udp", Port: 443}, backend.AccessRule{Address: "192.168.7.5", Protocol: "udp", Port: 53})
	if err := n.SetOfficeAccess(context.Background(), all); err != nil || !reflect.DeepEqual(ends, map[ending][]flow{keep: {stays, core}, once: {name}, gone: {quic}}) {
		t.Errorf("services joined: %v, %v", ends, err)
	}
	for _, r := range []backend.AccessRule{{Address: "fd00::1", Protocol: "tcp", Port: 80}, {Address: "192.168.7.5", Protocol: "icmp", Port: 1}, {Address: "192.168.7.5 }", Protocol: "tcp", Port: 1}, {Address: "192.168.7.5", Protocol: "tcp"}} {
		if err := n.SetOfficeAccess(context.Background(), []backend.AccessRule{r}); err == nil {
			t.Errorf("%v was accepted", r)
		}
	}
}

// A table of someone else with our name: nothing in it is changed, and no connection is ended for it.
func TestTableOfSomeoneElse(t *testing.T) {
	for what, do := range map[string]func(*Network) error{
		"off":    func(n *Network) error { return n.Off(context.Background()) },
		"remove": func(n *Network) error { return n.Remove(context.Background(), one) },
		"routes": func(n *Network) error { return n.ensureUplinks(context.Background()) },
		"office": func(n *Network) error {
			return n.SetOfficeAccess(context.Background(), []backend.AccessRule{{Address: "192.168.7.5", Protocol: "tcp", Port: 80}})
		},
	} {
		n := onDisk(t, map[string]string{"sys/oceng1/netdev_group": "0x0\n"})
		k := &fakeSets{comment: "mine", sets: map[string][]string{"cidrs": {"192.168.7.0/24"}, "office": {"x"}, "src": {"oceng1 . 192.168.7.0/24"}, "gates": {"eth1 . 192.0.2.1"}}}
		n.run = k.run
		n.end = func(context.Context, func(flow) ending) error { t.Errorf("%s ended connections", what); return nil }
		if err := do(n); err != nil || len(k.scripts) != 0 {
			t.Errorf("%s: %v %q", what, err, k.scripts)
		}
	}
}
