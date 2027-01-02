//go:build linux

// Package router is the real backend.Network and backend.Gate: an engineer's VLAN interface,
// policy rules and DHCP server, and the table inet oc_office that decides what may pass.
//
// None of it is in the router's configuration. After a boot there is no engineer interface, and
// frames of an engineer's VLAN reach nothing, until the daemon makes one: the table first, then
// the policy rules, then the address. Existing bridges, firewall4 and the router's own dnsmasq
// are never restarted or reloaded.
//
// Two things block independently: the table, and the policy rules. The last rule of each
// interface is "prohibit", so a packet without a mark of the table has no route at all. The same
// holds for a packet from elsewhere to an engineer's network. What the router itself sends there, and
// answers that the table has passed, go by the router's own routes: while the interface is down or gone,
// only the table keeps them from the default route.
package router

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/txehq/OpenClash/office/internal/backend"
	"github.com/txehq/OpenClash/office/internal/config"
	"github.com/txehq/OpenClash/office/internal/live"
	"github.com/txehq/OpenClash/office/internal/numbering"
	"github.com/txehq/OpenClash/office/internal/uci"
)

type alloc = numbering.Alloc

// Priorities of the policy rules of an engineer interface.
const (
	prefCore   = 401 // the engineer's mark: to the sockets of the core
	prefPassed = 402 // what the table has passed: as the router routes everything
	prefStop   = 403 // everything else: no route
	prefOwn    = 404 // to the engineer, from the router itself
	prefReply  = 405 // to the engineer, what the table has passed
	prefShut   = 406 // to the engineer, everything else: no route
)

// Network is backend.Network.
type Network struct {
	ConfigDir string // /etc/config
	RunDir    string // kept in memory: gone after a boot, as the networks are
	FW4Dir    string // where fw4 takes rules of packages for the start of its chains
	FW4Lock   string
	SysDir    string // /sys/class/net
	ProcDir   string // /proc/sys/net

	run  func(ctx context.Context, stdin, name string, args ...string) ([]byte, error)
	end  func(ctx context.Context, how func(flow) ending) error
	turn chan struct{} // one change at a time; never taken by the gate

	office []string // the allow-list as set elements, for a table that has to be made again
	// entries taken off the list whose connections may not have ended yet; swept is false until
	// that was done once, because an earlier daemon may have been cut off in between
	dropped map[string]bool
	swept   bool

	settled   atomic.Pointer[[]string] // the list that SetOfficeAccess last finished
	noOffload func() error             // addNeverOffload; tests replace it
	ways      sync.Mutex               // for the sets of uplinks.go only
	look      chan struct{}            // tells Watch to look at the routes again soon
	changes   atomic.Int64             // counts the changes this makes, for seen
	seen      struct {
		sync.Mutex
		*reading
	}
}

// New makes both parts for this router.
func New() (*Network, *Gate) {
	n := &Network{ConfigDir: "/etc/config", RunDir: "/var/run/oc-office/net", FW4Dir: "/usr/share/nftables.d/chain-pre",
		FW4Lock: "/var/run/fw4.lock", SysDir: "/sys/class/net", ProcDir: "/proc/sys/net",
		run: command, end: endFlows, noOffload: addNeverOffload, turn: make(chan struct{}, 1), look: make(chan struct{}, 1)}
	g := NewGate(func() Portal { p, _ := n.portal(); return p })
	g.theirs = n.theirs
	return n, g
}

// commandError keeps the program's own words.
type commandError struct {
	what, text string
	err        error
}

func (e *commandError) Error() string { return fmt.Sprintf("%s: %v: %s", e.what, e.err, e.text) }
func (e *commandError) Unwrap() error { return e.err }

func command(ctx context.Context, stdin, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	cmd.Stdin = strings.NewReader(stdin)
	cmd.WaitDelay = time.Second
	var out, text bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &text
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		t := strings.TrimSpace(text.String())
		if len(t) > 500 {
			t = t[:500]
		}
		return out.Bytes(), &commandError{name + " " + strings.Join(args, " "), t, err}
	}
	return out.Bytes(), nil
}

// isAbsent: nft, ip or the kernel says that the thing is not there.
func isAbsent(err error) bool {
	var c *commandError
	return errors.As(err, &c) && (strings.Contains(c.text, "No such file or directory") || strings.Contains(c.text, "does not exist") ||
		strings.Contains(c.text, "No such process") || strings.Contains(c.text, "Cannot find device"))
}

