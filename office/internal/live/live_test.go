//go:build linux

package live

import (
	"context"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func write(t *testing.T, dir, name, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestReadUCI(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "network", `
config interface 'lab'
	option device 'eth0.20'
	option ipaddr '192.0.2.1'
	option netmask '255.255.255.0'

config interface 'old'
	option ifname "br-lan.21"
	list ipaddr '198.51.100.1/25'

config device
	option type '8021q'
	option vid '22'
	option name 'guest' # a comment

config bridge-vlan
	option vlan '23'

config rule
	option mark '0x100/0xff00'
	option lookup '77'
`)
	write(t, dir, "openclash", "config openclash 'config'\n\toption dns_port '7874'\n")
	write(t, dir, "openclash_3", "config openclash 'config'\n\toption dns_port '8074'\n\tlist instance_src_cidr '10.40.9.0/24'\n")
	write(t, dir, "openclash_12", "config openclash 'config'\n\toption fakeip_range '198.19.16.1/21'\n")
	write(t, dir, "openclash.bak", "not uci at all '")
	var s Snapshot
	if err := readUCI(dir, &s); err != nil {
		t.Fatal(err)
	}
	var vlans []int
	for _, v := range s.VLANs {
		vlans = append(vlans, v.ID)
	}
	if !reflect.DeepEqual(vlans, []int{20, 21, 22, 23}) {
		t.Errorf("VLANs %v", vlans)
	}
	var nets []string
	for _, n := range s.Nets {
		nets = append(nets, n.Prefix.String())
	}
	if got := strings.Join(nets, " "); got != "192.0.2.0/24 198.51.100.0/25 10.40.9.0/24" {
		t.Errorf("nets %s", got)
	}
	want := map[int]string{1: "198.18.0.0/16", 3: "198.19.32.0/19", 12: "198.19.16.0/21"}
	for _, i := range s.Instances {
		if i.FakeIP != netip.MustParsePrefix(want[i.Number]) {
			t.Errorf("instance %d: %s", i.Number, i.FakeIP)
		}
	}
	if len(s.Instances) != 3 || len(s.Ports) != 2 || len(s.Marks) != 3 || s.Marks[0].Mask != 0xff00 || s.Tables[0].ID != 77 {
		t.Errorf("%+v", s)
	}
	write(t, dir, "network", "config interface 'x\n")
	if err := readUCI(dir, &Snapshot{}); err == nil {
		t.Error("a file that cannot be read was passed over")
	}
}

// fakeip_range 0 means the range of the profile.
func TestFakeIPRangeOfTheProfile(t *testing.T) {
	for profile, want := range map[string]string{
		"dns:\n  enable: true\n  # fake-ip-range: 192.0.2.0/24\n  fake-ip-range: 198.19.8.1/21 # mine\n  fake-ip-range6: fdfe::1/64\n": "198.19.8.0/21",
		`dns: {"fake-ip-range": "198.19.8.1/21"}`:                                     "198.19.8.0/21",
		"dns:\n  'fake-ip-range': '198.19.8.1/21'\n":                                  "198.19.8.0/21",
		"dns:\n  enable: true\n":                                                      "198.18.0.0/16",
		"dns:\n  fake-ip-range: *pool\n":                                              "",
		"a:\n  fake-ip-range: 198.19.8.1/21\ndns:\n  fake-ip-range: 198.19.16.1/21\n": "",
		"missing": "",
		"dns:\n  \"fake\\u002dip-range\": 198.19.8.1/21\n":                                                "",
		"dns:\n  # \"fake\\u002dip-range\": 192.0.2.1/24\n  fake-ip-range: 198.19.8.1/21\n":               "198.19.8.0/21",
		"dns:\n  fake-ip-range: 198.19.8.1/21 # not \"fake\\u002dip-range\": 192.0.2.1/24\n":              "198.19.8.0/21",
		"dns:\n  enable: true # fake-ip-range: 192.0.2.1/24\n  fake-ip-range: 198.19.8.1/21\n":            "198.19.8.0/21",
		"dns: {\"a # b\": 1, \"fake\\u002dip-range\": 198.19.8.1/21}\n":                                   "",
		"{proxy-groups: [{name: 'Bob''s #1'}, {name: 'x '' #2'}], dns: {fake-ip-range: 198.19.8.1/21}}\n": "",
		"proxy-groups: [{name: 'Bob''s #1'}] # '\ndns: {fake-ip-range: 198.19.8.1/21}\n":                  "198.19.8.0/21",
		"dns: {'a # b': 1, \"fake\\u002dip-range\": 198.19.8.1/21}\n":                                     "",
		"proxies:\n  \"\\U0001F1E6 a\": 1\n":                                                              "198.18.0.0/16",
		`dns: {"x": "#", "fake-ip-range": "198.19.8.1/21"}`:                                               "",
		`dns: {"fake-ip-range": "198.19.8.1/21", "fake-ip-range": "198.19.16.1/21"}`:                      "",
		"dns:\n  ? fake-ip-range\n  : 198.19.8.1/21\n":                                                    "",
	} {
		dir := t.TempDir()
		path := filepath.Join(dir, "profile.yaml")
		if profile != "missing" {
			write(t, dir, "profile.yaml", profile)
		}
		write(t, dir, "openclash", "config openclash 'config'\n\toption fakeip_range '0'\n\toption config_path '"+path+"'\n")
		var s Snapshot
		err := readUCI(dir, &s)
		if want == "" {
			if err == nil {
				t.Errorf("%q: no range can be told, and it gave %v", profile, s.Instances)
			}
			continue
		}
		if err != nil || s.Instances[0].FakeIP != netip.MustParsePrefix(want) {
			t.Errorf("%q: %v %v, want %s", profile, s.Instances, err, want)
		}
	}
}

func TestParseMarks(t *testing.T) {
	var s Snapshot
	err := parseMarks(&s, `
		ip protocol tcp meta mark set 0x00000162 counter
		meta mark & 0x0000ff00 == 0x00000100 accept
		ct mark 0x00000200 return
		meta mark 0x00000000 drop`)
	if err != nil {
		t.Fatal(err)
	}
	want := []Mark{{0x162, 0xffffffff, ""}, {0x100, 0xff00, ""}, {0x200, 0xffffffff, ""}}
	for i := range s.Marks {
		s.Marks[i].Where = ""
	}
	if !reflect.DeepEqual(s.Marks, want) {
		t.Errorf("%+v", s.Marks)
	}
}

// The office network's own table and its rules in fw4 are not someone else's use of the marks.
func TestOwnMarksAreNotAClash(t *testing.T) {
	var s Snapshot
	err := parseMarks(&s, `table inet fw4 {
	chain input {
		iifname "oceng*" meta mark 0x00024000 accept comment "oc-office: passed by table inet oc_office"
		meta mark 0x00000162 accept comment "OpenClash"
	}
}
table inet oc_office {
	comment "made by openclash-office"
	map to_mark {
		type ifname : mark
		elements = { "oceng1" : 0x00004001 }
	}

	chain output {
		meta mark 0x00014000-0x000140fe ct direction original goto core
	}
}
table inet other {
	chain c {
		meta mark 0x00000200 accept
	}
}
`)
	if err != nil || len(s.Marks) != 2 || s.Marks[0].Value != 0x162 || s.Marks[1].Value != 0x200 {
		t.Errorf("%+v, %v", s.Marks, err)
	}
}

// What this feature has put into the firewall would make every free slot look used.
func TestOwnRulesAreSkipped(t *testing.T) {
	var s Snapshot
	err := parseMarks(&s, `table inet fw4 {
	chain forward {
		meta mark & 0x0000c000 == 0x00004000 accept comment "oc-office: engineers"
		meta mark 0x00000162 accept comment "!fw4: not oc-office"
	}
}
table inet oc_office {
	comment "made by openclash-office"
	set marks {
		type mark
		elements = { 0x00004001 }
	}
	chain x {
		ct mark & 0x0001c000 == 0x00014000 return
	}
}
table inet oc_office2 {
	chain x {
		meta mark 0x00000200 drop
	}
}`)
	if err != nil || len(s.Marks) != 2 || s.Marks[0].Value != 0x162 || s.Marks[1].Value != 0x200 {
		t.Errorf("%v %+v", err, s.Marks)
	}
}

// The portal's own sockets are known by their user, whatever the port.
func TestPortalSockets(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "udp", "  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode\n"+
		"  1: 0101280A:4A6D 00000000:0000 07 00000000:00000000 00:00000000 00000000   453        0 1 2 0 0\n"+
		"  2: 0101280A:4A6E 00000000:0000 07 00000000:00000000 00:00000000 00000000  1453        0 1 2 0 0\n")
	for user, want := range map[string]bool{"453": true, "": false} {
		var s Snapshot
		if err := readPorts(&s, filepath.Join(dir, "udp"), "udp", user); err != nil {
			t.Fatal(err)
		}
		if len(s.Ports) != 2 || s.Ports[0].Addr.String() != "10.40.1.1" || !s.Ports[0].UDP || s.Ports[0].Number != 19053 || s.Ports[0].Portal != want || s.Ports[1].Portal {
			t.Errorf("user %q: %+v", user, s.Ports)
		}
	}
}

