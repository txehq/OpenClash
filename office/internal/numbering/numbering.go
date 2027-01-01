// Package numbering gives an engineer a slot, and the instance, VLAN, network, ports, mark,
// route table and fake-IP pool that follow from it. It refuses what clashes with anything
// the router uses; it never moves an engineer or takes a number that is in use.
package numbering

import (
	"encoding/binary"
	"fmt"
	"net/netip"
	"slices"

	"github.com/txehq/OpenClash/office/internal/config"
	"github.com/txehq/OpenClash/office/internal/live"
)

// ControlInstance is the control instance; engineer slot s uses ControlInstance+s.
const ControlInstance = 10

// portsPerInstance is the distance between the ports of two instances. It, and the order of
// the ports in plan, are those of luci-app-openclash for instances 10 and up.
const portsPerInstance = 10

type Ports struct {
	Redir  int `json:"redir"`
	TProxy int `json:"tproxy"`
	Mixed  int `json:"mixed"`
	Socks  int `json:"socks"`
	HTTP   int `json:"http"`
	DNS    int `json:"dns"`
	API    int `json:"api"`
}

func (p Ports) all() []int {
	return []int{p.Redir, p.TProxy, p.Mixed, p.Socks, p.HTTP, p.DNS, p.API}
}

// Alloc is everything one slot owns. It is stored with the engineer, so a later change of
// the configuration does not renumber anyone. Slot 0 is the control instance, which has no
// VLAN and no network.
type Alloc struct {
	Slot     int          `json:"slot"`
	Instance int          `json:"instance"`
	VLAN     int          `json:"vlan,omitempty"`
	CIDR     netip.Prefix `json:"cidr,omitzero"`
	Gateway  netip.Addr   `json:"gateway,omitzero"` // the router in that network
	Iface    string       `json:"iface,omitempty"`  // the interface this feature makes for it
	Ports    Ports        `json:"ports"`
	Mark     uint32       `json:"mark"`
	Table    uint32       `json:"table"`
	FakeIP   netip.Prefix `json:"fakeip"`
	// Reserved says that the numbers were given out and nothing was made with them yet. What the
	// router has under them is then somebody else's.
	Reserved bool `json:"reserved,omitempty"`
}

// plan is the allocation of a slot without its fake-IP pool.
func plan(c config.Config, slot int) Alloc {
	p := c.PortBase + slot*portsPerInstance
	a := Alloc{
		Slot:     slot,
		Instance: ControlInstance + slot,
		Ports:    Ports{HTTP: p, Socks: p + 1, Redir: p + 2, Mixed: p + 3, DNS: p + 4, TProxy: p + 5, API: p + 6},
		Mark:     c.MarkBase + uint32(slot),
		Table:    c.MarkBase + uint32(slot),
	}
	if slot > 0 {
		a.VLAN = c.VLANBase + slot
		net := add(c.CIDRBase.Addr(), uint32(slot)<<8)
		a.CIDR = netip.PrefixFrom(net, 24)
		a.Gateway = add(net, 1)
		a.Iface = fmt.Sprintf("oceng%d", slot)
	}
	return a
}

func add(a netip.Addr, n uint32) netip.Addr {
	b := a.As4()
	binary.BigEndian.PutUint32(b[:], binary.BigEndian.Uint32(b[:])+n)
	return netip.AddrFrom4(b)
}

// pools lists the free fake-IP pools in the order they are handed out, and why the others
// are not.
func pools(c config.Config, snap live.Snapshot, taken []Alloc) (free []netip.Prefix, skipped []string) {
	used := map[string]bool{}
	skip := func(why string) {
		if !used[why] {
			used[why] = true
			skipped = append(skipped, why)
		}
	}
	for _, pool := range c.FakeIPPools {
		if pool.Bits() > c.FakeIPPrefix {
			continue
		}
	next:
		for i := uint32(0); i < 1<<(c.FakeIPPrefix-pool.Bits()); i++ {
			p := netip.PrefixFrom(add(pool.Addr(), i<<(32-c.FakeIPPrefix)), c.FakeIPPrefix)
			for _, t := range taken {
				if t.FakeIP.Overlaps(p) {
					continue next
				}
			}
			for _, in := range snap.Instances {
				if in.FakeIP.IsValid() && in.FakeIP.Overlaps(p) && !owned(taken, in.Number) {
					skip(fmt.Sprintf("OpenClash instance %d uses %s", in.Number, in.FakeIP))
					continue next
				}
			}
			for _, n := range snap.Nets {
				if n.Prefix.Overlaps(p) {
					skip(fmt.Sprintf("%s uses %s", n.Where, n.Prefix))
					continue next
				}
			}
			free = append(free, p)
		}
	}
	return free, skipped
}