func (n *Network) lock(ctx context.Context) (func(), error) {
	select {
	case n.turn <- struct{}{}:
		n.changes.Add(1)
		return func() { n.changes.Add(1); <-n.turn }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func off(v string) bool { return slices.Contains([]string{"0", "no", "off", "false", "disabled"}, v) }

var goodHost = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]{0,251}[A-Za-z0-9])?$`)

// portal reads the section portal, and the portal's name from the section office. What cannot be used turns the portal off.
func (n *Network) portal() (Portal, error) {
	c, _, err := config.Load(filepath.Join(n.ConfigDir, "oc-office"))
	if errors.Is(err, os.ErrNotExist) {
		return Portal{Control: c.PortBase}, nil
	}
	if err != nil {
		return Portal{}, err
	}
	sections, err := uci.Load(filepath.Join(n.ConfigDir, "oc-office"))
	if err != nil {
		return Portal{}, err
	}
	p := Portal{Port: 19443, HTTPPort: 19080, DNS: 19053, Control: c.PortBase}
	for _, s := range sections {
		if s.Type == "office" {
			p.Host = s.Get("portal_host", "")
		}
		if s.Type != "portal" {
			continue
		}
		p.Enabled = s.Get("enabled", "0") == "1"
		for _, o := range []struct {
			name string
			to   *int
		}{{"port", &p.Port}, {"http_port", &p.HTTPPort}, {"dns_port", &p.DNS}} {
			if v := s.Get(o.name, ""); v != "" {
				port, err := strconv.Atoi(v)
				if err != nil || port < 1024 || port > 65535 {
					return Portal{}, &backend.Error{Message: o.name + " of the portal must be a port from 1024 to 65535"}
				}
				*o.to = port
			}
		}
	}
	if p.Host != "" && !goodHost.MatchString(p.Host) {
		return Portal{}, &backend.Error{Message: "portal_host is not a name"}
	}
	if p.Port == p.HTTPPort || p.Port == p.DNS || p.HTTPPort == p.DNS {
		return Portal{}, &backend.Error{Message: "the ports of the portal must differ"}
	}
	return p, nil
}

// parent is the bridge of the LAN, which the access points are on.
func (n *Network) parent() (string, error) {
	dev := "br-lan"
	sections, err := uci.Load(filepath.Join(n.ConfigDir, "network"))
	if err != nil {
		return "", err
	}
	for _, s := range sections {
		if s.Type == "interface" && s.Name == "lan" {
			dev = s.Get("device", dev)
		}
	}
	if b, err := os.ReadFile(filepath.Join(n.SysDir, dev, "bridge", "vlan_filtering")); err == nil && strings.TrimSpace(string(b)) != "0" {
		return "", &backend.Error{Message: "the LAN bridge " + dev + " filters VLANs: the engineer networks need a bridge that does not"}
	}
	if _, err := os.Stat(filepath.Join(n.SysDir, dev)); err != nil {
		return "", &backend.Error{Message: "the LAN interface " + dev + " is not there"}
	}
	return dev, nil
}

// Ensure implements backend.Network.
func (n *Network) Ensure(ctx context.Context, a alloc) error {
	if a.Slot < 1 || a.Slot > maxSlot || a.Iface != fmt.Sprint(ifacePrefix, a.Slot) || a.Mark&(passBit|coreBit) != 0 {
		return errors.New("this allocation cannot have a network")
	}
	unlock, err := n.lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	// everything that can refuse comes before the first change
	if err := n.fw4Refusal(); err != nil {
		return err
	}
	portal, err := n.portal()
	if err != nil {
		return err
	}
	parent, err := n.parent()
	if err != nil {
		return err
	}
	if why, err := n.foreign(ctx, a); err != nil {
		return err
	} else if why != "" {
		return &backend.Error{Message: why}
	}
	// a VLAN that someone else has is refused here by the kernel; down and without an address,
	// the interface does nothing yet
	index, err := n.ensureLink(ctx, a, parent)
	if err != nil {
		return err
	}
	if err := n.ensureTables(ctx, a, portal); err != nil {
		return err
	}
	if err := n.ensureUplinks(ctx); err != nil {
		return err
	}
	if err := n.ensureElements(ctx, a); err != nil {
		return err
	}
	if err := n.ensureRoutes(ctx, a); err != nil {
		return err
	}
	if err := n.openFW4(ctx, passMark(a)); err != nil {
		return err
	}
	if err := n.ensureAddress(ctx, a); err != nil {
		return err
	}
	if err := n.startDHCP(ctx, a, n.dhcpConfig(a, index, portal)); err != nil {
		return err
	}
	now, err := n.read(ctx)
	if err != nil {
		return err
	}
	why, err := n.wrong(now, a)
	if err == nil && why != "" {
		err = errors.New("the network is not as it should be: " + why)
	}
	return err
}

// Inspect implements backend.Network. It waits for no change that runs, whoever's network that is
// for. Everybody's state is read at once, and calls within two seconds share what was read, so to ask
// for all engineers costs little more than to ask for one.
func (n *Network) Inspect(ctx context.Context, a alloc) (bool, error) {
	now, err := n.recent(ctx)
	if err != nil {
		return false, err
	}
	why, err := n.wrong(now, a)
	return err == nil && why == "", err
}

// state is what the router has, for all engineers.
type state struct {
	links       map[string]linkInfo
	own         live.OfficeNumbers
	rules       []map[string]any
	ourRules    map[string][]policyRule // those of rules that are ours, as policyRules lists them
	routes      map[string][]route
	table, caps string // the two tables as nft lists them
	sets        map[string][]string
	fw4         map[string]fw4Live
	dhcp        map[string]procdInstance
}

// reading is one read of the state, which may still go on.
type reading struct {
	done    chan struct{}
	change  int64 // what Network.changes was before it
	ended   time.Time
	state   *state
	failure error
}

// recent is a state that was read after the last change of this program and at most two seconds ago.
func (n *Network) recent(ctx context.Context) (*state, error) {
	n.seen.Lock()
	r := n.seen.reading
	fresh := r != nil && r.change == n.changes.Load()
	if fresh {
		select {
		case <-r.done:
			fresh = r.failure == nil && time.Since(r.ended) < 2*time.Second
		default:
		}
	}
	if !fresh {
		r = &reading{done: make(chan struct{}), change: n.changes.Load()}
		n.seen.reading = r
		go func() { // not with ctx: others may wait for it as well
			own, cancel := context.WithTimeout(context.Background(), 9*time.Second)
			defer cancel()
			r.state, r.failure = n.read(own)
			r.ended = time.Now()
			close(r.done)
		}()
	}
	n.seen.Unlock()
	select {
	case <-r.done:
		return r.state, r.failure
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (n *Network) read(ctx context.Context) (*state, error) {
	s := &state{fw4: map[string]fw4Live{}}
	var err error
	if s.links, err = n.links(ctx); err != nil {
		return nil, err
	}
	if s.table, err = n.listed(ctx, table); err != nil {
		return nil, err
	}
	if s.caps, err = n.listed(ctx, limitsTable); err != nil {
		return nil, err
	}
	if s.sets, err = n.sets(ctx); err != nil {
		return nil, err
	}
	if s.rules, err = n.rawRules(ctx); err != nil {
		return nil, err
	}
	if s.own, err = n.numbers(s.links, s.sets); err != nil {
		return nil, err
	}
	if s.ourRules, err = sortRules(s.rules, s.own); err != nil {
		return nil, err
	}
	if s.routes, err = n.routes(ctx, "all"); err != nil {
		return nil, err
	}
	for _, c := range fw4Chains(0) {
		var l fw4Live
		if l.rules, l.loaded, err = n.liveFW4(ctx, c.name); err != nil {
			return nil, err
		}
		s.fw4[c.name] = l
	}
	s.dhcp, err = n.dhcpInstances(ctx)
	return s, err
}

// wrong names the first thing that is not as Ensure leaves it.
func (n *Network) wrong(now *state, a alloc) (string, error) {
	portal, err := n.portal()
	if err != nil {
		return "", err
	}
	parent, err := n.parent()
	if err != nil {
		return "", err
	}
	l := now.links[a.Iface]
	if !l.right(a, parent) || !slices.Contains(l.Flags, "UP") || len(l.Addrs) != 1 || l.Addrs[0] != a.Gateway.String()+"/24" || !n.noIPv6(a.Iface) {
		return "the interface", nil
	}
	if !n.tableRight(table, script(base(a), portal), now.table) {
		return "the firewall table", nil
	}
	caps, err := n.limits()
	if err != nil {
		return "", err
	}
	if !n.tableRight(limitsTable, limitsScript(base(a), caps, false), now.caps) {
		return "the limits of connections", nil
	}
	if del, add := elementChanges(now.sets, a); len(del)+len(add) > 0 {
		return "an entry of the firewall table", nil
	}
	if !sameSet(now.ourRules[a.Iface], wantRules(a)) || !sameSet(now.ourRules[toNet(a)], wantBarrier(a)) {
		return "a policy rule", nil
	}
	if why := overtakes(now.rules, a, now.own); why != "" {
		return why, nil
	}
	if !sameSet(now.routes[fmt.Sprint(a.Table)], wantRoutes(a)) {
		return "the route table", nil
	}
	if !n.fw4Right(now.fw4, passMark(a)) {
		return "the rules in firewall4", nil
	}
	if !n.dhcpRight(now.dhcp, a, n.dhcpConfig(a, l.Index, portal)) {
		return "the DHCP server", nil
	}
	return "", nil
}

// Devices counts the devices that are connected: those with an address in the engineer's network
// whose frames the LAN bridge has seen within its ageing time, 5 minutes as OpenWrt sets it. It
// sends nothing and waits for no other work.
func (n *Network) Devices(ctx context.Context, a alloc) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	parent, err := n.parent()
	if err != nil {
		return 0, err
	}
	seen, err := n.bridgeMACs(parent)
	if err != nil {
		return 0, err
	}
	out, err := n.run(ctx, "", "ip", "-4", "-j", "neigh", "show", "dev", a.Iface)
	if err != nil {
		return 0, err
	}
	var list []struct {
		MAC string `json:"lladdr"`
	}
	if len(bytes.TrimSpace(out)) > 0 {
		if err := json.Unmarshal(out, &list); err != nil {
			return 0, fmt.Errorf("read the neighbours on %s: %w", a.Iface, err)
		}
	}
	here := map[string]bool{}
	for _, d := range list {
		if seen[d.MAC] {
			here[d.MAC] = true
		}
	}
	return len(here), nil
}

// bridgeMACs lists the addresses a bridge has learned (struct __fdb_entry of linux/if_bridge.h).
func (n *Network) bridgeMACs(bridge string) (map[string]bool, error) {
	b, err := os.ReadFile(filepath.Join(n.SysDir, bridge, "brforward"))
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for ; len(b) >= 16; b = b[16:] {
		if b[7] == 0 { // not an address of the router itself
			out[net.HardwareAddr(b[:6]).String()] = true
		}
	}
	return out, nil
}

// Remove implements backend.Network.
func (n *Network) Remove(ctx context.Context, a alloc) error {
	if a.Iface == "" {
		return nil
	}
	unlock, err := n.lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	sets, err := n.sets(ctx)
	if err != nil {
		return err
	}
	own, err := n.numbers(nil, sets, a)
	if err != nil {
		return err
	}
	theirs := n.theirs(a.Iface)
	// the interface first: from here on nothing of it arrives
	if err := n.removeLink(ctx, a.Iface); err != nil {
		return err
	}
	if err := n.stopDHCP(ctx, a.Iface); err != nil {
		return err
	}
	if !theirs { // then this network was never made, and the connections are not an engineer's
		if err := n.end(ctx, allGone(func(f flow) bool { return a.CIDR.Contains(f.src) })); err != nil {
			return err
		}
	}
	if err := n.removeRoutes(ctx, own, a.Table, a.Iface, toNet(a)); err != nil {
		return err
	}
	if sets == nil {
		return n.closeShared(ctx)
	}
	var script strings.Builder
	for _, set := range sortedKeys(sets) {
		for _, e := range sets[set] {
			if belongs(a, set, e) {
				fmt.Fprintf(&script, "delete element inet %s %s { %s }\n", table, set, e)
			}
		}
	}
	if script.Len() > 0 {
		if _, err := n.run(ctx, script.String(), "nft", "-f", "-"); err != nil {
			return err
		}
	}
	if err := n.forgetCounts(ctx, a); err != nil {
		return err
	}
	if sets, err = n.sets(ctx); err != nil {
		return err
	}
	if len(sets["src"]) == 0 {
		return n.closeShared(ctx)
	}
	return nil
}

// closeShared removes what all networks share: first what lets through, then the table.
func (n *Network) closeShared(ctx context.Context) error {
	if err := n.closeFW4(ctx); err != nil {
		return err
	}
	for _, name := range []string{table, limitsTable} {
		if l, err := n.listed(ctx, name); err != nil {
			return err
		} else if l == "" || !ourTable(l) {
			continue
		}
		if _, err := n.run(ctx, "", "nft", "delete", "table", "inet", name); err != nil && !isAbsent(err) {
			return err
		}
	}
	for _, pattern := range []string{"*.json", ifacePrefix + "*.conf", ifacePrefix + "*.pid", ifacePrefix + "*.leases", "*.new"} {
		files, _ := filepath.Glob(filepath.Join(n.RunDir, pattern))
		for _, f := range files {
			if err := os.Remove(f); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
	}
	_ = os.Remove(n.RunDir) // stays when something else is in it
	return nil
}

// Off removes every engineer network, whoever it belongs to: the office network was turned off,
// or the package goes. It needs no state of the daemon.
func (n *Network) Off(ctx context.Context) error {
	unlock, err := n.lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	names := map[string]bool{}
	links, err := n.links(ctx)
	if err != nil {
		return err
	}
	for name, l := range links {
		if l.ours() {
			names[name] = true
		}
	}
	sets, err := n.sets(ctx)
	if err != nil {
		return err
	}
	own, err := n.numbers(links, sets)
	if err != nil {
		return err
	}
	rules, err := n.policyRules(ctx, own)
	if err != nil {
		return err
	}
	for i := range rules {
		if ours(i) {
			names[i] = true
		}
	}
	dhcp, err := n.dhcpInstances(ctx)
	if err != nil {
		return err
	}
	for i := range dhcp {
		names[i] = true
	}
	for _, i := range sortedKeys(names) {
		if err := n.removeLink(ctx, i); err != nil {
			return err
		}
		if err := n.stopDHCP(ctx, i); err != nil {
			return err
		}
		var tab uint32
		for _, r := range rules[i] {
			if r.Priority == prefCore {
				if t, err := strconv.ParseUint(r.Table, 10, 32); err == nil {
					tab = uint32(t)
				}
			}
		}
		if err := n.removeRoutes(ctx, own, tab, i); err != nil {
			return err
		}
	}
	for key := range rules {
		if strings.HasPrefix(key, toNetPrefix) {
			if err := n.removeRoutes(ctx, own, 0, key); err != nil {
				return err
			}
		}
	}
	if nets := prefixes(sets["cidrs"]); len(nets) > 0 {
		if err := n.end(ctx, allGone(func(f flow) bool { return inAny(nets, f.src) })); err != nil {
			return err
		}
	}
	return n.closeShared(ctx)
}

var _ backend.Network = (*Network)(nil)
var _ backend.Gate = (*Gate)(nil)

var oursName = regexp.MustCompile(`^` + ifacePrefix + `[1-9][0-9]{0,2}$`)

func ours(iface string) bool { return oursName.MatchString(iface) }

// theirs: the interface is there and someone else made it.
func (n *Network) theirs(iface string) bool {
	b, err := os.ReadFile(filepath.Join(n.SysDir, iface, "netdev_group"))
	if err != nil {
		return false
	}
	g, err := strconv.ParseUint(strings.TrimSpace(string(b)), 0, 32)
	return err != nil || g != linkGroup
}

// numbers says which numbers a policy rule or route of ours can have: those of the settings, of what
// there is, and of these allocations.
func (n *Network) numbers(links map[string]linkInfo, sets map[string][]string, more ...alloc) (live.OfficeNumbers, error) {
	c, _, err := config.Load(filepath.Join(n.ConfigDir, "oc-office"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return live.OfficeNumbers{}, err
	}
	o := live.OfficeNumbers{Marks: []uint32{c.MarkBase}, Nets: append([]netip.Prefix{c.CIDRBase}, prefixes(sets["cidrs"])...)}
	for _, l := range links {
		if l.ours() {
			for _, p := range prefixes(l.Addrs) {
				o.Nets = append(o.Nets, p.Masked())
			}
		}
	}
	for _, e := range sets["to_mark"] {
		iface, mark, _ := strings.Cut(e, " : ")
		if m, err := strconv.ParseUint(mark, 0, 32); err == nil && live.OfficeSlot(iface) != 0 && uint32(m) > live.OfficeSlot(iface) {
			o.Marks = append(o.Marks, uint32(m)-live.OfficeSlot(iface))
		}
	}
	for _, a := range more {
		o.Marks, o.Nets = append(o.Marks, base(a)), append(o.Nets, a.CIDR)
	}
	slices.Sort(o.Marks)
	o.Marks = slices.Compact(o.Marks)
	return o, nil
}

func prefixes(list []string) (out []netip.Prefix) {
	for _, e := range list {
		if p, err := netip.ParsePrefix(e); err == nil {
			out = append(out, p)
		}
	}
	return out
}

func inAny(nets []netip.Prefix, a netip.Addr) bool {
	return slices.ContainsFunc(nets, func(p netip.Prefix) bool { return p.Contains(a) })
}

// settle is more than a packet needs on its way through the kernel.
const settle = 50 * time.Millisecond

// SetOfficeAccess implements backend.Network.
func (n *Network) SetOfficeAccess(ctx context.Context, list []backend.AccessRule) error {
	want := make([]string, 0, len(list))
	for _, r := range list {
		ip, err := netip.ParseAddr(r.Address)
		if err != nil || !ip.Is4() || r.Protocol != "tcp" && r.Protocol != "udp" || r.Port < 1 || r.Port > 65535 {
			return &backend.Error{Message: fmt.Sprintf("an office service needs an IPv4 address, tcp or udp, and a port: %s %s %d", r.Address, r.Protocol, r.Port)}
		}
		want = append(want, fmt.Sprintf("%s . %s . %d", ip, r.Protocol, r.Port))
	}
	sort.Strings(want)
	want = slices.Compact(want)
	// asked for again and again: when the list is in place, nothing is touched and nobody waited for
	if done := n.settled.Load(); done != nil && slices.Equal(*done, want) {
		if now, err := n.recent(ctx); err != nil {
			return err
		} else if now.sets == nil || slices.Equal(now.sets["office"], want) && len(now.sets["joining"]) == 0 {
			return nil
		}
	}
	unlock, err := n.lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	n.settled.Store(nil)
	sets, err := n.sets(ctx)
	if err != nil {
		return err
	}
	if sets != nil {
		if n.dropped == nil {
			n.dropped = map[string]bool{}
		}
		for _, e := range sets["office"] {
			n.dropped[e] = true
		}
		for _, e := range want {
			delete(n.dropped, e)
		}
		// What is new on the list may have connections that went to the core until now. They would go
		// on past it, without the mark that keeps them from being offloaded. So such a service is
		// shut until they are ended, and stays shut when this is cut off: the set says so.
		var joining []string
		for _, e := range want {
			if !slices.Contains(sets["office"], e) || slices.Contains(sets["joining"], e) {
				joining = append(joining, e)
			}
		}
		if !slices.Equal(sets["office"], want) || !slices.Equal(sets["joining"], joining) {
			script := "flush set inet " + table + " office\nflush set inet " + table + " joining\n"
			for set, l := range map[string][]string{"office": want, "joining": joining} {
				if len(l) > 0 {
					script += "add element inet " + table + " " + set + " { " + strings.Join(l, ", ") + " }\n"
				}
			}
			if _, err := n.run(ctx, script, "nft", "-f", "-"); err != nil {
				return err
			}
			if sets, err = n.sets(ctx); err != nil {
				return err
			}
			if !slices.Equal(sets["office"], want) || !slices.Equal(sets["joining"], joining) {
				return errors.New("the firewall does not have the new list of office services")
			}
		}
		nets := prefixes(sets["cidrs"])
		// TCP that was not redirected to the core can only be an office connection, whatever its
		// address. UDP to the core looks the same as UDP to an office service, so only what was on
		// the list is ended. The first time everything is. The core's UDP goes on by itself: its next packet
		// makes the same connection again, so these end once. A packet that the old rules let through may not
		// be in the kernel's list yet. That takes it microseconds.
		select {
		case <-time.After(settle):
		case <-ctx.Done():
			return ctx.Err()
		}
		if err := n.end(ctx, func(f flow) ending {
			name := map[int]string{6: "tcp", 17: "udp"}[f.proto]
			service := fmt.Sprintf("%s . %s . %d", f.dst, name, f.dstPort)
			switch {
			case !inAny(nets, f.src):
			case slices.Contains(joining, service):
				if f.dstPort == 53 { // DNS goes to the core, whatever the list says
					return once
				}
				return gone
			case inAny(nets, f.dst) || f.to != f.dst || f.port != f.dstPort || slices.Contains(want, service):
			case name == "tcp":
				return gone
			case !n.swept || n.dropped[service]:
				return once
			}
			return keep
		}); err != nil {
			return err
		}
		if len(joining) > 0 {
			if _, err := n.run(ctx, "flush set inet "+table+" joining\n", "nft", "-f", "-"); err != nil {
				return err
			}
		}
		n.dropped, n.swept = nil, true
	}
	n.office = want
	n.settled.Store(&want)
	return nil
}

// ---- the interface

type linkInfo struct {
	Index  int      `json:"ifindex"`
	Parent string   `json:"link"`
	Name   string   `json:"ifname"`
	Group  string   `json:"group"`
	Flags  []string `json:"flags"`
	Info   struct {
		Kind string `json:"info_kind"`
		Data struct {
			ID       int    `json:"id"`
			Protocol string `json:"protocol"`
		} `json:"info_data"`
	} `json:"linkinfo"`
	AddrInfo []struct {
		Family string `json:"family"`
		Local  string `json:"local"`
		Bits   int    `json:"prefixlen"`
	} `json:"addr_info"`
	Addrs []string `json:"-"`
}

// linkGroup is the group of our interfaces: the kernel takes it in the same step that makes one, so
// there is none of ours without it. The name alone says nothing about who made an interface.
const linkGroup = live.OfficeLinkGroup

func (l linkInfo) ours() bool {
	return l.Index != 0 && ours(l.Name) && l.Group == fmt.Sprint(linkGroup)
}

func (l linkInfo) right(a alloc, parent string) bool {
	return l.ours() && l.Parent == parent && l.Info.Kind == "vlan" && l.Info.Data.ID == a.VLAN && l.Info.Data.Protocol == "802.1Q"
}

// link describes an interface; Index is 0 when there is none.
func (n *Network) link(ctx context.Context, name string) (linkInfo, error) {
	l, err := n.links(ctx, "dev", name)
	return l[name], err
}

// links describes every interface, or those that which names.
func (n *Network) links(ctx context.Context, which ...string) (map[string]linkInfo, error) {
	out, err := n.run(ctx, "", "ip", append([]string{"-j", "-d", "addr", "show"}, which...)...)
	if isAbsent(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var all []linkInfo
	if err := json.Unmarshal(out, &all); err != nil {
		return nil, fmt.Errorf("read the interfaces: %w", err)
	}
	by := map[string]linkInfo{}
	for _, l := range all {
		for _, a := range l.AddrInfo {
			l.Addrs = append(l.Addrs, fmt.Sprintf("%s/%d", a.Local, a.Bits))
		}
		by[l.Name] = l
	}
	return by, nil
}

func (n *Network) ipv6Switch(iface string) string {
	return filepath.Join(n.ProcDir, "ipv6", "conf", iface, "disable_ipv6")
}

func (n *Network) noIPv6(iface string) bool {
	b, err := os.ReadFile(n.ipv6Switch(iface))
	return errors.Is(err, os.ErrNotExist) || err == nil && strings.TrimSpace(string(b)) == "1"
}

func (n *Network) ensureLink(ctx context.Context, a alloc, parent string) (int, error) {
	l, err := n.link(ctx, a.Iface)
	if err != nil {
		return 0, err
	}
	if l.Index != 0 && !l.ours() {
		return 0, &backend.Error{Message: notOurs("interface " + a.Iface)}
	}
	if l.Index != 0 && !l.right(a, parent) {
		if err := n.removeLink(ctx, a.Iface); err != nil {
			return 0, err
		}
		l.Index = 0
	}
	if l.Index == 0 {
		if _, err := n.run(ctx, "", "ip", "link", "add", "link", parent, "name", a.Iface, "group", fmt.Sprint(linkGroup), "type", "vlan", "id", fmt.Sprint(a.VLAN)); err != nil {
			var c *commandError
			if errors.As(err, &c) && (strings.Contains(c.text, "File exists") || strings.Contains(c.text, "already exists")) {
				return 0, &backend.Error{Message: fmt.Sprintf("VLAN %d on %s is already used by another interface", a.VLAN, parent)}
			}
			return 0, err
		}
		if l, err = n.link(ctx, a.Iface); err != nil {
			return 0, err
		}
	}
	if !n.noIPv6(a.Iface) {
		if err := os.WriteFile(n.ipv6Switch(a.Iface), []byte("1"), 0o644); err != nil {
			return 0, err
		}
	}
	return l.Index, nil
}

func (n *Network) ensureAddress(ctx context.Context, a alloc) error {
	l, err := n.link(ctx, a.Iface)
	if err != nil {
		return err
	}
	want := a.Gateway.String() + "/24"
	for _, addr := range l.Addrs {
		if addr != want {
			if _, err := n.run(ctx, "", "ip", "addr", "del", addr, "dev", a.Iface); err != nil {
				return err
			}
		}
	}
	if !slices.Contains(l.Addrs, want) {
		if _, err := n.run(ctx, "", "ip", "addr", "add", want, "dev", a.Iface); err != nil {
			return err
		}
	}
	if !slices.Contains(l.Flags, "UP") {
		_, err = n.run(ctx, "", "ip", "link", "set", a.Iface, "up")
	}
	return err
}

func (n *Network) removeLink(ctx context.Context, iface string) error {
	if !ours(iface) {
		return fmt.Errorf("%q is not an engineer interface", iface)
	}
	if l, err := n.link(ctx, iface); err != nil || !l.ours() {
		return err // gone, or someone else's: that one stays
	}
	if _, err := n.run(ctx, "", "ip", "link", "del", iface); err != nil && !isAbsent(err) {
		return err
	}
	return nil
}

// ---- policy rules and the route table

type policyRule struct {
	Priority int    `json:"priority"`
	Src      string `json:"src"`
	Dst      string `json:"dst"`
	DstLen   int    `json:"dstlen"`
	Iif      string `json:"iif"`
	Mark     string `json:"fwmark"`
	Mask     string `json:"fwmask"`
	Table    string `json:"table"`
	Action   string `json:"action"`
	Protocol string `json:"protocol"` // who made it
}

// madeProtocol is on every policy rule and route of ours: in Linux the "protocol" says who made it.
// Package live knows the number too.
var madeProtocol = fmt.Sprint(live.OfficeRuleProtocol)

func wantRules(a alloc) []policyRule {
	return []policyRule{
		{Priority: prefCore, Src: "all", Iif: a.Iface, Mark: fmt.Sprintf("%#x", a.Mark), Table: fmt.Sprint(a.Table), Protocol: madeProtocol},
		{Priority: prefPassed, Src: "all", Iif: a.Iface, Mark: fmt.Sprintf("%#x", passMark(a)), Table: "main", Protocol: madeProtocol},
		{Priority: prefStop, Src: "all", Iif: a.Iface, Action: "prohibit", Protocol: madeProtocol},
	}
}

// What keeps packets from elsewhere out of an engineer's network.
func wantBarrier(a alloc) []policyRule {
	own := policyRule{Priority: prefOwn, Src: "all", Dst: a.CIDR.Addr().String(), DstLen: a.CIDR.Bits(), Iif: "lo", Table: "main", Protocol: madeProtocol}
	reply, shut := own, own
	reply.Priority, reply.Iif, reply.Mark = prefReply, "", fmt.Sprintf("%#x", passMark(a))
	shut.Priority, shut.Iif, shut.Table, shut.Action = prefShut, "", "", "prohibit"
	return []policyRule{own, reply, shut}
}

const toNetPrefix = "to "

// toNet is the key of an engineer's wantBarrier in policyRules.
func toNet(a alloc) string { return toNetPrefix + a.CIDR.String() }

func (r policyRule) args() []string {
	s := []string{"pref", fmt.Sprint(r.Priority)}
	if r.Dst != "" {
		s = append(s, "to", fmt.Sprintf("%s/%d", r.Dst, r.DstLen))
	}
	if r.Iif != "" {
		s = append(s, "iif", r.Iif)
	}
	if r.Protocol != "" {
		s = append(s, "protocol", r.Protocol)
	}
	if r.Mark != "" {
		m := r.Mark
		if r.Mask != "" {
			m += "/" + r.Mask
		}
		s = append(s, "fwmark", m)
	}
	if r.Action != "" {
		return append(s, r.Action)
	}
	return append(s, "lookup", r.Table)
}

func (n *Network) rawRules(ctx context.Context) ([]map[string]any, error) {
	out, err := n.run(ctx, "", "ip", "-4", "-j", "rule", "show")
	if err != nil {
		return nil, err
	}
	var all []map[string]any
	if err := json.Unmarshal(out, &all); err != nil {
		return nil, fmt.Errorf("read the policy rules: %w", err)
	}
	return all, nil
}

// overtakes names a policy rule of someone else that decides before ours where an engineer's
// packets go, whatever their destination is. Then neither the way to the core nor "stop" counts. A
// rule for certain destinations only is left alone: the table still refuses those.
func overtakes(all []map[string]any, a alloc, own live.OfficeNumbers) string {
	for _, r := range all {
		text := func(k string) string { s, _ := r[k].(string); return s }
		pref, _ := r["priority"].(float64)
		if pref > prefStop || text("table") == "local" || text("oif") != "" || own.Rule(officeRule(r)) {
			continue // the last: our own, which wrong compares one by one
		}
		if _, not := r["not"]; !not {
			if iif := text("iif"); iif != "" && iif != a.Iface {
				continue
			}
			if dst := text("dst"); dst != "" && dst != "all" {
				continue
			}
			if src, err := netip.ParseAddr(text("src")); err == nil {
				bits := 32
				if l, ok := r["srclen"].(float64); ok {
					bits = int(l)
				}
				if !netip.PrefixFrom(src, bits).Overlaps(a.CIDR) {
					continue
				}
			}
			if m := text("fwmark"); m != "" {
				mark, err1 := strconv.ParseUint(m, 0, 32)
				mask, err2 := strconv.ParseUint(cmp.Or(text("fwmask"), "0xffffffff"), 0, 32)
				if err1 == nil && err2 == nil && !slices.ContainsFunc([]uint32{0, a.Mark, passMark(a)}, func(x uint32) bool { return uint64(x)&mask == mark }) {
					continue
				}
			}
		}
		return fmt.Sprintf("the policy rule with priority %.0f comes before or among those of the engineer networks (%d and up) and matches their packets: give it a priority above %d", pref, prefCore, prefShut)
	}
	return ""
}

// policyRules lists our rules: those of wantRules by interface, those of wantBarrier by network.
func (n *Network) policyRules(ctx context.Context, own live.OfficeNumbers) (map[string][]policyRule, error) {
	all, err := n.rawRules(ctx)
	if err != nil {
		return nil, err
	}
	return sortRules(all, own)
}

// officeRule reads a policy rule as ip lists it. Without our protocol number it is none of ours.
func officeRule(raw map[string]any) live.OfficeRule {
	var o live.OfficeRule
	b, err := json.Marshal(raw)
	var r policyRule
	if err != nil || json.Unmarshal(b, &r) != nil || r.Protocol != madeProtocol || r.Src != "all" {
		return live.OfficeRule{More: true}
	}
	o.Priority, o.Iif, o.Prohibit = r.Priority, r.Iif, r.Action == "prohibit"
	if r.Dst != "" {
		if o.Dst, err = netip.ParsePrefix(fmt.Sprintf("%s/%d", r.Dst, r.DstLen)); err != nil {
			o.More = true
		}
	}
	if r.Mark != "" {
		m, err := strconv.ParseUint(r.Mark, 0, 32)
		o.Mark, o.More = uint32(m), o.More || err != nil
	}
	switch t, err := strconv.ParseUint(r.Table, 10, 32); {
	case r.Table == "main":
		o.Table = 254
	case r.Table != "":
		o.Table, o.More = uint32(t), o.More || err != nil
	}
	for k := range raw {
		o.More = o.More || !slices.Contains([]string{"priority", "src", "dst", "dstlen", "iif", "iif_detached", "fwmark", "table", "action", "protocol"}, k)
	}
	o.More = o.More || r.Action != "" && !o.Prohibit
	return o
}

func sortRules(raw []map[string]any, own live.OfficeNumbers) (map[string][]policyRule, error) {
	b, err := json.Marshal(raw)
	if err != nil {
		return nil, err
	}
	var all []policyRule
	if err := json.Unmarshal(b, &all); err != nil {
		return nil, fmt.Errorf("read the policy rules: %w", err)
	}
	by := map[string][]policyRule{}
	for i, r := range all {
		if !own.Rule(officeRule(raw[i])) {
			continue
		}
		key := r.Iif
		if !ours(key) {
			key = fmt.Sprintf("%s%s/%d", toNetPrefix, r.Dst, r.DstLen)
		}
		by[key] = append(by[key], r)
	}
	return by, nil
}

func notOurs(what string) string {
	return "the " + what + " exists and was not made by the office network, which needs the name or number: it is left as it is. Remove or rename it, or change the numbers of the office network"
}

// foreign names something of another owner in the place of what this network needs.
func (n *Network) foreign(ctx context.Context, a alloc) (string, error) {
	links, err := n.links(ctx)
	if err != nil {
		return "", err
	}
	// Any interface with such a name is a reason not to begin. One that comes later is left alone by
	// the rules, and keeps nobody's network from being put right again.
	for _, name := range sortedKeys(links) {
		if l := links[name]; strings.HasPrefix(name, ifacePrefix) && !l.ours() && (name == a.Iface || !links[a.Iface].ours()) {
			return notOurs("interface " + name), nil
		}
	}
	sets, err := n.sets(ctx)
	if err != nil {
		return "", err
	}
	own, err := n.numbers(links, sets, a)
	if err != nil {
		return "", err
	}
	rules, err := n.rawRules(ctx)
	if err != nil {
		return "", err
	}
	if why := overtakes(rules, a, own); why != "" {
		return why, nil
	}
	for _, name := range []string{table, limitsTable} {
		if l, err := n.listed(ctx, name); err != nil {
			return "", err
		} else if l != "" && !ourTable(l) {
			return notOurs("firewall table inet " + name), nil
		}
	}
	routes, err := n.routes(ctx, fmt.Sprint(a.Table))
	if err != nil {
		return "", err
	}
	for _, r := range routes[fmt.Sprint(a.Table)] {
		if !r.ours(own, a.Table) {
			return notOurs(r.where(fmt.Sprint(a.Table))), nil
		}
	}
	for _, c := range fw4Chains(0) {
		if b, err := os.ReadFile(c.file(n.FW4Dir)); err == nil && !strings.Contains(string(b), fw4Comment) {
			return notOurs("file " + c.file(n.FW4Dir)), nil
		}
	}
	return "", nil
}

type route struct {
	Type, Dst, Dev, Protocol, Scope string

	TOS  string
	More string // everything else it has, such as a metric: ours have nothing
}

// readRoute reads a route as ip lists it, with its table. Nothing it has is left out, so two routes
// that differ are never the same.
func readRoute(m map[string]any) (r route, table string) {
	known := map[string]*string{"type": &r.Type, "dst": &r.Dst, "dev": &r.Dev, "protocol": &r.Protocol, "scope": &r.Scope, "tos": &r.TOS, "table": &table}
	var more []string
	for _, k := range slices.Sorted(maps.Keys(m)) {
		v := m[k]
		if to, s := known[k], fmt.Sprint(v); to != nil {
			*to = s
			continue
		}
		if l, ok := v.([]any); ok && k == "flags" { // the state of the link is not part of the route
			if l = slices.DeleteFunc(l, func(x any) bool { return x == "linkdown" || x == "dead" }); len(l) == 0 {
				continue
			}
			v = l
		}
		more = append(more, fmt.Sprintf("%s %v", k, v))
	}
	r.More = strings.Join(more, " ")
	return r, table
}

func (r route) ours(own live.OfficeNumbers, table uint32) bool {
	p, err := netip.ParsePrefix(r.Dst)
	scope := map[string]string{"local": "host"}[r.Type]
	return r.Protocol == madeProtocol && (err == nil || r.Dst == "default") && own.Route(table, r.Type, r.Dev, p, r.Scope != scope || r.TOS != "" || r.More != "")
}

// where names a route for a message, with what makes it differ from one of ours.
func (r route) where(table string) string {
	s := fmt.Sprintf("route %s in route table %s", r.Dst, table)
	more := r.More
	if r.TOS != "" {
		more = strings.TrimSpace("tos " + r.TOS + " " + more)
	}
	if more != "" {
		s += " (" + more + ")"
	}
	return s
}

func (r route) args(table uint32) []string {
	args := []string{r.Type, r.Dst}
	if r.Dev != "" {
		args = append(args, "dev", r.Dev)
	}
	if r.Scope != "" {
		args = append(args, "scope", r.Scope)
	}
	return append(args, "table", fmt.Sprint(table), "proto", madeProtocol)
}

// deleteRoute deletes a route of ours, r, out of the routes of its table. The kernel deletes the first one
// that has what the command names, and no command can say that a route has no metric or no source
// address. So nothing is deleted while one of someone else that would fit as well comes first.
func (n *Network) deleteRoute(ctx context.Context, routes []route, r route, table uint32) error {
	for _, first := range routes {
		if first == r {
			break
		}
		if first.Type == r.Type && first.Dst == r.Dst && first.TOS == r.TOS && first.Protocol == r.Protocol {
			return errors.New(notOurs(first.where(fmt.Sprint(table))))
		}
	}
	if _, err := n.run(ctx, "", "ip", append([]string{"-4", "route", "del"}, r.args(table)...)...); err != nil && !isAbsent(err) {
		return err
	}
	return nil
}

func wantRoutes(a alloc) []route {
	// The engineer's own range is not in this table, for source checks that look here
	// (net.ipv4.conf.*.src_valid_mark).
	return []route{{Type: "local", Dst: "default", Dev: "lo", Protocol: madeProtocol, Scope: "host"}, {Type: "throw", Dst: a.CIDR.String(), Protocol: madeProtocol}}
}

// routes lists the routes by route table, of one table or of "all". The main one is "".
func (n *Network) routes(ctx context.Context, which string) (map[string][]route, error) {
	out, err := n.run(ctx, "", "ip", "-4", "-j", "route", "show", "table", which)
	if isAbsent(err) || err == nil && len(bytes.TrimSpace(out)) == 0 {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var all []map[string]any
	if err := json.Unmarshal(out, &all); err != nil {
		return nil, fmt.Errorf("read the routes: %w", err)
	}
	by := map[string][]route{}
	for _, m := range all {
		r, table := readRoute(m)
		if table == "" && which != "all" { // ip names it only in a list of all
			table = which
		}
		by[table] = append(by[table], r)
	}
	return by, nil
}

func sameSet[T comparable](a, b []T) bool {
	return len(a) == len(b) && !slices.ContainsFunc(b, func(x T) bool { return !slices.Contains(a, x) })
}

func (n *Network) ensureRoutes(ctx context.Context, a alloc) error {
	own, err := n.numbers(nil, nil, a)
	if err != nil {
		return err
	}
	all, err := n.policyRules(ctx, own)
	if err != nil {
		return err
	}
	// "stop" first, so that there is no moment without it; for what comes in, last, so that the
	// router's own packets always have their way
	want := wantRules(a)
	slices.Reverse(want)
	if err := n.ensureRules(ctx, all[a.Iface], want); err != nil {
		return err
	}
	if err := n.ensureRules(ctx, all[toNet(a)], wantBarrier(a)); err != nil {
		return err
	}
	// after the rules: they say which table to empty when this is cut off
	tables, err := n.routes(ctx, fmt.Sprint(a.Table))
	if err != nil {
		return err
	}
	routes := tables[fmt.Sprint(a.Table)]
	for _, r := range routes {
		if r.ours(own, a.Table) && !slices.Contains(wantRoutes(a), r) {
			if err := n.deleteRoute(ctx, routes, r, a.Table); err != nil {
				return err
			}
		}
	}
	for _, r := range wantRoutes(a) {
		if !slices.Contains(routes, r) {
			if _, err := n.run(ctx, "", "ip", append([]string{"-4", "route", "replace"}, r.args(a.Table)...)...); err != nil {
				return err
			}
		}
	}
	return nil
}

func (n *Network) ensureRules(ctx context.Context, have, want []policyRule) error {
	for _, r := range want {
		if !slices.Contains(have, r) {
			if _, err := n.run(ctx, "", "ip", append([]string{"-4", "rule", "add"}, r.args()...)...); err != nil {
				return err
			}
		}
	}
	seen := map[policyRule]bool{}
	for _, r := range have {
		if seen[r] || !slices.Contains(want, r) {
			if _, err := n.run(ctx, "", "ip", append([]string{"-4", "rule", "del"}, r.args()...)...); err != nil {
				return err
			}
		}
		seen[r] = true
	}
	return nil
}

// removeRoutes takes our routes out of the route table and removes the rules of each key. The table goes first: a
// later try finds its number in the rules.
func (n *Network) removeRoutes(ctx context.Context, own live.OfficeNumbers, tab uint32, keys ...string) error {
	if tab > 255 { // never the router's own tables
		routes, err := n.routes(ctx, fmt.Sprint(tab))
		if err != nil {
			return err
		}
		for _, r := range routes[fmt.Sprint(tab)] {
			if !r.ours(own, tab) {
				continue
			}
			if err := n.deleteRoute(ctx, routes[fmt.Sprint(tab)], r, tab); err != nil {
				return err
			}
		}
	}
	all, err := n.policyRules(ctx, own)
	if err != nil {
		return err
	}
	for _, key := range keys {
		for _, r := range slices.Backward(all[key]) {
			if _, err := n.run(ctx, "", "ip", append([]string{"-4", "rule", "del"}, r.args()...)...); err != nil && !isAbsent(err) {
				return err
			}
		}
	}
	return nil
}

// ---- the table

// print is what Ensure writes down after it made the rules: what it asked for, and how this
// nft lists them. Inspect compares both with the router.
type fingerprint struct{ Asked, Listed string }

func sum(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }

// base is the mark base of the numbering.
func base(a alloc) uint32 { return a.Mark - uint32(a.Slot) }

// ourTable says whether a listed table has our comment.
func ourTable(listed string) bool { return strings.Contains(listed, "\n\tcomment \""+madeBy) }

func (n *Network) listed(ctx context.Context, name string) (string, error) {
	out, err := n.run(ctx, "", "nft", "-s", "-t", "list", "table", "inet", name)
	if isAbsent(err) {
		return "", nil
	}
	return string(out), err
}

// tableRight: the table was made with this script, and is listed as it was then.
func (n *Network) tableRight(name, asked, listed string) bool {
	var f fingerprint
	b, err := os.ReadFile(filepath.Join(n.RunDir, name+".json"))
	return err == nil && json.Unmarshal(b, &f) == nil && f.Asked == sum(asked) && listed != "" && f.Listed == sum(listed)
}

// sets lists the elements of every set and map, sorted; nil when there is no table of ours. All that
// changes or ends something by what is in the sets begins here, so a table of someone else with our
// name is never read for that.
func (n *Network) sets(ctx context.Context) (map[string][]string, error) {
	out, err := n.run(ctx, "", "nft", "-j", "list", "table", "inet", table)
	if isAbsent(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if ours, err := madeByUs(out); err != nil || !ours {
		return nil, err
	}
	return parseSets(out)
}

// madeByUs looks for our comment in a table that nft listed as JSON.
func madeByUs(b []byte) (bool, error) {
	var doc struct {
		Items []struct {
			Table *struct {
				Comment string `json:"comment"`
			} `json:"table"`
		} `json:"nftables"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		return false, fmt.Errorf("read the firewall table: %w", err)
	}
	for _, i := range doc.Items {
		if i.Table != nil {
			return strings.HasPrefix(i.Table.Comment, madeBy), nil
		}
	}
	return false, nil
}

