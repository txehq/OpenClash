package numbering

import (
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/txehq/OpenClash/office/internal/config"
	"github.com/txehq/OpenClash/office/internal/live"
)

func pfx(s string) netip.Prefix { return netip.MustParsePrefix(s) }

// fill allocates the control instance and n engineers.
func fill(t *testing.T, c config.Config, snap live.Snapshot, n int) []Alloc {
	t.Helper()
	var taken []Alloc
	for i := 0; i <= n; i++ {
		a, problems := Next(c, snap, taken, i == 0)
		if len(problems) > 0 {
			t.Fatalf("slot %d: %v", i, problems)
		}
		a.Reserved = false // they are made
		taken = append(taken, a)
	}
	return taken
}

func TestDefaults(t *testing.T) {
	c := config.Default()
	taken := fill(t, c, live.Snapshot{}, 31)
	if a := taken[0]; a.Instance != 10 || a.VLAN != 0 || a.CIDR.IsValid() || a.FakeIP != pfx("198.19.0.0/21") {
		t.Errorf("control: %+v", a)
	}
	a := taken[7]
	if a.Slot != 7 || a.Instance != 17 || a.VLAN != 407 || a.CIDR != pfx("10.40.7.0/24") || a.Gateway.String() != "10.40.7.1" {
		t.Errorf("slot 7: %+v", a)
	}
	ports, pools := map[int]bool{}, map[netip.Prefix]bool{}
	for _, a := range taken {
		for _, p := range a.Ports.all() {
			if ports[p] {
				t.Errorf("port %d twice", p)
			}
			ports[p] = true
		}
		if pools[a.FakeIP] {
			t.Errorf("pool %s twice", a.FakeIP)
		}
		pools[a.FakeIP] = true
	}
	if _, p := Next(c, live.Snapshot{}, taken, false); len(p) != 1 || p[0].Code != "no_free_slot" {
		t.Errorf("slot 32: %v", p)
	}
}

func TestHardCeiling(t *testing.T) {
	c := config.Default()
	c.MaxEngineers = 254
	if p := Check(c, live.Snapshot{}, nil); len(p) != 1 || p[0].Code != "capacity" {
		t.Fatalf("254 engineers in one pool: %v", p)
	}
	c.FakeIPPools = append(c.FakeIPPools, pfx("100.64.0.0/12"))
	taken := fill(t, c, live.Snapshot{}, 254)
	if a := taken[254]; a.CIDR != pfx("10.40.254.0/24") || a.VLAN != 654 {
		t.Errorf("%+v", a)
	}
}

func TestEveryClashIsRefusedWithItsReason(t *testing.T) {
	c := config.Default()
	for name, k := range map[string]struct {
		snap         live.Snapshot
		field, holds string
	}{
		"vlan":            {live.Snapshot{VLANs: []live.VLAN{{ID: 401, Where: "interface eth0.401"}}}, "vlan_base", "interface eth0.401"},
		"network":         {live.Snapshot{Nets: []live.Net{{Prefix: pfx("10.40.1.128/25"), Where: "interface br-lab"}}}, "cidr_base", "br-lab"},
		"wide route":      {live.Snapshot{Nets: []live.Net{{Prefix: pfx("10.0.0.0/8"), Where: "the route on tun0"}}}, "cidr_base", "tun0"},
		"port":            {live.Snapshot{Ports: []live.Port{{Number: 20015, Where: "a running program"}}}, "port_base", "20015"},
		"mark":            {live.Snapshot{Marks: []live.Mark{{Value: 0x4001, Mask: 0xffffffff, Where: "a firewall rule"}}}, "mark_base", "0x4001"},
		"connection mark": {live.Snapshot{Marks: []live.Mark{{Value: 0x14001, Mask: 0xffffffff, Where: "a firewall rule"}}}, "mark_base", "0x14001"},
		"masked mark":     {live.Snapshot{Marks: []live.Mark{{Value: 0x4000, Mask: 0xf000, Where: "a policy rule"}}}, "mark_base", "a policy rule"},
		"table":           {live.Snapshot{Tables: []live.Table{{ID: 0x4001, Where: "route table 16385"}}}, "mark_base", "16385"},
		"instance":        {live.Snapshot{Instances: []live.Instance{{Number: 11}}}, "instance", "instance 11"},
	} {
		taken := []Alloc{plan(c, 0)}
		taken[0].FakeIP = pfx("198.19.0.0/21")
		_, problems := Next(c, k.snap, taken, false)
		if len(problems) == 0 || problems[0].Field != k.field || !strings.Contains(problems[0].Message, k.holds) {
			t.Errorf("%s: %v", name, problems)
		}
	}
	// the mark of passed packets belongs to everyone, so it is checked with the control instance
	if _, p := Next(c, live.Snapshot{Marks: []live.Mark{{Value: 0x24000, Mask: 0xffffffff, Where: "a policy rule"}}}, nil, true); len(p) == 0 || !strings.Contains(p[0].Message, "0x24000") {
		t.Errorf("pass mark: %v", p)
	}
	// a clash with another slot does not stop this one, and is still reported
	snap := live.Snapshot{VLANs: []live.VLAN{{ID: 425, Where: "interface eth0.425"}}}
	if a, p := Next(c, snap, nil, true); len(p) > 0 || a.Instance != 10 {
		t.Errorf("control: %v", p)
	}
	if p := Check(c, snap, nil); len(p) != 1 || p[0].Slot != 25 {
		t.Errorf("check: %v", p)
	}
}

