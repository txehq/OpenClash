//go:build linux

package router

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/txehq/OpenClash/office/internal/backend"
	"github.com/txehq/OpenClash/office/internal/config"
	"github.com/txehq/OpenClash/office/internal/live"
)

var oneNumbers = live.OfficeNumbers{Marks: []uint32{base(one)}, Nets: []netip.Prefix{one.CIDR}}

// The ways out are the default routes, whatever they look like, and never a route of our own.
func TestUplinks(t *testing.T) {
	n := &Network{run: func(_ context.Context, _, _ string, args ...string) ([]byte, error) {
		if args[0] == "-6" {
			return []byte(`[{"dst":"default","gateway":"fe80::1","dev":"eth1"},{"dst":"2001:db8:7::/64","dev":"br-lan"},{"dst":"2000::/3","dev":"wg0"},
{"type":"unreachable","dst":"default","dev":"lo"},{"type":"multicast","dst":"ff00::/8","dev":"br-lan"}]`), nil
		}
		return []byte(`[{"type":"local","dst":"default","dev":"lo","table":"16385","protocol":"204"},{"dst":"default","gateway":"203.0.113.2","dev":"eth1"},
{"dst":"default","nexthops":[{"gateway":"198.51.100.1","dev":"wan2"},{"dev":"ppp0"}],"table":"2"},{"dst":"default","via":{"family":"inet6","host":"fe80::9"},"dev":"wan3"},
{"dst":"0.0.0.0/1","dev":"tun0"},{"dst":"128.0.0.0/1","dev":"tun0"},{"dst":"192.0.2.0/24","dev":"br-lan"},{"dst":"10.0.0.0/8","gateway":"10.0.0.9","dev":"br-lan"},{"dst":"198.51.100.7","gateway":"203.0.113.2","dev":"eth1"},{"type":"throw","dst":"100.64.0.0/10","table":"354"},
{"type":"blackhole","dst":"default","dev":"lo"}]`), nil
	}}
	got, err := n.uplinks(context.Background())
	want := map[string][]string{"ways": {`"ppp0"`, `"tun0"`, `"wg0"`}, "gates": {`"eth1" . 203.0.113.2`, `"wan2" . 198.51.100.1`},
		"gates6": {`"eth1" . fe80::1`, `"wan3" . fe80::9`}, "inside": {"10.0.0.0/8", "192.0.2.0/24", "198.51.100.7"}, "inside6": {"2001:db8:7::/64", "ff00::/8"}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("%v %v", got, err)
	}
}

// Routes that cannot be read: no way out.
func TestNoUplinksWithoutRoutes(t *testing.T) {
	n := onDisk(t, nil)
	n.look = make(chan struct{}, 1)
	k := &fakeSets{comment: madeBy, sets: map[string][]string{"ways": {"ppp0"}, "gates": {"eth1 . 203.0.113.2"}, "gates6": nil, "inside": {"10.0.0.0/8"}}}
	for what, routes := range map[string]string{"garbage": "x", "a strange route": `[{"dst":"here","dev":"eth1"}]`} {
		k.sets["gates"] = []string{"eth1 . 203.0.113.2"}
		n.run = func(ctx context.Context, in, name string, args ...string) ([]byte, error) {
			if name == "ip" {
				return []byte(routes), nil
			}
			return k.run(ctx, in, name, args...)
		}
		if err := n.ensureUplinks(context.Background()); err == nil || len(k.sets["ways"])+len(k.sets["gates"]) != 0 || len(k.sets["inside"]) != 1 {
			t.Errorf("%s: %v %v", what, err, k.sets)
		}
	}
	if len(n.look) != 1 {
		t.Error("nobody looks again")
	}
}

func TestMerge(t *testing.T) {
	var in []netip.Prefix
	for _, p := range []string{"10.1.0.0/16", "10.0.0.0/8", "11.0.0.0/8", "192.0.2.128/25", "192.0.2.0/25", "192.0.3.0/24", "1.0.0.0/8", "2.0.0.0/8", "192.0.2.7/32"} {
		in = append(in, netip.MustParsePrefix(p))
	}
	if got := fmt.Sprint(merge(in)); got != "[1.0.0.0/8 2.0.0.0/8 10.0.0.0/7 192.0.2.0/23]" {
		t.Error(got)
	}
	if got := fmt.Sprint(merge([]netip.Prefix{netip.MustParsePrefix("0.0.0.0/1"), netip.MustParsePrefix("128.0.0.0/2"), netip.MustParsePrefix("192.0.0.0/2")})); got != "[0.0.0.0/0]" {
		t.Error(got)
	}
}

