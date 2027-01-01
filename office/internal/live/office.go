package live

import (
	"net/netip"
	"regexp"
	"slices"
	"strconv"

	"github.com/txehq/OpenClash/office/internal/config"
)

// How the office network marks what it makes. Names alone say nothing about the owner, and neither
// does the number 204 on a rule or a route, which anybody may use: such a one is only ours when it
// also has the whole form of one (OfficeRule, OfficeNumbers.Route).
const (
	OfficeRuleProtocol = 204    // who made it: on each policy rule and each route of its route tables
	OfficeLinkGroup    = 0x6f63 // the group of its interfaces

	officeSlots = 254
	mainTable   = 254
)

// OfficeNumbers are the numbers that rules and routes of the office network can have.
type OfficeNumbers struct {
	Marks []uint32       // each mark_base
	Nets  []netip.Prefix // engineer networks, or ranges that only they are in
}

// OfficeRule is a policy rule with protocol 204.
type OfficeRule struct {
	Priority    int
	Iif         string
	Dst         netip.Prefix // not valid: to everywhere
	Mark, Table uint32       // 0: none
	Prohibit    bool
	More        bool // it has another condition, which ours never have
}

var officeIface = regexp.MustCompile(`^oceng([1-9][0-9]{0,2})$`)

// OfficeSlot is the slot of an engineer interface, or 0.
func OfficeSlot(iface string) uint32 {
	if m := officeIface.FindStringSubmatch(iface); m != nil {
		if n, _ := strconv.Atoi(m[1]); n <= officeSlots {
			return uint32(n)
		}
	}
	return 0
}

// Rule says whether the rule is one of the six of an engineer network.
func (o OfficeNumbers) Rule(r OfficeRule) bool {
	slot := OfficeSlot(r.Iif)
	mark := func(of func(base uint32) uint32) bool {
		return slices.ContainsFunc(o.Marks, func(b uint32) bool { return r.Mark == of(b) })
	}
	passed := func(b uint32) uint32 { return b | config.PassedMark }
	main := r.Table == mainTable && !r.Prohibit
	stop := r.Prohibit && r.Table == 0 && r.Mark == 0
	from := slot != 0 && !r.Dst.IsValid()
	to := r.Dst.IsValid() && o.net(r.Dst)
	if r.More {
		return false
	}
	switch r.Priority {
	case 401:
		return from && !r.Prohibit && r.Table == r.Mark && mark(func(b uint32) uint32 { return b + slot })
	case 402:
		return from && main && mark(passed)
	case 403:
		return from && stop
	case 404:
		return to && main && r.Iif == "lo" && r.Mark == 0
	case 405:
		return to && main && r.Iif == "" && mark(passed)
	case 406:
		return to && stop && r.Iif == ""
	}
	return false
}

// Route says whether a route with protocol 204 is one of the two of an engineer's route table.
// A dst that is not valid is the default route; more: it has anything else, such as a metric.
func (o OfficeNumbers) Route(table uint32, kind, dev string, dst netip.Prefix, more bool) bool {
	return !more && slices.ContainsFunc(o.Marks, func(b uint32) bool { return table > b && table <= b+officeSlots }) &&
		(kind == "local" && dev == "lo" && !dst.IsValid() || kind == "throw" && dst.IsValid() && o.net(dst))
}

func (o OfficeNumbers) net(p netip.Prefix) bool {
	return p.Bits() == 24 && slices.ContainsFunc(o.Nets, func(n netip.Prefix) bool { return n.Bits() <= 24 && n.Contains(p.Addr()) })
}