// Everyone's marks are in one firewall table, which knows one mark base.
func TestMarkBaseStaysWhileThereAreEngineers(t *testing.T) {
	c := config.Default()
	taken := fill(t, c, live.Snapshot{}, 1)
	c.MarkBase = 0x8000
	if _, p := Next(c, live.Snapshot{}, taken, false); len(p) == 0 || p[0].Field != "mark_base" || !strings.Contains(p[0].Message, "another mark_base") {
		t.Errorf("%v", p)
	}
}

func TestLegacyInstanceRangesAreSkipped(t *testing.T) {
	c := config.Default()
	snap := live.Snapshot{Instances: []live.Instance{{Number: 2, FakeIP: pfx("198.19.0.0/19")}}}
	p := Check(c, snap, nil)
	if len(p) != 1 || p[0].Code != "capacity" || !strings.Contains(p[0].Message, "instance 2 uses 198.19.0.0/19") {
		t.Fatalf("%v", p)
	}
	c.FakeIPPools = append(c.FakeIPPools, pfx("198.18.0.0/19"))
	for _, a := range fill(t, c, snap, 31) {
		if a.FakeIP.Overlaps(pfx("198.19.0.0/19")) {
			t.Errorf("slot %d got %s", a.Slot, a.FakeIP)
		}
	}
}

// An instance 2 that is made later takes a range that was given out before.
func TestLaterFakeIPClashIsReported(t *testing.T) {
	c := config.Default()
	c.MaxEngineers = 5
	taken := fill(t, c, live.Snapshot{}, 1)
	snap := live.Snapshot{Instances: []live.Instance{{Number: 2, FakeIP: pfx("198.19.0.0/19")}, {Number: 11, FakeIP: taken[1].FakeIP}}}
	got := fmt.Sprint(Check(c, snap, taken))
	for _, a := range taken {
		if !strings.Contains(got, fmt.Sprintf("%s of instance %d overlaps 198.19.0.0/19", a.FakeIP, a.Instance)) {
			t.Errorf("slot %d: %s", a.Slot, got)
		}
	}
	vpn := live.Snapshot{Nets: []live.Net{{Prefix: pfx("198.19.8.0/24"), Where: "the route on tun0", Dev: "tun0"}}}
	if got := fmt.Sprint(Check(c, vpn, taken)); !strings.Contains(got, "of instance 11 overlaps 198.19.8.0/24, used by the route on tun0") {
		t.Errorf("a later route: %s", got)
	}
	c.MaxEngineers = 0 // lowered: who is there is still checked
	if got := fmt.Sprint(Check(c, snap, taken)); !strings.Contains(got, "of instance 11 overlaps") {
		t.Errorf("above the limit: %s", got)
	}
}

