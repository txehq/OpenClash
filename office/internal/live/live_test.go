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
	write(t, dir, "openclash", "config openclash 'config'\n\toption dns_port '7874'\n\toption fakeip_range '0'\n")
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
