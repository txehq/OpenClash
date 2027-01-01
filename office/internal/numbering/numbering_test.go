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
		"vlan":        {live.Snapshot{VLANs: []live.VLAN{{ID: 401, Where: "interface eth0.401"}}}, "vlan_base", "interface eth0.401"},
		"network":     {live.Snapshot{Nets: []live.Net{{Prefix: pfx("10.40.1.128/25"), Where: "interface br-lab"}}}, "cidr_base", "br-lab"},
		"wide route":  {live.Snapshot{Nets: []live.Net{{Prefix: pfx("10.0.0.0/8"), Where: "the route on tun0"}}}, "cidr_base", "tun0"},
		"port":        {live.Snapshot{Ports: []live.Port{{Number: 20015, Where: "a running program"}}}, "port_base", "20015"},
		"mark":        {live.Snapshot{Marks: []live.Mark{{Value: 0x4001, Mask: 0xffffffff, Where: "a firewall rule"}}}, "mark_base", "0x4001"},
		"masked mark": {live.Snapshot{Marks: []live.Mark{{Value: 0x4000, Mask: 0xf000, Where: "a policy rule"}}}, "mark_base", "a policy rule"},
		"core mark":   {live.Snapshot{Marks: []live.Mark{{Value: 0x14001, Mask: 0xffffffff, Where: "a firewall rule"}}}, "mark_base", "0x14001"},
		"table":       {live.Snapshot{Tables: []live.Table{{ID: 0x4001, Where: "route table 16385"}}}, "mark_base", "16385"},
		"instance":    {live.Snapshot{Instances: []live.Instance{{Number: 11}}}, "instance", "instance 11"},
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
		{"fakeip_pool", "list fakeip_pool '10.40.0.0/18'"}, {"issuer", "option issuer 'http://id.example.com'"},
		{"mark_base", "option mark_base '0x14000'"}, {"mark_base", "option mark_base '0x20000'"},
	} {
		if _, p := load("config office 'office'\n\t" + bad.line + "\n"); len(p) == 0 || p[0].Field != bad.field {
			t.Errorf("%s: %v", bad.line, p)
		}
	}
}