func TestNobodyIsRenumbered(t *testing.T) {
	c := config.Default()
	taken := fill(t, c, live.Snapshot{}, 2)
	// the engineers' own interfaces, routes and source lists are not clashes
	own := live.Snapshot{}
	for _, a := range taken[1:] {
		own.VLANs = append(own.VLANs, live.VLAN{ID: a.VLAN, Where: "interface " + a.Iface, Dev: a.Iface})
		own.Nets = append(own.Nets, live.Net{Prefix: a.CIDR, Where: "the route", Dev: a.Iface},
			live.Net{Prefix: a.CIDR, Where: "the source list", Instance: a.Instance})
		own.Instances = append(own.Instances, live.Instance{Number: a.Instance, FakeIP: a.FakeIP})
		own.Ports = append(own.Ports, live.Port{Number: a.Ports.DNS})
	}
	if p := Check(c, own, taken); len(p) > 0 {
		t.Errorf("own resources: %v", p)
	}
	// moving the base by one would give slot 3 the number of an engineer who has it
	c.VLANBase = 399
	if _, p := Next(c, own, taken, false); len(p) != 2 || p[1].Message != "VLAN 402 is used by engineer slot 2" {
		t.Errorf("%v", p)
	}
}

// Traffic that has passed the control instance's table carries one more bit.
func TestPassedMarkOfTheControlInstance(t *testing.T) {
	snap := live.Snapshot{Marks: []live.Mark{{Value: 0x24000, Mask: 0xffffffff, Where: "a firewall rule"}, {Value: 0x24001, Mask: 0xffffffff, Where: "another"}}}
	p := Check(config.Default(), snap, nil)
	if len(p) != 1 || p[0].Field != "mark_base" || !strings.Contains(p[0].Message, "0x24000") {
		t.Errorf("%v", p)
	}
}

func TestPortalPorts(t *testing.T) {
	c := config.Default()
	snap := live.Snapshot{Ports: []live.Port{{Number: 19443, Where: "a running program (tcp)"}, {Number: 19053, Where: "a running program (udp)", Portal: true}}}
	if p := Check(c, snap, nil); len(p) > 0 {
		t.Errorf("the portal is off: %v", p)
	}
	c.Portal.Enabled = true
	p := Check(c, snap, nil)
	if len(p) != 1 || p[0].Field != "portal.port" || p[0].Slot != 0 {
		t.Errorf("%v", p)
	}
	// an engineer who has this port from before port_base was changed
	taken := []Alloc{plan(c, 1)}
	taken[0].FakeIP = pfx("198.19.0.0/21")
	taken[0].Ports.DNS = 19080
	if p := Check(c, live.Snapshot{}, taken); len(p) != 1 || p[0].Field != "portal.http_port" {
		t.Errorf("%v", p)
	}
}

// What was given out and not used yet is not ours when it shows up on the router.
func TestReservedNumbersAreNotOurs(t *testing.T) {
	c := config.Default()
	var taken []Alloc
	for _, control := range []bool{true, false} {
		a, p := Next(c, live.Snapshot{}, taken, control)
		if len(p) > 0 {
			t.Fatal(p)
		}
		taken = append(taken, a)
	}
	snap := live.Snapshot{Instances: []live.Instance{{Number: 10, FakeIP: taken[0].FakeIP}},
		VLANs: []live.VLAN{{ID: 401, Where: "interface oceng1", Dev: "oceng1"}}, Ports: []live.Port{{Number: 20010, Where: "a running program"}}}
	got := fmt.Sprint(Check(c, snap, taken))
	for _, want := range []string{"instance 10 already exists", "VLAN 401 is used", "port 20010 is used", "fake-IP pool"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in %s", want, got)
		}
	}
	if p := Check(c, live.Snapshot{}, taken); len(p) > 0 {
		t.Errorf("they clash with themselves: %v", p)
	}
}

