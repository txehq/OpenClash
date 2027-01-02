//go:build linux

package router

import (
	"fmt"
	"strings"

	"github.com/txehq/OpenClash/office/internal/config"
	"github.com/txehq/OpenClash/office/internal/numbering"
)

const (
	table        = "oc_office"
	neverOffload = "never-offload"
	// madeBy is the comment of both tables. One of that name without it is someone else's.
	madeBy = "made by openclash-office"
	// ifacePrefix is how numbering names every engineer interface. The rules match not the name but
	// the group: the kernel gives it to an interface in the step that makes it, so what has no
	// element in a set yet is refused, and an interface of someone else with such a name is left alone.
	ifacePrefix = "oceng"
	// passBit and coreBit are added to the mark base. the configuration keeps them free, numbering checks them for clashes.
	passBit = config.PassedMark // traffic this table has passed: what the rules in fw4 accept
	coreBit = config.ConnMark   // what a core sends itself; package instances sets it as routing-mark
	maxSlot = 254
)

// Portal is the section portal of /etc/config/oc-office.
type Portal struct {
	Enabled             bool
	Host                string // the name the portal answers to; empty: no name is answered
	Port, HTTPPort, DNS int
	Control             int // the first of the ten ports of the control instance
}

func passMark(a numbering.Alloc) uint32 { return base(a) | passBit }

// private is every range an engineer or a core must not reach.
const private = "0.0.0.0/8, 10.0.0.0/8, 100.64.0.0/10, 127.0.0.0/8, 169.254.0.0/16, 172.16.0.0/12, 192.0.0.0/24, 192.168.0.0/16, 198.18.0.0/15, 224.0.0.0/3"

// script makes the table, or gives the one that exists these rules in one step. The sets keep
// their elements, above all those of the gate, so a new version or setting opens and closes
// nothing.
//
// Five facts decide how the chains are:
//   - Every nat chain runs at the same point, dstnat (-100), whatever its priority says; that
//     only orders them among themselves. Ours is before fw4's, so nobody else redirects an
//     engineer's packet.
//   - A tproxy rule ties a packet to a socket. One of OpenClash instance 1 can do that between
//     prerouting and after_mangle. For UDP our own tproxy follows and wins; what else carries a
//     foreign mark then is dropped. Without a core that listens a tproxy rule does not match, and
//     the packet would go on to a service of the router on the port it was sent to: it is dropped.
//   - What a core sends leaves only where nothing but a default route leads, and only by one
//     (uplinks.go). So an office host with a public address is as far away for a core as one with a
//     private address, also when its network is behind the same gateway as the internet.
//   - An engineer's interface can be down or gone while the table is there, as at a restart of the network.
//     Then the default route leads to the engineer's network too, and the policy rules do not refuse that:
//     they ask the router's own routes. So what goes to an engineer's address by another interface is
//     dropped here, whoever sent it. Only the gateway addresses are reached by another one, loopback.
//   - A drop is final and an accept ends only its own chain. So this table can refuse what fw4
//     accepts, and needs fw4's consent for the rest (fw4.go).
func script(mark uint32, p Portal) string {
	r := strings.NewReplacer(
		"CONTROL", fmt.Sprintf("%d-%d", p.Control, p.Control+9), "MADE_BY", madeBy,
		"PASS", fmt.Sprintf("%#x", mark|passBit),
		"CORES", fmt.Sprintf("%#x-%#x", mark|coreBit, mark|coreBit+maxSlot),
		"PRIVATE", "{ "+private+" }",
		"GROUP", fmt.Sprint(linkGroup),
		"PORT_TLS", fmt.Sprint(p.Port), "PORT_HTTP", fmt.Sprint(p.HTTPPort), "PORT_DNS", fmt.Sprint(p.DNS),
	)
	t := rules
	if !p.Enabled {
		var keep []string
		for _, l := range strings.Split(t, "\n") {
			if !strings.Contains(l, "portal:") {
				keep = append(keep, l)
			}
		}
		t = strings.Join(keep, "\n")
	}
	return r.Replace(t)
}

