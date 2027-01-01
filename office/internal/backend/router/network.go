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
// interface is "prohibit", so a packet without a mark of the table has no route at all.
package router

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/txehq/OpenClash/office/internal/backend"
	"github.com/txehq/OpenClash/office/internal/numbering"
	"github.com/txehq/OpenClash/office/internal/uci"
)

type alloc = numbering.Alloc

// Priorities of the policy rules of an engineer interface.
const (
	prefCore   = 401 // the engineer's mark: to the sockets of the core
	prefPassed = 402 // what the table has passed: as the router routes everything
	prefStop   = 403 // everything else: no route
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
	end  func(ctx context.Context, which func(flow) bool) error
	turn chan struct{} // one change at a time; never taken by the gate

	office []string // the allow-list as set elements, for a table that has to be made again
	// entries taken off the list whose connections may not have ended yet; swept is false until
	// that was done once, because an earlier daemon may have been cut off in between
	dropped map[string]bool
	swept   bool
}

// New makes both parts for this router.
func New() (*Network, *Gate) {
	n := &Network{ConfigDir: "/etc/config", RunDir: "/var/run/oc-office/net", FW4Dir: "/usr/share/nftables.d/chain-pre",
		FW4Lock: "/var/run/fw4.lock", SysDir: "/sys/class/net", ProcDir: "/proc/sys/net",
		run: command, end: endFlows, turn: make(chan struct{}, 1)}
	return n, NewGate(func() Portal { p, _ := n.portal(); return p })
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
		return func() { <-n.turn }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func off(v string) bool { return slices.Contains([]string{"0", "no", "off", "false", "disabled"}, v) }

var goodHost = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]{0,251}[A-Za-z0-9])?$`)

// portal reads the section portal. What cannot be used turns the portal off.
func (n *Network) portal() (Portal, error) {
	sections, err := uci.Load(filepath.Join(n.ConfigDir, "oc-office"))
	if errors.Is(err, os.ErrNotExist) {
		return Portal{}, nil
	}
	if err != nil {
		return Portal{}, err
	}
	p := Portal{Port: 19443, HTTPPort: 19080, DNS: 19053}
	for _, s := range sections {
		if s.Type != "portal" {
			continue
		}
		p.Enabled = s.Get("enabled", "0") == "1"
		p.Host = s.Get("host", "")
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
		if p.Host != "" && !goodHost.MatchString(p.Host) {
			return Portal{}, &backend.Error{Message: "host of the portal is not a name"}
		}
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
	// a VLAN that someone else has is refused here by the kernel; down and without an address,
	// the interface does nothing yet
	index, err := n.ensureLink(ctx, a, parent)
	if err != nil {
		return err
	}
	if err := n.ensureTable(ctx, a, portal); err != nil {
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
	why, err := n.wrong(ctx, a)
	if err == nil && why != "" {
		err = errors.New("the network is not as it should be: " + why)
	}
	return err
}

// Inspect implements backend.Network.
func (n *Network) Inspect(ctx context.Context, a alloc) (bool, error) {
	unlock, err := n.lock(ctx)
	if err != nil {
		return false, err
	}
	defer unlock()
	why, err := n.wrong(ctx, a)
	return err == nil && why == "", err
}

// wrong names the first thing that is not as Ensure leaves it. It changes nothing.
func (n *Network) wrong(ctx context.Context, a alloc) (string, error) {
	portal, err := n.portal()
	if err != nil {
		return "", err
	}
	parent, err := n.parent()
	if err != nil {
		return "", err
	}
	l, err := n.link(ctx, a.Iface)
	if err != nil {
		return "", err
	}
	if !l.right(a, parent) || !slices.Contains(l.Flags, "UP") || len(l.Addrs) != 1 || l.Addrs[0] != a.Gateway.String()+"/24" || !n.noIPv6(a.Iface) {
		return "the interface", nil
	}
	if ok, err := n.tableRight(ctx, a, portal); !ok || err != nil {
		return "the firewall table", err
	}
	del, add, err := n.elementChanges(ctx, a)
	if err != nil {
		return "", err
	}
	if len(del)+len(add) > 0 {
		return "an entry of the firewall table", nil
	}
	rules, err := n.policyRules(ctx)
	if err != nil {
		return "", err
	}
	if !sameSet(rules[a.Iface], wantRules(a)) {
		return "a policy rule", nil
	}
	routes, err := n.routes(ctx, a)
	if err != nil {
		return "", err
	}
	if !sameSet(routes, wantRoutes(a)) {
		return "the route table", nil
	}
	if ok, err := n.fw4Open(ctx, passMark(a)); !ok || err != nil {
		return "the rules in firewall4", err
	}
	if ok, err := n.dhcpReady(ctx, a, n.dhcpConfig(a, l.Index, portal)); !ok || err != nil {
		return "the DHCP server", err
	}
	return "", nil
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
	// the interface first: from here on nothing of it arrives
	if err := n.removeLink(ctx, a.Iface); err != nil {
		return err
	}
	if err := n.stopDHCP(ctx, a.Iface); err != nil {
		return err
	}
	if err := n.end(ctx, func(f flow) bool { return a.CIDR.Contains(f.src) }); err != nil {
		return err
	}
	if err := n.removeRoutes(ctx, a.Iface, a.Table); err != nil {
		return err
	}
	sets, err := n.sets(ctx)
	if err != nil || sets == nil {
		if err == nil {
			err = n.closeShared(ctx)
		}
		return err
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
	if _, err := n.run(ctx, "", "nft", "delete", "table", "inet", table); err != nil && !isAbsent(err) {
		return err
	}
	return os.RemoveAll(n.RunDir)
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
	links, err := os.ReadDir(n.SysDir)
	if err != nil {
		return err
	}
	for _, l := range links {
		if ours(l.Name()) {
			names[l.Name()] = true
		}
	}
	rules, err := n.policyRules(ctx)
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
		if err := n.removeRoutes(ctx, i, tab); err != nil {
			return err
		}
	}
	sets, err := n.sets(ctx)
	if err != nil {
		return err
	}
	var nets []netip.Prefix
	for _, e := range sets["cidrs"] {
		if p, err := netip.ParsePrefix(e); err == nil {
			nets = append(nets, p)
		}
	}
	if len(nets) > 0 {
		if err := n.end(ctx, func(f flow) bool { return inAny(nets, f.src) }); err != nil {
			return err
		}
	}
	return n.closeShared(ctx)
}

var _ backend.Network = (*Network)(nil)
var _ backend.Gate = (*Gate)(nil)

var oursName = regexp.MustCompile(`^` + ifacePrefix + `[1-9][0-9]{0,2}$`)

func ours(iface string) bool { return oursName.MatchString(iface) }

func inAny(nets []netip.Prefix, a netip.Addr) bool {
	return slices.ContainsFunc(nets, func(p netip.Prefix) bool { return p.Contains(a) })
}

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
	unlock, err := n.lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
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
		if !slices.Equal(sets["office"], want) {
			script := "flush set inet " + table + " office\n"
			if len(want) > 0 {
				script += "add element inet " + table + " office { " + strings.Join(want, ", ") + " }\n"
			}
			if _, err := n.run(ctx, script, "nft", "-f", "-"); err != nil {
				return err
			}
			if sets, err = n.sets(ctx); err != nil {
				return err
			}
			if !slices.Equal(sets["office"], want) {
				return errors.New("the firewall does not have the new list of office services")
			}
		}
		var nets []netip.Prefix
		for _, e := range sets["cidrs"] {
			if p, err := netip.ParsePrefix(e); err == nil {
				nets = append(nets, p)
			}
		}
		// TCP that was not redirected to the core can only be an office connection, whatever its
		// address. UDP to the core looks the same as UDP to an office service, so only what was on
		// the list is ended. The first time everything is: the core's UDP goes on by itself.
		if err := n.end(ctx, func(f flow) bool {
			name := map[int]string{6: "tcp", 17: "udp"}[f.proto]
			service := fmt.Sprintf("%s . %s . %d", f.dst, name, f.dstPort)
			return inAny(nets, f.src) && !inAny(nets, f.dst) && f.to == f.dst && f.port == f.dstPort &&
				!slices.Contains(want, service) && (name == "tcp" || !n.swept || n.dropped[service])
		}); err != nil {
			return err
		}
		n.dropped, n.swept = nil, true
	}
	n.office = want
	return nil
}

// ---- the interface

type linkInfo struct {
	Index  int      `json:"ifindex"`
	Parent string   `json:"link"`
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

func (l linkInfo) right(a alloc, parent string) bool {
	return l.Parent == parent && l.Info.Kind == "vlan" && l.Info.Data.ID == a.VLAN && l.Info.Data.Protocol == "802.1Q"
}

// link describes an interface; Index is 0 when there is none.
func (n *Network) link(ctx context.Context, name string) (linkInfo, error) {
	out, err := n.run(ctx, "", "ip", "-j", "-d", "addr", "show", "dev", name)
	if isAbsent(err) {
		return linkInfo{}, nil
	}
	if err != nil {
		return linkInfo{}, err
	}
	var l []linkInfo
	if err := json.Unmarshal(out, &l); err != nil || len(l) != 1 {
		return linkInfo{}, fmt.Errorf("read the interface %s: %v", name, err)
	}
	for _, a := range l[0].AddrInfo {
		l[0].Addrs = append(l[0].Addrs, fmt.Sprintf("%s/%d", a.Local, a.Bits))
	}
	return l[0], nil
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
	if l.Index != 0 && !l.right(a, parent) {
		if err := n.removeLink(ctx, a.Iface); err != nil {
			return 0, err
		}
		l.Index = 0
	}
	if l.Index == 0 {
		if _, err := n.run(ctx, "", "ip", "link", "add", "link", parent, "name", a.Iface, "type", "vlan", "id", fmt.Sprint(a.VLAN)); err != nil {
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
	if _, err := n.run(ctx, "", "ip", "link", "del", iface); err != nil && !isAbsent(err) {
		return err
	}
	return nil
}

// ---- policy rules and the route table

type policyRule struct {
	Priority int    `json:"priority"`
	Src      string `json:"src"`
	Iif      string `json:"iif"`
	Mark     string `json:"fwmark"`
	Mask     string `json:"fwmask"`
	Table    string `json:"table"`
	Action   string `json:"action"`
}

func wantRules(a alloc) []policyRule {
	return []policyRule{
		{Priority: prefCore, Src: "all", Iif: a.Iface, Mark: fmt.Sprintf("%#x", a.Mark), Table: fmt.Sprint(a.Table)},
		{Priority: prefPassed, Src: "all", Iif: a.Iface, Mark: fmt.Sprintf("%#x", passMark(a)), Table: "main"},
		{Priority: prefStop, Src: "all", Iif: a.Iface, Action: "prohibit"},
	}
}

func (r policyRule) args() []string {
	s := []string{"pref", fmt.Sprint(r.Priority), "iif", r.Iif}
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

// policyRules lists the rules of every interface.
func (n *Network) policyRules(ctx context.Context) (map[string][]policyRule, error) {
	out, err := n.run(ctx, "", "ip", "-4", "-j", "rule", "show")
	if err != nil {
		return nil, err
	}
	var all []policyRule
	if err := json.Unmarshal(out, &all); err != nil {
		return nil, fmt.Errorf("read the policy rules: %w", err)
	}
	by := map[string][]policyRule{}
	for _, r := range all {
		if r.Iif != "" {
			by[r.Iif] = append(by[r.Iif], r)
		}
	}
	return by, nil
}

type route struct {
	Type string `json:"type"`
	Dst  string `json:"dst"`
	Dev  string `json:"dev"`
}

func wantRoutes(a alloc) []route {
	// The engineer's own range is not in this table, for source checks that look here
	// (net.ipv4.conf.*.src_valid_mark).
	return []route{{"local", "default", "lo"}, {"throw", a.CIDR.String(), ""}}
}

func (n *Network) routes(ctx context.Context, a alloc) ([]route, error) {
	out, err := n.run(ctx, "", "ip", "-4", "-j", "route", "show", "table", fmt.Sprint(a.Table))
	if isAbsent(err) || err == nil && len(bytes.TrimSpace(out)) == 0 {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var r []route
	if err := json.Unmarshal(out, &r); err != nil {
		return nil, fmt.Errorf("read route table %d: %w", a.Table, err)
	}
	return r, nil
}

func sameSet[T comparable](a, b []T) bool {
	return len(a) == len(b) && !slices.ContainsFunc(b, func(x T) bool { return !slices.Contains(a, x) })
}

func (n *Network) ensureRoutes(ctx context.Context, a alloc) error {
	routes, err := n.routes(ctx, a)
	if err != nil {
		return err
	}
	if !sameSet(routes, wantRoutes(a)) {
		for _, r := range routes {
			if !slices.Contains(wantRoutes(a), r) {
				if _, err := n.run(ctx, "", "ip", "-4", "route", "flush", "table", fmt.Sprint(a.Table)); err != nil {
					return err
				}
				break
			}
		}
		for _, r := range wantRoutes(a) {
			args := []string{"-4", "route", "replace", r.Type, r.Dst}
			if r.Dev != "" {
				args = append(args, "dev", r.Dev)
			}
			if _, err := n.run(ctx, "", "ip", append(args, "table", fmt.Sprint(a.Table))...); err != nil {
				return err
			}
		}
	}
	all, err := n.policyRules(ctx)
	if err != nil {
		return err
	}
	// "stop" first, so that there is no moment without it
	want := wantRules(a)
	slices.Reverse(want)
	for _, r := range want {
		if !slices.Contains(all[a.Iface], r) {
			if _, err := n.run(ctx, "", "ip", append([]string{"-4", "rule", "add"}, r.args()...)...); err != nil {
				return err
			}
		}
	}
	seen := map[policyRule]bool{}
	for _, r := range all[a.Iface] {
		if seen[r] || !slices.Contains(want, r) {
			if _, err := n.run(ctx, "", "ip", append([]string{"-4", "rule", "del"}, r.args()...)...); err != nil {
				return err
			}
		}
		seen[r] = true
	}
	return nil
}

func (n *Network) removeRoutes(ctx context.Context, iface string, tab uint32) error {
	all, err := n.policyRules(ctx)
	if err != nil {
		return err
	}
	for _, r := range all[iface] {
		if _, err := n.run(ctx, "", "ip", append([]string{"-4", "rule", "del"}, r.args()...)...); err != nil && !isAbsent(err) {
			return err
		}
	}
	if tab <= 255 { // never the router's own tables
		return nil
	}
	if _, err := n.run(ctx, "", "ip", "-4", "route", "flush", "table", fmt.Sprint(tab)); err != nil && !isAbsent(err) {
		return err
	}
	return nil
}

// ---- the table

// print is what Ensure writes down after it made the rules: what it asked for, and how this
// nft lists them. Inspect compares both with the router.
type fingerprint struct{ Asked, Listed string }

func sum(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }

func (n *Network) listed(ctx context.Context) (string, error) {
	out, err := n.run(ctx, "", "nft", "-s", "-t", "list", "table", "inet", table)
	if isAbsent(err) {
		return "", nil
	}
	return string(out), err
}

func (n *Network) tableRight(ctx context.Context, a alloc, p Portal) (bool, error) {
	var f fingerprint
	b, err := os.ReadFile(filepath.Join(n.RunDir, "table.json"))
	if err != nil || json.Unmarshal(b, &f) != nil || f.Asked != sum(script(a.Mark-uint32(a.Slot), p)) {
		return false, nil
	}
	l, err := n.listed(ctx)
	return err == nil && l != "" && f.Listed == sum(l), err
}

func (n *Network) ensureTable(ctx context.Context, a alloc, p Portal) error {
	if ok, err := n.tableRight(ctx, a, p); ok || err != nil {
		return err
	}
	before, err := n.listed(ctx)
	if err != nil {
		return err
	}
	s := script(a.Mark-uint32(a.Slot), p)
	if before == "" && len(n.office) > 0 {
		s += "add element inet " + table + " office { " + strings.Join(n.office, ", ") + " }\n"
	}
	if _, err := n.run(ctx, s, "nft", "-f", "-"); err != nil {
		return err
	}
	l, err := n.listed(ctx)
	if err != nil {
		return err
	}
	b, err := json.Marshal(fingerprint{sum(script(a.Mark-uint32(a.Slot), p)), sum(l)})
	if err != nil {
		return err
	}
	return writeFile(filepath.Join(n.RunDir, "table.json"), string(b))
}

// sets lists the elements of every set and map, sorted; nil when there is no table.
func (n *Network) sets(ctx context.Context) (map[string][]string, error) {
	out, err := n.run(ctx, "", "nft", "-j", "list", "table", "inet", table)
	if isAbsent(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return parseSets(out)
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
	}
	if json.Unmarshal(b, &o) == nil {
		if o.Prefix != nil {
			return fmt.Sprintf("%s/%d", o.Prefix.Addr, o.Prefix.Len), nil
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
	first, _, _ := strings.Cut(e, " ")
	return first == a.Iface
}

// elementChanges is what has to go from and come to the sets. The gate is not looked at.
func (n *Network) elementChanges(ctx context.Context, a alloc) (del, add []string, err error) {
	sets, err := n.sets(ctx)
	if err != nil {
		return nil, nil, err
	}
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
	return del, add, nil
}

func (n *Network) ensureElements(ctx context.Context, a alloc) error {
	sets, err := n.sets(ctx)
	if err != nil {
		return err
	}
	del, add, err := n.elementChanges(ctx, a)
	if err != nil || len(del)+len(add) == 0 {
		return err
	}
	// a network that was not there begins closed, whatever a removal that was cut off left
	if !slices.ContainsFunc(sets["src"], func(e string) bool { return belongs(a, "src", e) }) {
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