func owned(taken []Alloc, instance int) bool {
	for _, t := range taken {
		if t.Instance == instance && !t.Reserved {
			return true
		}
	}
	return false
}

// Check finds every clash of the configuration with the router and with the numbers
// already given out (taken, the control instance included). A problem with Slot 0 concerns
// everyone; one with a slot only keeps that slot from being used.
func Check(c config.Config, snap live.Snapshot, taken []Alloc) []config.Problem {
	var out []config.Problem
	bySlot := map[int]Alloc{}
	for _, t := range taken {
		bySlot[t.Slot] = t
	}
	for _, t := range taken { // also those above a limit that was lowered
		if t.Reserved {
			out = append(out, Recheck(c, snap, t, taken)...)
			continue
		}
		out = append(out, checkPool(t, snap)...)
		out = append(out, checkOwn(t, snap)...)
	}
	for _, f := range snap.Foreign {
		out = append(out, clash(0, "", "%s exists and was not made by the office network, which needs the name: remove or rename it", f))
	}
	for _, f := range snap.Notes {
		out = append(out, config.Problem{Code: "foreign", Message: f, Note: true})
	}
	for _, name := range snap.Names { // those of the slots come below, with their slot
		if s := int(live.OfficeSlot(name)); s == 0 || s > c.MaxEngineers && bySlot[s].Iface != name {
			out = append(out, clash(0, "", "the interface %s exists and was not made by the office network, which uses names that begin with oceng: rename it", name))
		}
	}
	out = append(out, checkMoved(c, taken)...)
	out = append(out, checkPortal(c, snap, taken)...)
	for slot := 0; slot <= c.MaxEngineers; slot++ {
		if _, ok := bySlot[slot]; ok {
			continue
		}
		out = append(out, checkNew(plan(c, slot), snap, taken)...)
	}
	free, skipped := pools(c, snap, taken)
	if need := c.MaxEngineers + 1 - len(taken); len(free) < need {
		msg := fmt.Sprintf("%d more fake-IP pools of /%d are needed and %d are free", need, c.FakeIPPrefix, len(free))
		for _, s := range skipped {
			msg += "; " + s
		}
		out = append(out, config.Problem{Code: "capacity", Field: "fakeip_pool", Message: msg + ". Add another range to fakeip_pool"})
	}
	// one address shows up as an interface, a route and a configuration section
	seen, uniq := map[config.Problem]bool{}, out[:0]
	for _, p := range out {
		if !seen[p] {
			seen[p] = true
			uniq = append(uniq, p)
		}
	}
	return uniq
}

// Recheck finds what clashes with numbers that were given out before, when nothing was made with them
// yet. taken may hold them too.
func Recheck(c config.Config, snap live.Snapshot, a Alloc, taken []Alloc) []config.Problem {
	a.Reserved = true
	others := slices.DeleteFunc(slices.Clone(taken), func(t Alloc) bool { return t.Slot == a.Slot })
	return append(checkNew(a, snap, others), checkPool(a, snap)...)
}

// checkMoved finds settings that were changed while engineers exist. They keep their numbers, but the
// portal works out its addresses from the settings.
func checkMoved(c config.Config, taken []Alloc) []config.Problem {
	var out []config.Problem
	for _, t := range taken {
		if t.Slot == 0 {
			// the firewall closes the control instance's ports by this setting
			if now := plan(c, 0).Ports.HTTP; now != t.Ports.HTTP {
				out = append(out, config.Problem{Code: "config", Field: "port_base",
					Message: fmt.Sprintf("port_base was changed while the control instance exists: it keeps the ports from %d, and the firewall protects those from %d. Set it back", t.Ports.HTTP, now)})
			}
			continue
		}
		if now := plan(c, t.Slot).CIDR; now != t.CIDR {
			out = append(out, config.Problem{Code: "config", Field: "cidr_base", Slot: t.Slot,
				Message: fmt.Sprintf("cidr_base was changed while engineer slot %d exists: it keeps %s, and the portal listens on %s. Set it back, or add %s with the portal's port to portal.listen", t.Slot, t.CIDR, now, t.Gateway)})
		}
		if t.Slot > c.MaxEngineers {
			out = append(out, config.Problem{Code: "config", Field: "max_engineers", Slot: t.Slot,
				Message: fmt.Sprintf("engineer slot %d is in use and max_engineers is %d, so the portal does not listen there", t.Slot, c.MaxEngineers)})
		}
	}
	return out
}