func TestPortalListeners(t *testing.T) {
	load := func(text string) (config.Config, []config.Problem) {
		t.Helper()
		f := filepath.Join(t.TempDir(), "oc-office")
		if err := os.WriteFile(f, []byte("config portal 'portal'\n"+text), 0o600); err != nil {
			t.Fatal(err)
		}
		c, p, err := config.Load(f)
		if err != nil {
			t.Fatal(err)
		}
		return c, p
	}
	const on, lists = "\toption enabled '1'\n", "\tlist listen '192.0.2.1:8443'\n\tlist listen_http '192.0.2.1:8080'\n"
	c, p := load(on + lists)
	if len(p) > 0 {
		t.Fatal(p)
	}
	for port, field := range map[int]string{8443: "portal.listen", 8080: "portal.listen_http"} {
		snap := live.Snapshot{Ports: []live.Port{{Number: port, Where: "a running program (tcp)"}}}
		if p := Check(c, snap, nil); len(p) != 1 || p[0].Field != field || p[0].Slot != 0 {
			t.Errorf("%d: %v", port, p)
		}
		snap.Ports[0].Portal = true
		if p := Check(c, snap, nil); len(p) > 0 {
			t.Errorf("its own: %v", p)
		}
		a := plan(c, 1) // from before port_base was changed
		a.FakeIP, a.Ports.API = pfx("198.19.0.0/21"), port
		if p := Check(c, live.Snapshot{}, []Alloc{a}); len(p) != 1 || p[0].Field != field {
			t.Errorf("instance with %d: %v", port, p)
		}
		off, p := load(lists)
		if p = append(p, Check(off, live.Snapshot{Ports: []live.Port{{Number: port}}}, nil)...); len(p) > 0 {
			t.Errorf("the portal is off: %v", p)
		}
	}
	// another address, or UDP, is no clash
	addr := netip.MustParseAddr
	for _, k := range []struct {
		p    live.Port
		want int
	}{
		{live.Port{Addr: addr("192.0.2.1")}, 1}, {live.Port{Addr: addr("0.0.0.0")}, 1}, {live.Port{Addr: addr("::")}, 1},
		{live.Port{Addr: addr("192.0.2.2")}, 0}, {live.Port{Addr: addr("::1")}, 0}, {live.Port{UDP: true}, 0},
	} {
		k.p.Number = 8443
		if p := Check(c, live.Snapshot{Ports: []live.Port{k.p}}, nil); len(p) != k.want {
			t.Errorf("%+v: %v", k.p, p)
		}
	}
	for _, bad := range []string{"192.0.2.1:20001", "192.0.2.1", "192.0.2.1:0", "0.0.0.0:8443"} {
		if _, p := load(on + "\tlist listen '" + bad + "'\n"); len(p) != 1 || p[0].Field != "portal.listen" {
			t.Errorf("%s: %v", bad, p)
		}
	}
}

// cidr_base or max_engineers was changed while engineers exist: they keep what they have, and the
// portal, which goes by the settings, would not be where they are.
func TestChangedNetworksAreReported(t *testing.T) {
	c := config.Default()
	taken := fill(t, c, live.Snapshot{}, 5)
	c.CIDRBase = pfx("10.50.0.0/16")
	p := Check(c, live.Snapshot{}, taken)
	if len(p) != 5 || p[0].Field != "cidr_base" || p[0].Slot != 1 || !strings.Contains(p[0].Message, "it keeps 10.40.1.0/24, and the portal listens on 10.50.1.0/24") {
		t.Errorf("%v", p)
	}
	if a, p := Next(c, live.Snapshot{}, taken, false); len(p) > 0 || a.CIDR != pfx("10.50.6.0/24") {
		t.Errorf("another engineer: %v %v", a, p)
	}
	c = config.Default()
	c.MaxEngineers = 4
	if p := Check(c, live.Snapshot{}, taken); len(p) != 1 || p[0].Field != "max_engineers" || p[0].Slot != 5 {
		t.Errorf("%v", p)
	}
}