// Protocol 204 alone makes nothing ours.
func TestOfficeRules(t *testing.T) {
	var all []map[string]any
	for _, r := range append(wantRules(one), wantBarrier(one)...) {
		b, _ := json.Marshal(r)
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		for k, v := range m { // ip leaves out what is not there
			if v == "" || v == 0.0 {
				delete(m, k)
			}
		}
		all = append(all, m)
	}
	if got, err := sortRules(all, oneNumbers); err != nil || !sameSet(got["oceng1"], wantRules(one)) || !sameSet(got[toNet(one)], wantBarrier(one)) {
		t.Errorf("our own: %v %v", got, err)
	}
	change := func(i int, k string, v any) {
		m := maps.Clone(all[i])
		if m[k] = v; v == nil {
			delete(m, k)
		}
		if got, _ := sortRules([]map[string]any{m}, oneNumbers); len(got) != 0 {
			t.Errorf("taken for ours: %v", m)
		}
	}
	for i := range all {
		change(i, "priority", 7.0)
		change(i, "src", "192.0.2.0")
		change(i, "oif", "eth1")
		change(i, "not", "")
	}
	change(0, "fwmark", "0x5001")
	change(0, "table", "100")
	change(0, "iif", "br-lan")
	change(2, "iif", nil)
	change(3, "dst", "192.0.2.0")
	change(4, "fwmark", nil)
	change(5, "dstlen", 16.0)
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
	for _, w := range []string{"iifname . ct id & 0x3 ct count over 512 ", "meta mark . ct id & 0x7 ct count over 576 ", "ct id & 0x3f ct count over 256 ", "size 14336;", "size 2048;", "0x14001-0x140fe", madeBy + ": 2048 each, 32768 together"} {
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
	k := &fakeSets{comment: madeBy, sets: map[string][]string{"office": {"192.168.7.5 . tcp . 443"}}}
	n.run = k.run
	ended := 0
	n.end = func(context.Context, func(flow) ending) error { ended++; return nil }
	list := []backend.AccessRule{{Address: "192.168.7.5", Protocol: "tcp", Port: 443}}
	if err := n.SetOfficeAccess(context.Background(), list); err != nil || ended != 1 {
		t.Fatal(err, ended)
	}
	n.turn <- struct{}{}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := n.SetOfficeAccess(ctx, list); err != nil || ended != 1 || len(k.scripts) != 0 {
		t.Errorf("the same again: %v, ended %d times, %q", err, ended, k.scripts)
	}
	<-n.turn
	k.sets["office"] = nil // someone emptied it
	n.changes.Add(1)
	if err := n.SetOfficeAccess(context.Background(), list); err != nil || len(k.scripts) != 2 {
		t.Errorf("a list that was lost: %v, %q", err, k.scripts)
	}
}

// As ip lists them on OpenWrt 24.10.
const (
	ourDefault = `{"type":"local","dst":"default","dev":"lo","protocol":"204","scope":"host","flags":[]}`
	ourThrow   = `{"type":"throw","dst":"10.40.1.0/24","protocol":"204","flags":[]}`
)

// A route that differs from ours in anything is someone else's, and stays when ours go.
func TestOfficeRoutes(t *testing.T) {
	listed := ""
	var deleted []string
	n := &Network{run: func(_ context.Context, _, _ string, args ...string) ([]byte, error) {
		switch line := strings.Join(args, " "); {
		case strings.Contains(line, "route show"):
			return []byte("[" + listed + "]"), nil
		case strings.Contains(line, "route del"):
			deleted = append(deleted, line)
		case strings.Contains(line, "rule show"):
			return []byte("[]"), nil
		}
		return nil, nil
	}}
	remove := func(list ...string) error {
		listed, deleted = strings.Join(list, ","), nil
		return n.removeRoutes(context.Background(), oneNumbers, one.Table)
	}
	if err := remove(ourDefault, ourThrow); err != nil || len(deleted) != 2 {
		t.Fatalf("our own: %v %q", err, deleted)
	}
	if routes, _ := n.routes(context.Background(), fmt.Sprint(one.Table)); !sameSet(routes[fmt.Sprint(one.Table)], wantRoutes(one)) {
		t.Errorf("our own are not what we want: %v", routes)
	}
	for _, more := range []string{`"metric":100`, `"tos":"0x10"`, `"prefsrc":"10.0.0.1"`, `"metrics":[{"mtu":1400}]`, `"scope":"link"`, `"gateway":"10.0.0.1"`} {
		for _, r := range []string{ourDefault, ourThrow} {
			other := strings.Replace(r, `"flags"`, more+`,"flags"`, 1)
			if more == `"scope":"link"` {
				other = strings.Replace(strings.Replace(r, `"scope":"host",`, "", 1), `"flags"`, more+`,"flags"`, 1)
			}
			if err := remove(other); err != nil || len(deleted) != 0 {
				t.Errorf("deleted for %s: %q %v", other, deleted, err)
			}
			if err := remove(r, other); err != nil || len(deleted) != 1 {
				t.Errorf("ours and then %s: %q %v", other, deleted, err)
			}
			// The kernel deletes the first that fits, and no command can say "without a source address".
			err := remove(other, r)
			if tos := strings.HasPrefix(more, `"tos"`); tos && (err != nil || len(deleted) != 1) || !tos && (err == nil || len(deleted) != 0) {
				t.Errorf("%s before ours: %q %v", other, deleted, err)
			}
		}
	}
}

// What has our name but not our mark is someone else's.
func TestForeign(t *testing.T) {
	for what, c := range map[string]struct{ when, out string }{
		"interface oceng1":                                {"-j -d addr show", `[{"ifindex":9,"ifname":"oceng1","group":"default"}]`},
		"interface oceng99 ":                              {"-j -d addr show", `[{"ifindex":9,"ifname":"oceng99","group":"default"}]`},
		"policy rule with priority 399":                   {"-4 -j rule show", `[{"priority":399,"src":"all","table":"7","protocol":"204"}]`},
		"firewall table inet oc_office ":                  {"-s -t list table inet oc_office", "table inet oc_office {\n}\n"},
		"firewall table inet oc_office_limits ":           {"-s -t list table inet oc_office_limits", "table inet oc_office_limits {\n}\n"},
		"route 172.27.0.0/16 in route table 163":          {"-4 -j route show table 16385", `[{"dst":"172.27.0.0/16","dev":"br-lan","protocol":"static"}]`},
		"route default in route table 16385 (metric 100)": {"-4 -j route show table 16385", `[` + ourDefault + `,{"type":"local","dst":"default","dev":"lo","protocol":"204","scope":"host","metric":100,"flags":[]}]`},
	} {
		n := onDisk(t, nil)
		n.run = func(_ context.Context, _, _ string, args ...string) ([]byte, error) {
			if strings.Join(args, " ") == c.when {
				return []byte(c.out), nil
			}
			if slices.Contains(args, "rule") {
				return []byte("[]"), nil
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

// Both tables come in one step, so there is no moment with one and without the other.
func TestBothTablesAtOnce(t *testing.T) {
	n := onDisk(t, map[string]string{"proc/netfilter/nf_conntrack_max": "65536\n"})
	have := map[string]string{}
	var scripts []string
	n.run = func(_ context.Context, stdin, _ string, args ...string) ([]byte, error) {
		if stdin == "" {
			if l := have[args[len(args)-1]]; l != "" {
				return []byte(l), nil
			}
			return nil, &commandError{text: "No such file or directory", err: errors.New("exit status 1")}
		}
		scripts = append(scripts, stdin)
		for _, name := range []string{table, limitsTable} {
			if _, rest, ok := strings.Cut(stdin, "add table inet "+name+" { comment \""); ok {
				comment, _, _ := strings.Cut(rest, `"`)
				have[name] = "table inet " + name + " {\n\tcomment \"" + comment + "\"\n}\n"
			}
		}
		return nil, nil
	}
	p := Portal{Control: 20000}
	both := func(s string) bool {
		return strings.Contains(s, "chain engineer {") && strings.Contains(s, "chain again {")
	}
	if err := n.ensureTables(context.Background(), one, p); err != nil || len(scripts) != 2 || strings.Contains(scripts[0], "chain") || !both(scripts[1]) {
		t.Fatalf("%v %q", err, scripts)
	}
	if err := n.ensureTables(context.Background(), one, p); err != nil || len(scripts) != 2 {
		t.Errorf("a second time: %v, %d", err, len(scripts))
	}
	p.Port = 1 // another rule in the one, another number in the other
	if err := os.WriteFile(filepath.Join(n.ProcDir, "netfilter", "nf_conntrack_max"), []byte("131072"), 0o644); err != nil {
		t.Fatal(err)
	}
	p.Enabled = true
	if err := n.ensureTables(context.Background(), one, p); err != nil || len(scripts) != 3 || !both(scripts[2]) || !strings.Contains(scripts[2], "delete table inet "+limitsTable) {
		t.Errorf("%v, %d", err, len(scripts))
	}
}