// checkPortal finds what else uses the portal's ports. Its own sockets do not count.
func checkPortal(c config.Config, snap live.Snapshot, taken []Alloc) []config.Problem {
	var out []config.Problem
	if !c.Portal.Enabled {
		return nil
	}
	for _, p := range c.Portal.Ports() {
		for _, q := range snap.Ports {
			if q.Number == p.Port && !q.Portal {
				out = append(out, clash(0, p.Field, "port %d is used by %s", p.Port, q.Where))
			}
		}
		for _, t := range taken {
			if slices.Contains(t.Ports.all(), p.Port) {
				out = append(out, clash(0, p.Field, "port %d is used by instance %d", p.Port, t.Instance))
			}
		}
	}
	for _, l := range c.Portal.Listen {
		for _, q := range snap.Ports {
			if q.Number == int(l.Addr.Port()) && !q.Portal && !q.UDP && q.On(l.Addr.Addr()) {
				out = append(out, clash(0, l.Field, "%s is used by %s", l.Addr, q.Where))
			}
		}
		for _, t := range taken { // a core listens on every address
			if slices.Contains(t.Ports.all(), int(l.Addr.Port())) {
				out = append(out, clash(0, l.Field, "port %d is used by instance %d", l.Addr.Port(), t.Instance))
			}
		}
	}
	return out
}

func clash(slot int, field, format string, a ...any) config.Problem {
	return config.Problem{Code: "clash", Field: field, Slot: slot, Message: fmt.Sprintf(format, a...)}
}

// checkNew compares a slot nobody has with the router and the slots in use.
func checkNew(a Alloc, snap live.Snapshot, taken []Alloc) []config.Problem {
	var out []config.Problem
	for _, in := range snap.Instances {
		if in.Number == a.Instance {
			out = append(out, clash(a.Slot, "instance", "OpenClash instance %d already exists and is not managed here", a.Instance))
		}
	}
	out = append(out, checkNames(a, snap)...)
	for _, v := range snap.VLANs {
		if a.VLAN != 0 && v.ID == a.VLAN {
			out = append(out, clash(a.Slot, "vlan_base", "VLAN %d is used by %s", a.VLAN, v.Where))
		}
	}
	for _, n := range snap.Nets {
		if a.CIDR.IsValid() && n.Prefix.Overlaps(a.CIDR) {
			out = append(out, clash(a.Slot, "cidr_base", "%s overlaps %s, used by %s", a.CIDR, n.Prefix, n.Where))
		}
	}
	for _, p := range a.Ports.all() {
		for _, q := range snap.Ports {
			if p == q.Number {
				out = append(out, clash(a.Slot, "port_base", "port %d is used by %s", p, q.Where))
			}
		}
	}
	marks := []uint32{a.Mark, a.Mark | config.ConnMark}
	if a.Slot == 0 {
		marks = append(marks, a.Mark|config.PassedMark)
	}
	for _, m := range snap.Marks {
		for _, mark := range marks {
			if mark&m.Mask == m.Value {
				out = append(out, clash(a.Slot, "mark_base", "mark %#x is used by %s", mark, m.Where))
			}
		}
	}
	for _, t := range snap.Tables {
		if t.ID == a.Table {
			out = append(out, clash(a.Slot, "mark_base", "route table %d is used by %s", a.Table, t.Where))
		}
	}
	for _, t := range taken {
		who := fmt.Sprintf("engineer slot %d", t.Slot)
		if t.Slot == 0 {
			who = "the control instance"
		}
		if t.Instance == a.Instance {
			out = append(out, clash(a.Slot, "instance", "instance %d is used by %s", a.Instance, who))
		}
		if a.VLAN != 0 && t.VLAN == a.VLAN {
			out = append(out, clash(a.Slot, "vlan_base", "VLAN %d is used by %s", a.VLAN, who))
		}
		if a.CIDR.IsValid() && t.CIDR.IsValid() && t.CIDR.Overlaps(a.CIDR) {
			out = append(out, clash(a.Slot, "cidr_base", "%s is used by %s", a.CIDR, who))
		}
		if t.Mark-uint32(t.Slot) != a.Mark-uint32(a.Slot) { // one firewall table knows one mark base
			out = append(out, clash(a.Slot, "mark_base", "%s has mark %#x from another mark_base: it cannot change while there are engineers", who, t.Mark))
		}
		if t.Mark == a.Mark || t.Table == a.Table {
			out = append(out, clash(a.Slot, "mark_base", "mark %#x is used by %s", a.Mark, who))
		}
		for _, p := range a.Ports.all() {
			for _, q := range t.Ports.all() {
				if p == q {
					out = append(out, clash(a.Slot, "port_base", "port %d is used by %s", p, who))
				}
			}
		}
	}
	return out
}

