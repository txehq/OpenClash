//go:build linux

package router

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/txehq/OpenClash/office/internal/backend"
	"github.com/txehq/OpenClash/office/internal/config"
)

// The ways out are the default routes, whatever they look like, and never a route of our own.
func TestUplinks(t *testing.T) {
	n := &Network{run: func(_ context.Context, _, _ string, args ...string) ([]byte, error) {
		if args[0] == "-6" {
			return []byte(`[{"dst":"default","gateway":"fe80::1","dev":"eth1"},{"dst":"2001:db8:7::/64","dev":"br-lan"},{"dst":"2000::/3","dev":"wg0"},
{"type":"unreachable","dst":"default","dev":"lo"},{"type":"multicast","dst":"ff00::/8","dev":"br-lan"}]`), nil
		}
		return []byte(`[{"type":"local","dst":"default","dev":"lo","table":"16385","protocol":"204"},{"dst":"default","gateway":"203.0.113.2","dev":"eth1"},
{"dst":"default","nexthops":[{"gateway":"198.51.100.1","dev":"wan2"},{"dev":"ppp0"}],"table":"2"},{"dst":"default","via":{"family":"inet6","host":"fe80::9"},"dev":"wan3"},
{"dst":"0.0.0.0/1","dev":"tun0"},{"dst":"128.0.0.0/1","dev":"tun0"},{"dst":"192.0.2.0/24","dev":"br-lan"},{"dst":"10.0.0.0/8","gateway":"10.0.0.9","dev":"br-lan"},
{"type":"blackhole","dst":"default","dev":"lo"}]`), nil
	}}
	got, err := n.uplinks(context.Background())
	want := map[string][]string{"ways": {`"ppp0"`, `"tun0"`, `"wg0"`}, "gates": {`"eth1" . 203.0.113.2`, `"wan2" . 198.51.100.1`},
		"gates6": {`"eth1" . fe80::1`, `"wan3" . fe80::9`}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("%v %v", got, err)
	}
}

// Rules are loaded again without losing a count, but changed numbers need new counters.
func TestLimitsScript(t *testing.T) {
	l := config.Default().Limits(65536)
	keep, fresh := limitsScript(0x4000, l, false), limitsScript(0x4000, l, true)
	if strings.Contains(keep, "delete") || !strings.Contains(keep, "flush table") || !strings.Contains(fresh, "\ndelete table inet oc_office_limits\n") {
		t.Error("loading the rules again must keep the counters, new numbers must not")
	}
	for _, w := range []string{"SHORT", "SPARE", "PART", "EACH_", "CORE", "MADE_BY"} {
		if strings.Contains(keep, w) {
			t.Errorf("%s was not filled in", w)
		}
	}
	for _, w := range []string{"ct count over 2048 ", "ct count over 256 ", "size 14336;", "size 2048;", "0x14001-0x140fe", madeBy + ": 2048 each, 32768 together"} {
		if !strings.Contains(keep, w) {
			t.Errorf("no %q", w)
		}
	}
}

// A check waits for no change, and many checks are one look at the router.
func TestInspectWaitsForNobody(t *testing.T) {
	n := onDisk(t, nil)
	n.turn <- struct{}{} // another engineer's network is being made, and that hangs
	var looks atomic.Int32
	n.run = func(_ context.Context, _, name string, args ...string) ([]byte, error) {
		switch name {
		case "ubus":
			looks.Add(1)
			return []byte("{}"), nil
		case "nft":
			return nil, &commandError{text: "Error: No such file or directory", err: errors.New("exit status 1")}
		}
		return []byte("[]"), nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	for range 50 {
		if _, err := n.recent(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if looks.Load() != 1 {
		t.Errorf("%d looks for 50 questions", looks.Load())
	}
	n.changes.Add(1)
	if _, err := n.recent(ctx); err != nil || looks.Load() != 2 {
		t.Errorf("after a change: %d looks, %v", looks.Load(), err)
	}
}

// The same list again touches nothing and waits for nobody.
func TestOfficeAccessAgain(t *testing.T) {
	n := onDisk(t, nil)
	office := `"office","elem":[{"concat":["192.168.7.5","tcp",443]}]`
	writes := 0
	n.run = func(_ context.Context, stdin, name string, args ...string) ([]byte, error) {
		switch {
		case stdin != "":
			writes++
			office = `"office","elem":[{"concat":["192.168.7.5","tcp",443]}]`
			return nil, nil
		case name == "nft" && args[0] == "-j":
			return []byte(`{"nftables":[{"set":{"name":` + office + `}}]}`), nil
		case name == "nft":
			return []byte("table"), nil
		case name == "ubus":
			return []byte("{}"), nil
		}
		return []byte("[]"), nil
	}
	ended := 0
	n.end = func(context.Context, func(flow) bool) error { ended++; return nil }
	list := []backend.AccessRule{{Address: "192.168.7.5", Protocol: "tcp", Port: 443}}
	if err := n.SetOfficeAccess(context.Background(), list); err != nil || ended != 1 {
		t.Fatal(err, ended)
	}
	n.turn <- struct{}{}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := n.SetOfficeAccess(ctx, list); err != nil || ended != 1 || writes != 0 {
		t.Errorf("the same again: %v, ended %d times, %d writes", err, ended, writes)
	}
	<-n.turn
	office = `"office"` // someone emptied it
	n.changes.Add(1)
	if err := n.SetOfficeAccess(context.Background(), list); err != nil || writes != 1 {
		t.Errorf("a list that was lost: %v, %d writes", err, writes)
	}
}

// What has our name but not our mark is someone else's.
func TestForeign(t *testing.T) {
	for what, c := range map[string]struct{ when, out string }{
		"interface oceng1":                       {"-j -d addr show dev oceng1", `[{"ifindex":9,"ifname":"oceng1","group":"default"}]`},
		"firewall table inet oc_office ":         {"-s -t list table inet oc_office", "table inet oc_office {\n}\n"},
		"firewall table inet oc_office_limits ":  {"-s -t list table inet oc_office_limits", "table inet oc_office_limits {\n}\n"},
		"route 172.27.0.0/16 in route table 163": {"-4 -j route show table 16385", `[{"dst":"172.27.0.0/16","dev":"br-lan","protocol":"static"}]`},
	} {
		n := onDisk(t, nil)
		n.run = func(_ context.Context, _, _ string, args ...string) ([]byte, error) {
			if strings.Join(args, " ") == c.when {
				return []byte(c.out), nil
			}
			return nil, &commandError{text: "does not exist", err: errors.New("exit status 1")}
		}
		if why, err := n.foreign(context.Background(), one); err != nil || !strings.Contains(why, what) {
			t.Errorf("%s: %q %v", what, why, err)
		}
	}
	l := linkInfo{Index: 9, Name: "oceng1", Group: "28515"}
	if !l.ours() {
		t.Error("our own interface is not known by its group")
	}
}