func TestProcAddr(t *testing.T) { // as x86 and ARM print them
	for in, want := range map[string]string{"00000000": "0.0.0.0", "0100007F": "127.0.0.1", "00000000000000000000000000000000": "::",
		"B80D0120000000000000000001000000": "2001:db8::1", "0000000000000000FFFF00000100007F": "127.0.0.1", "xyz": "invalid IP"} {
		if got := procAddr(in).String(); got != want {
			t.Errorf("%s: %s", in, got)
		}
	}
}

func TestParseMarkSets(t *testing.T) {
	var s Snapshot
	err := parseMarks(&s, `
	set marks {
		type mark
		elements = { 0x00005001, 0x00005010-0x00005013 }
	}
	set ports {
		type inet_service
		elements = { 0x00000999 }
	}
	chain c {
		meta mark { 0x00004001, 0x00004010-0x00004011,
			     0x00004020 } accept
		ct mark 0x00006000-0x00006fff drop
		meta mark vmap { 0x00004100 : jump x, 0x00004200 : accept }
		meta mark & 0x0000ff00 == { 0x00007000 } accept
		ip saddr . meta mark { 192.0.2.1 . 0x00008001 } accept
		meta mark @marks return
		tcp dport @ports accept
	}`)
	if err != nil {
		t.Fatal(err)
	}
	hit := func(m uint32) bool {
		for _, k := range s.Marks {
			if m&k.Mask == k.Value {
				return true
			}
		}
		return false
	}
	for m, want := range map[uint32]bool{0x4001: true, 0x4002: false, 0x4010: true, 0x4011: true, 0x4012: false, 0x4020: true,
		0x6000: true, 0x6abc: true, 0x6fff: true, 0x7000: true, 0x5fff: false, 0x4100: true, 0x4200: true, 0x70ab: true, 0x8001: true,
		0x5001: true, 0x5012: true, 0x5014: false, 0x999: false} {
		if hit(m) != want {
			t.Errorf("mark %#x: in use = %v, want %v", m, !want, want)
		}
	}
}