// checkPool finds something else that took a fake-IP pool after it was given out.
func checkPool(a Alloc, snap live.Snapshot) []config.Problem {
	var out []config.Problem
	for _, in := range snap.Instances {
		if (in.Number != a.Instance || a.Reserved) && in.FakeIP.IsValid() && in.FakeIP.Overlaps(a.FakeIP) {
			out = append(out, clash(a.Slot, "fakeip_pool", "fake-IP pool %s of instance %d overlaps %s of OpenClash instance %d", a.FakeIP, a.Instance, in.FakeIP, in.Number))
		}
	}
	for _, n := range snap.Nets {
		if n.Prefix.Overlaps(a.FakeIP) && (n.Instance != a.Instance || a.Reserved) {
			out = append(out, clash(a.Slot, "fakeip_pool", "fake-IP pool %s of instance %d overlaps %s, used by %s", a.FakeIP, a.Instance, n.Prefix, n.Where))
		}
	}
	return out
}

// checkOwn finds something else that took an engineer's VLAN or network later. The engineer's own
// interface is not a clash.
func checkOwn(a Alloc, snap live.Snapshot) []config.Problem {
	var out []config.Problem
	if a.Slot == 0 {
		return out
	}
	out = append(out, checkNames(a, snap)...)
	for _, t := range snap.Tables { // ours are not among them
		if t.ID == a.Table {
			out = append(out, clash(a.Slot, "mark_base", "route table %d of this engineer is also used by %s", a.Table, t.Where))
		}
	}
	for _, v := range snap.VLANs {
		if v.ID == a.VLAN && v.Dev != a.Iface {
			out = append(out, clash(a.Slot, "vlan_base", "VLAN %d of this engineer is also used by %s", a.VLAN, v.Where))
		}
	}
	for _, n := range snap.Nets {
		if n.Prefix.Overlaps(a.CIDR) && n.Dev != a.Iface && n.Instance != a.Instance {
			out = append(out, clash(a.Slot, "cidr_base", "%s of this engineer overlaps %s, used by %s", a.CIDR, n.Prefix, n.Where))
		}
	}
	return out
}

// checkNames finds an interface of someone else that is called like this engineer's.
func checkNames(a Alloc, snap live.Snapshot) []config.Problem {
	if a.Iface == "" || !slices.Contains(snap.Names, a.Iface) {
		return nil
	}
	return []config.Problem{clash(a.Slot, "", "the interface %s exists and was not made by the office network, which needs the name: rename it", a.Iface)}
}

// Next allocates the lowest free slot, or the control instance when control is set. It
// returns the problems that forbid it; a clash is never worked around by taking another slot. The
// control instance may be allocated anew as long as its numbers are only reserved.
func Next(c config.Config, snap live.Snapshot, taken []Alloc, control bool) (Alloc, []config.Problem) {
	slot := 0
	if control {
		taken = slices.DeleteFunc(slices.Clone(taken), func(t Alloc) bool { return t.Slot == 0 })
	} else {
		used := map[int]bool{}
		for _, t := range taken {
			used[t.Slot] = true
		}
		for slot = 1; used[slot]; slot++ {
		}
		if slot > c.MaxEngineers {
			return Alloc{}, []config.Problem{{Code: "no_free_slot", Field: "max_engineers",
				Message: fmt.Sprintf("all %d engineer slots are in use", c.MaxEngineers)}}
		}
	}
	var stop []config.Problem
	for _, p := range Check(c, snap, taken) {
		if !p.Note && (p.Slot == 0 || p.Slot == slot) {
			stop = append(stop, p)
		}
	}
	if len(stop) > 0 {
		return Alloc{}, stop
	}
	a := plan(c, slot)
	free, _ := pools(c, snap, taken)
	a.FakeIP, a.Reserved = free[0], true
	return a, nil
}
