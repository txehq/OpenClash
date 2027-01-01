// Package numbering gives an engineer a slot, and the instance, VLAN, network, ports, mark,
// route table and fake-IP pool that follow from it. It refuses what clashes with anything
// the router uses; it never moves an engineer or takes a number that is in use.
package numbering

import (
	"encoding/binary"
	"fmt"
	"net/netip"
	"slices"
	"strings"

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
		if t.Instance == instance {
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
		out = append(out, checkOwn(t, snap)...)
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

// checkMoved finds settings that were changed while engineers exist. They keep their numbers, but the
// portal works out its addresses from the settings.
func checkMoved(c config.Config, taken []Alloc) []config.Problem {
	var out []config.Problem
	var moved []string
	for _, t := range taken {
		if t.Slot == 0 {
			continue
		}
		if now := plan(c, t.Slot).CIDR; now != t.CIDR {
			moved = append(moved, fmt.Sprintf("slot %d has %s, not %s", t.Slot, t.CIDR, now))
		}
		if t.Slot > c.MaxEngineers {
			out = append(out, config.Problem{Code: "config", Field: "max_engineers", Slot: t.Slot,
				Message: fmt.Sprintf("engineer slot %d is in use and max_engineers is %d: the portal does not listen there", t.Slot, c.MaxEngineers)})
		}
	}
	if len(moved) > 0 {
		msg := strings.Join(moved[:min(3, len(moved))], ", ")
		if n := len(moved) - 3; n > 0 {
			msg += fmt.Sprintf(" and %d more", n)
		}
		out = append(out, config.Problem{Code: "config", Field: "cidr_base", Message: "cidr_base was changed while engineers exist. They keep their networks, and the portal does not reach them: " +
			msg + ". Set it back, or delete and add these engineers again"})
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

// checkOwn finds something else that took an engineer's VLAN, network or fake-IP pool later. The
// engineer's own interface is not a clash.
func checkOwn(a Alloc, snap live.Snapshot) []config.Problem {
	var out []config.Problem
	for _, in := range snap.Instances {
		if in.Number != a.Instance && in.FakeIP.IsValid() && in.FakeIP.Overlaps(a.FakeIP) {
			out = append(out, clash(a.Slot, "fakeip_pool", "fake-IP pool %s of instance %d overlaps %s of OpenClash instance %d", a.FakeIP, a.Instance, in.FakeIP, in.Number))
		}
	}
	for _, n := range snap.Nets {
		if n.Prefix.Overlaps(a.FakeIP) && n.Instance != a.Instance {
			out = append(out, clash(a.Slot, "fakeip_pool", "fake-IP pool %s of instance %d overlaps %s, used by %s", a.FakeIP, a.Instance, n.Prefix, n.Where))
		}
	}
	if a.Slot == 0 {
		return out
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

// Next allocates the lowest free slot, or the control instance when control is set. It
// returns the problems that forbid it; a clash is never worked around by taking another slot.
func Next(c config.Config, snap live.Snapshot, taken []Alloc, control bool) (Alloc, []config.Problem) {
	slot := 0
	if !control {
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
		if p.Slot == 0 || p.Slot == slot {
			stop = append(stop, p)
		}
	}
	if len(stop) > 0 {
		return Alloc{}, stop
	}
	a := plan(c, slot)
	free, _ := pools(c, snap, taken)
	a.FakeIP = free[0]
	return a, nil
}
