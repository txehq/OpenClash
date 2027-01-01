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
		"dns:\n  \"fake\\u002dip-range\": 198.19.8.1/21\n":                           "",
		"proxies:\n  \"\\U0001F1E6 a\": 1\n":                                         "198.18.0.0/16",
		`dns: {"x": "#", "fake-ip-range": "198.19.8.1/21"}`:                          "",
		`dns: {"fake-ip-range": "198.19.8.1/21", "fake-ip-range": "198.19.16.1/21"}`: "",
		"dns:\n  ? fake-ip-range\n  : 198.19.8.1/21\n":                               "",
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
	parseMarks(&s, `
		ip protocol tcp meta mark set 0x00000162 counter
		meta mark & 0x0000ff00 == 0x00000100 accept
		ct mark 0x00000200 return
		meta mark 0x00000000 drop`)
	want := []Mark{{0x162, 0xffffffff, ""}, {0x100, 0xff00, ""}, {0x200, 0xffffffff, ""}}
	for i := range s.Marks {
		s.Marks[i].Where = ""
	}
	if !reflect.DeepEqual(s.Marks, want) {
		t.Errorf("%+v", s.Marks)
	}
}

func TestParseMarkSets(t *testing.T) {
	var s Snapshot
	parseMarks(&s, `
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