func TestConfigFile(t *testing.T) {
	load := func(text string) (config.Config, []config.Problem) {
		t.Helper()
		f := filepath.Join(t.TempDir(), "oc-office")
		if err := os.WriteFile(f, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		c, p, err := config.Load(f)
		if err != nil {
			t.Fatal(err)
		}
		return c, p
	}
	shipped, err := os.ReadFile("../../files/oc-office.config")
	if err != nil {
		t.Fatal(err)
	}
	c, p := load(string(shipped))
	d := config.Default()
	if len(p) > 0 || c.Enabled || c.MaxEngineers != d.MaxEngineers || c.PortBase != d.PortBase || c.MarkBase != d.MarkBase || len(c.FakeIPPools) != 1 {
		t.Errorf("the shipped file: %+v %v", c, p)
	}
	for _, bad := range []struct{ field, line string }{
		{"max_engineers", "option max_engineers '255'"}, {"vlan_base", "option vlan_base '4090'"},
		{"cidr_base", "option cidr_base '10.40.0.0/20'"}, {"cidr_base", "option cidr_base '203.0.113.0/16'"},
		{"cidr_base", "option cidr_base '198.51.0.0/16'"}, {"port_base", "option port_base '65500'"},
		{"mark_base", "option mark_base '0x10000'"}, {"mark_base", "option mark_base '0x24000'"}, {"mark_base", "option mark_base '0xfff0'"},
		{"fakeip_pool", "list fakeip_pool '10.40.0.0/18'"}, {"issuer", "option issuer 'http://id.example.com'"},
	} {
		if _, p := load("config office 'office'\n\t" + bad.line + "\n"); len(p) == 0 || p[0].Field != bad.field {
			t.Errorf("%s: %v", bad.line, p)
		}
	}
	for _, k := range []struct{ field, text string }{
		{"", ""}, {"portal.port", "option port '70000'"}, {"portal.port", "option port '20001'"},
		{"portal.http_port", "option http_port '19443'"}, {"portal.dns_port", "option dns_port 'x'"},
	} {
		c, p := load("config portal 'portal'\n\toption enabled '1'\n\t" + k.text + "\n")
		if !c.Portal.Enabled || c.Enabled || k.field == "" && len(p) > 0 || k.field != "" && (len(p) != 1 || p[0].Field != k.field) {
			t.Errorf("%s: %v", k.text, p)
		}
		if _, p = load("config portal 'portal'\n\t" + k.text + "\n"); len(p) > 0 {
			t.Errorf("the portal is off, %s: %v", k.text, p)
		}
	}
}

// Something of someone else in one of our places is named before anything is made.
func TestThingsOfOthers(t *testing.T) {
	c := config.Default()
	control, first := plan(c, 0), plan(c, 1)
	for what, k := range map[string]struct {
		snap live.Snapshot
		slot int
	}{
		"interface oceng1":     {live.Snapshot{Names: []string{"oceng1"}}, 1},
		"inet oc_office":       {live.Snapshot{Foreign: []string{"the firewall table inet oc_office"}}, 0},
		"route table 16385 of": {live.Snapshot{Tables: []live.Table{{ID: first.Table, Where: "route table 16385"}}}, 1},
	} {
		got := Check(c, k.snap, []Alloc{control, first})
		if len(got) != 1 || got[0].Slot != k.slot || !strings.Contains(got[0].Message, what) {
			t.Errorf("%s: %+v", what, got)
		}
	}
	if got := Check(c, live.Snapshot{Names: []string{"oceng2"}}, []Alloc{control}); len(got) != 1 || got[0].Slot != 2 {
		t.Errorf("a name that is needed later: %+v", got)
	}
}

// The firewall closes the control instance's ports by port_base.
func TestPortBaseStaysWhileThereIsAControlInstance(t *testing.T) {
	c := config.Default()
	control := plan(c, 0)
	c.PortBase = 30000
	if got := Check(c, live.Snapshot{}, []Alloc{control}); len(got) != 1 || got[0].Field != "port_base" {
		t.Errorf("%+v", got)
	}
}

// A name that the firewall's neighbours could take for an engineer's, on a slot nobody can have.
func TestInterfaceBeyondTheSlots(t *testing.T) {
	c := config.Default()
	control := plan(c, 0)
	for _, name := range []string{"oceng99", "oceng-x", "oceng300"} {
		_, got := Next(c, live.Snapshot{Names: []string{name}}, []Alloc{control}, false)
		if len(got) != 1 || got[0].Slot != 0 || !strings.Contains(got[0].Message, name) {
			t.Errorf("%s: %+v", name, got)
		}
	}
	snap := live.Snapshot{Notes: []string{"a policy rule"}}
	if got := Check(c, snap, []Alloc{control}); len(got) != 1 || !got[0].Note {
		t.Errorf("%+v", got)
	}
	if _, got := Next(c, snap, []Alloc{control}, false); len(got) != 0 {
		t.Errorf("a note refuses an engineer: %+v", got)
	}
}