// withNFT is a snapshot of this machine with a pretend firewall.
func withNFT(t *testing.T, terse, full string) (Snapshot, error) {
	t.Helper()
	dir := t.TempDir()
	write(t, dir, "terse", terse)
	write(t, dir, "full", full)
	script := "#!/bin/sh\nf=full; for a; do [ \"$a\" = -t ] && f=terse; done; cat " + dir + "/$f\n"
	if err := os.WriteFile(filepath.Join(dir, "nft"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return (&Router{ConfigDir: dir, ProcDir: "/proc", NFT: filepath.Join(dir, "nft")}).Snapshot(context.Background())
}

// What nft 1.0.9 printed for a table made for this test.
func TestRealListing(t *testing.T) {
	s, err := withNFT(t, "table inet t {\n\tset routing-marks {\n\t\ttype mark\n\t}\n}\n", `table inet t {
	set routing-marks {
		type mark
		flags interval
		comment "a, b } c"
		elements = { 0x00004001, 0x00004010/30, 0x00005000, 0x00005001, 0x00005002,
			     0x00005003, 0x00005004 }
	}

	set pairs {
		type ipv4_addr . mark
		flags timeout
		elements = { 192.0.2.1 . 0x00008001 timeout 1h expires 59m59s996ms }
	}

	map by-host {
		type ipv4_addr : mark
		elements = { 192.0.2.1 : 0x00009001 }
	}

	map go-to {
		type mark : verdict
		elements = { 0x00004100 : accept }
	}

	set a.b {
		type mark
	}

	chain c {
		type filter hook prerouting priority mangle; policy accept;
		meta mark @routing-marks accept
		meta mark & 0x0000ff00 == @a.b accept
		meta mark set meta mark & 0xffff42ff | 0x00020000
		meta mark set meta mark & 0xffff00ff
		ct mark set meta mark
		meta mark set ip saddr map @by-host
		meta mark vmap @go-to
		ip saddr . meta mark @pairs accept
		meta mark != { 0x00000001, 0x00000002 } tcp dport { 80, 443 } drop
		meta mark 0x00000900 @nh,96,32 0xc0000201 drop
	}
}
`)
	if err != nil {
		t.Fatal(err)
	}
	for mark, want := range map[uint32]bool{0x4001: true, 0x400f: false, 0x4010: true, 0x4012: true, 0x4013: true, 0x4014: false,
		0x5004: true, 0x8001: true, 0x9001: true, 0x4100: true, 0x24321: true, 2: true, 0x900: true, 0x4321: false} {
		got := false
		for _, m := range s.Marks {
			got = got || strings.Contains(m.Where, "firewall") && mark&m.Mask == m.Value
		}
		if got != want {
			t.Errorf("mark %#x: in use = %v, want %v", mark, got, want)
		}
	}
}

func TestNamedMarkSets(t *testing.T) {
	const marks = "0x00004001"
	for name, c := range map[string]struct {
		declared, elements, rule string
		want                     string // the mark found, "" none, "error"
	}{
		"a hyphen":      {"set routing-marks {\n\t\ttype mark", marks, "meta mark @routing-marks accept", "0x4001"},
		"dot and slash": {"set a.b/c {\n\t\ttype mark", marks, "ct mark @a.b/c accept", "0x4001"},
		"wrapped": {"set m-1 {\n\t\ttype mark\n\t\tflags interval,timeout\n\t\tcomment \"}, {\"",
			"0x00000900 timeout 1h expires 5m comment \"a, b }\",\n\t\t\t     0x00004000-0x00004003", "meta mark @m-1 accept", "0x4001"},
		"a concatenation":     {"set pairs {\n\t\ttype ipv4_addr . mark", "192.0.2.1 . 0x00004001", "ip saddr . meta mark @pairs accept", "0x4001"},
		"a map to marks":      {"map by-host {\n\t\ttype ipv4_addr : mark", "192.0.2.1 : 0x00004001", "meta mark set ip saddr map @by-host", "0x4001"},
		"a verdict map":       {"map go-to {\n\t\ttypeof meta mark : verdict", "0x00004001 : jump x, * : accept", "meta mark vmap @go-to", "0x4001"},
		"masked":              {"set high-marks {\n\t\ttype mark", "0x00004000", "meta mark & 0x0000ff00 == @high-marks accept", "0x4001"},
		"not used by a rule":  {"set spare-marks {\n\t\ttype mark", marks, "accept", "0x4001"},
		"empty":               {"set no-marks {\n\t\ttype mark", "", "meta mark @no-marks accept", ""},
		"a set of addresses":  {"set block-list {\n\t\ttype ipv4_addr", "192.0.2.1, 192.0.2.7", "meta mark 0x00000900 ip saddr @block-list drop", ""},
		"a raw payload":       {"set x {\n\t\ttype ipv4_addr", "192.0.2.1", "meta mark 0x00000900 @nh,96,32 0xc0000201 drop", ""},
		"a flow table":        {"flowtable fast-path {\n\t\thook ingress priority filter", "", "meta mark 0x00000900 flow add @fast-path", ""},
		"not declared":        {"set x {\n\t\ttype mark", marks, "meta mark @elsewhere accept", "error"},
		"a name for a mark":   {"set named-marks {\n\t\ttype mark", "0x00000900, office", "meta mark @named-marks accept", "error"},
		"an unknown type":     {"set odd-set {\n\t\tflags interval", marks, "meta mark @odd-set accept", "error"},
		"a mark added by or":  {"set x {\n\t\ttype ipv4_addr", "192.0.2.1", "meta mark set meta mark | 0x00004000", "0x4001"},
		"a name in the rule":  {"set x {\n\t\ttype ipv4_addr", "192.0.2.1", "meta mark { office, 0x00000900 } accept", "error"},
		"ports after a mark":  {"set x {\n\t\ttype ipv4_addr", "192.0.2.1", "meta mark 0x00000900 tcp dport { 80, 443 } accept", ""},
		"a comment in a rule": {"set x {\n\t\ttype ipv4_addr", "192.0.2.1", "meta mark 0x00000900 accept comment \"see @nothing { a }\"", ""},
	} {
		list := func(elements string) string {
			if elements != "" {
				elements = "\t\telements = { " + elements + " }\n"
			}
			return "table inet fw4 {\n\t" + c.declared + "\n" + elements + "\t}\n\n\tchain c {\n\t\t" + c.rule + "\n\t}\n}\n"
		}
		s, err := withNFT(t, list(""), list(c.elements))
		got := ""
		if err != nil {
			got = "error"
		}
		for _, m := range s.Marks {
			if err == nil && 0x4001&m.Mask == m.Value && strings.Contains(m.Where, "firewall") {
				got = "0x4001"
			}
		}
		if got != c.want {
			t.Errorf("%s: %q, want %q (%v)", name, got, c.want, err)
		}
	}
}

// The netlink side is checked against this machine; the VM test does it with VLANs, rules
// and routes it makes.
func TestSnapshotOfThisMachine(t *testing.T) {
	r := &Router{ConfigDir: t.TempDir(), ProcDir: "/proc"}
	s, err := r.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, n := range s.Nets {
		found = found || n.Prefix == netip.MustParsePrefix("127.0.0.0/8")
	}
	if !found {
		t.Errorf("no loopback network in %+v", s.Nets)
	}
	r.NFT = "/bin/false"
	if _, err := r.Snapshot(context.Background()); err == nil {
		t.Error("the firewall could not be read, and that was passed over")
	}
}

// A table with our name and without our comment is someone else's, marks and all.
func TestTableOfSomeoneElse(t *testing.T) {
	var s Snapshot
	err := parseMarks(&s, "table inet oc_office {\n\tchain c {\n\t\tmeta mark 0x00000200 accept\n\t}\n}\ntable inet oc_office_limits {\n\tcomment \"made by openclash-office: 1 each, 2 together\"\n\tchain c {\n\t\tmeta mark 0x00014001 accept\n\t}\n}\n")
	if err != nil || len(s.Foreign) != 1 || s.Foreign[0] != "the firewall table inet oc_office" || len(s.Marks) != 1 || s.Marks[0].Value != 0x200 {
		t.Errorf("%+v %v", s, err)
	}
}