func parseSets(b []byte) (map[string][]string, error) {
	type set struct {
		Name string            `json:"name"`
		Elem []json.RawMessage `json:"elem"`
	}
	var doc struct {
		Items []struct {
			Set *set `json:"set"`
			Map *set `json:"map"`
		} `json:"nftables"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		return nil, fmt.Errorf("read the firewall table: %w", err)
	}
	out := map[string][]string{}
	for _, i := range doc.Items {
		s := i.Set
		if s == nil {
			s = i.Map
		}
		if s == nil {
			continue
		}
		out[s.Name] = []string{}
		for _, e := range s.Elem {
			t, err := elementText(e)
			if err != nil {
				return nil, err
			}
			out[s.Name] = append(out[s.Name], t)
		}
		sort.Strings(out[s.Name])
	}
	return out, nil
}

// elementText writes an element of nft's JSON the way nft reads it.
func elementText(b json.RawMessage) (string, error) {
	var s string
	if json.Unmarshal(b, &s) == nil {
		return s, nil
	}
	var num json.Number
	if json.Unmarshal(b, &num) == nil {
		return num.String(), nil
	}
	join := func(parts []json.RawMessage, with string) (string, error) {
		out := make([]string, len(parts))
		for i, p := range parts {
			var err error
			if out[i], err = elementText(p); err != nil {
				return "", err
			}
		}
		return strings.Join(out, with), nil
	}
	var pair []json.RawMessage
	if json.Unmarshal(b, &pair) == nil && len(pair) == 2 {
		return join(pair, " : ")
	}
	var o struct {
		Concat []json.RawMessage `json:"concat"`
		Prefix *struct {
			Addr string `json:"addr"`
			Len  int    `json:"len"`
		} `json:"prefix"`
		Range []json.RawMessage `json:"range"`
	}
	if json.Unmarshal(b, &o) == nil {
		if o.Prefix != nil {
			return fmt.Sprintf("%s/%d", o.Prefix.Addr, o.Prefix.Len), nil
		}
		if len(o.Range) == 2 {
			return join(o.Range, "-")
		}
		if len(o.Concat) > 0 {
			return join(o.Concat, " . ")
		}
	}
	return "", fmt.Errorf("an unknown entry in the firewall table: %s", b)
}

// belongs: element e of a set is this engineer's, right or wrong.
func belongs(a alloc, set, e string) bool {
	if set == "cidrs" {
		return e == a.CIDR.String()
	}
	if set == "ports" {
		return e == portBlock(a)
	}
	if slices.Contains([]string{"ways", "gates", "gates6", "inside", "inside6", "office", "joining"}, set) {
		return false
	}
	first, _, _ := strings.Cut(e, " ")
	return first == a.Iface
}

// elementChanges is what has to go from and come to the sets. The gate is not looked at.
func elementChanges(sets map[string][]string, a alloc) (del, add []string) {
	want := elements(a)
	for _, set := range sortedKeys(want) {
		found := false
		for _, e := range sets[set] {
			switch {
			case e == want[set]:
				found = true
			case belongs(a, set, e):
				del = append(del, set+" { "+e+" }")
			}
		}
		if !found {
			add = append(add, set+" { "+want[set]+" }")
		}
	}
	return del, add
}

func (n *Network) ensureElements(ctx context.Context, a alloc) error {
	sets, err := n.sets(ctx)
	if err != nil {
		return err
	}
	if sets == nil {
		return errors.New("the firewall table is missing")
	}
	del, add := elementChanges(sets, a)
	if len(del)+len(add) == 0 {
		return nil
	}
	// a network that was not there begins closed, whatever a removal that was cut off left, and
	// without old connections to office services, as in SetOfficeAccess
	if !slices.ContainsFunc(sets["src"], func(e string) bool { return belongs(a, "src", e) }) {
		if err := n.end(ctx, allGone(func(f flow) bool {
			return a.CIDR.Contains(f.src) && slices.Contains(sets["office"], fmt.Sprintf("%s . %s . %d", f.dst, map[int]string{6: "tcp", 17: "udp"}[f.proto], f.dstPort))
		})); err != nil {
			return err
		}
		for _, gate := range []string{"open", "portal"} {
			if slices.Contains(sets[gate], a.Iface) {
				del = append(del, gate+" { "+a.Iface+" }")
			}
		}
	}
	var s strings.Builder
	for _, e := range del {
		s.WriteString("delete element inet " + table + " " + e + "\n")
	}
	for _, e := range add {
		s.WriteString("add element inet " + table + " " + e + "\n")
	}
	_, err = n.run(ctx, s.String(), "nft", "-f", "-")
	return err
}

func sortedKeys[T any](m map[string]T) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// writeFile replaces a file in one step. What is right already is not written again.
func writeFile(path, text string) error {
	if b, err := os.ReadFile(path); err == nil && string(b) == text {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".new"
	if err := os.WriteFile(tmp, []byte(text), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