// Every rule of the portal has a comment that starts with "portal:". script leaves them out while
// the portal is turned off, and PortalOnly is the same as Blocked then.
const rules = `add table inet oc_office { comment "MADE_BY"; }
flush table inet oc_office
table inet oc_office {
	set open { type ifname; }
	set portal { type ifname; }
	set src { type ifname . ipv4_addr; flags interval; }
	set gateways { type ifname . ipv4_addr; }
	set cidrs { type ipv4_addr; flags interval; }
	set pool { type ifname . ipv4_addr; flags interval; }
	set own { type ifname . mark; }
	set office { type ipv4_addr . inet_proto . inet_service; }
	set joining { type ipv4_addr . inet_proto . inet_service; }
	set ports { type inet_service; flags interval; }
	set ways { type ifname; }
	set gates { type ifname . ipv4_addr; }
	set gates6 { type ifname . ipv6_addr; }
	set inside { type ipv4_addr; flags interval; }
	set inside6 { type ipv6_addr; flags interval; }
	map to_mark { type ifname : mark; }
	map to_redir { type ifname : inet_service; }
	map to_tproxy { type ifname : inet_service; }
	map to_dns { type ifname : inet_service; }

	chain prerouting {
		type filter hook prerouting priority mangle - 15; policy accept;
		iifgroup GROUP goto engineer
		meta mark PASS meta mark set 0x0 comment "only this table gives the mark"
		iif "lo" accept
		ip saddr @cidrs counter drop comment "forged engineer address"
		ip daddr @cidrs ct direction reply ct state established meta mark set PASS accept
		ip daddr @cidrs counter drop comment "to an engineer network from elsewhere"
	}
	chain engineer {
		meta mark set 0x0
		meta nfproto != ipv4 counter drop comment "IPv6"
		udp sport 68 udp dport 67 ip saddr 0.0.0.0 meta mark set PASS counter accept comment "DHCP"
		iifname . ip saddr != @src counter drop comment "forged source"
		udp sport 68 udp dport 67 meta mark set PASS counter accept comment "DHCP renewal"
		tcp flags & (fin | syn | rst | ack) != syn ct state new counter goto refuse comment "of an ended connection"
		iifname @portal iifname . ip daddr @gateways tcp dport { 80, 443 } meta mark set PASS counter accept comment "portal: page"
		iifname @portal iifname != @open meta l4proto { tcp, udp } th dport 53 meta mark set PASS counter accept comment "portal: its name"
		iifname != @open counter goto refuse comment "closed"
		meta l4proto { tcp, udp } th dport 53 meta mark set iifname map @to_mark counter accept comment "DNS"
		ip daddr . meta l4proto . th dport @joining counter drop comment "office service that is being added"
		ip daddr . meta l4proto . th dport @office ct state new ct expectation set "never-offload"
		ip daddr . meta l4proto . th dport @office meta mark set PASS counter accept comment "office service"
		iifname . ip daddr != @pool ip daddr PRIVATE counter goto refuse comment "private"
		fib daddr type != unicast counter goto refuse comment "the router itself"
		meta l4proto { tcp, udp } meta mark set iifname map @to_mark counter accept comment "to the core"
		counter drop comment "other protocols"
	}
	chain refuse {
		meta l4proto tcp reject with tcp reset
		drop
	}
	chain dstnat {
		type nat hook prerouting priority mangle - 10; policy accept;
		iifgroup != GROUP accept
		iifname . ip daddr @gateways meta mark PASS tcp dport 443 redirect to :PORT_TLS comment "portal: page"
		iifname . ip daddr @gateways meta mark PASS tcp dport 80 redirect to :PORT_HTTP comment "portal: page"
		iifname != @open meta mark PASS meta l4proto { tcp, udp } th dport 53 redirect to :PORT_DNS comment "portal: its name"
		meta mark PASS accept
		meta l4proto { tcp, udp } th dport 53 redirect to :iifname map @to_dns
		meta l4proto tcp redirect to :iifname map @to_redir
	}
	chain after_mangle {
		type filter hook prerouting priority mangle + 10; policy accept;
		iifgroup != GROUP accept
		meta mark PASS accept
		udp dport != 53 tproxy ip to 127.0.0.1:iifname map @to_tproxy meta mark set iifname map @to_mark accept
		udp dport != 53 counter drop comment "no core listens"
		iifname . meta mark != @own counter drop comment "taken by a rule of someone else"
	}
	chain input {
		type filter hook input priority filter - 10; policy accept;
		iifgroup != GROUP goto elsewhere
		iifname . meta mark @own meta l4proto tcp ct status & dnat != dnat counter drop comment "not redirected to the core"
		iifname . meta mark @own udp dport 53 counter drop comment "not redirected to the core"
		iifname . meta mark @own meta mark set PASS counter accept comment "to the core"
		meta mark PASS udp dport 67 accept
		meta mark PASS tcp dport { PORT_TLS, PORT_HTTP } counter accept comment "portal: page"
		meta mark PASS meta l4proto { tcp, udp } th dport PORT_DNS counter accept comment "portal: its name"
		counter drop
	}
	chain elsewhere {
		iif "lo" accept
		ct direction reply accept
		fib daddr type != { local, broadcast, anycast, multicast } accept
		meta l4proto { tcp, udp } th dport @ports counter goto refuse comment "a core's port from elsewhere"
		meta l4proto { tcp, udp } th dport CONTROL counter goto refuse comment "a core's port from elsewhere"
	}
	chain forward {
		type filter hook forward priority filter - 10; policy accept;
		ip daddr @cidrs oifgroup != GROUP counter drop comment "to an engineer by another way"
		iifgroup GROUP oifgroup GROUP counter drop
		iifgroup GROUP meta mark PASS ip daddr . meta l4proto . th dport @office counter accept comment "office service"
		iifgroup GROUP counter drop
		oifname @open ct direction reply ct state established ip saddr . meta l4proto . th sport @office meta mark set PASS counter accept comment "answer of an office service"
		oifgroup GROUP counter drop
	}
	chain output {
		type filter hook output priority filter - 10; policy accept;
		ip daddr @cidrs oifgroup != GROUP oif != "lo" counter drop comment "to an engineer by another way"
		meta mark CORES ct direction original goto core
		oifgroup != GROUP accept
		udp sport 67 udp dport 68 accept
		tcp flags & rst == rst accept
		oifname @open ct direction reply accept
		oifname @portal tcp sport { PORT_TLS, PORT_HTTP } ct direction reply accept comment "portal: page"
		oifname @portal meta l4proto { tcp, udp } th sport PORT_DNS ct direction reply accept comment "portal: its name"
		counter drop
	}
	chain core {
		fib daddr type local counter reject comment "a core to the router"
		ip daddr PRIVATE counter reject comment "a core to a private network"
		ip6 daddr { ::/127, fc00::/7, fe80::/10, ff00::/8 } counter reject comment "a core to a private network"
		ip daddr @inside counter reject comment "a core to where a route leads"
		ip6 daddr @inside6 counter reject comment "a core to where a route leads"
		oifname @ways accept
		oifname . rt ip nexthop @gates accept
		oifname . rt ip6 nexthop @gates6 accept
		counter reject comment "a core not by a default route"
	}
}
`

// portBlock is every port of an engineer's core, those without a use too.
func portBlock(a numbering.Alloc) string { return fmt.Sprintf("%d-%d", a.Ports.HTTP, a.Ports.HTTP+9) }

// elements is what an engineer has in the sets and maps, as nft reads and lists it.
func elements(a numbering.Alloc) map[string]string {
	i := a.Iface
	return map[string]string{
		"src":       fmt.Sprintf("%s . %s", i, a.CIDR),
		"gateways":  fmt.Sprintf("%s . %s", i, a.Gateway),
		"cidrs":     a.CIDR.String(),
		"pool":      fmt.Sprintf("%s . %s", i, a.FakeIP),
		"own":       fmt.Sprintf("%s . %d", i, a.Mark),
		"ports":     portBlock(a),
		"to_mark":   fmt.Sprintf("%s : %d", i, a.Mark),
		"to_redir":  fmt.Sprintf("%s : %d", i, a.Ports.Redir),
		"to_tproxy": fmt.Sprintf("%s : %d", i, a.Ports.TProxy),
		"to_dns":    fmt.Sprintf("%s : %d", i, a.Ports.DNS),
	}
}
