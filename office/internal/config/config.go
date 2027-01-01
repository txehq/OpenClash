// Package config reads /etc/config/oc-office.
package config

import (
	"fmt"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"unicode"

	"github.com/txehq/OpenClash/office/internal/uci"
)

// MaxSlots is the hard ceiling of engineers: one /24 and one slot number each.
const MaxSlots = 254

// Problem is one reason why the feature cannot be used as configured. Slot is set when it
// concerns a single engineer slot; the others concern everyone.
type Problem struct {
	Code    string `json:"code"`
	Field   string `json:"field,omitempty"`
	Slot    int    `json:"slot,omitempty"`
	Message string `json:"message"`
}

type Config struct {
	Enabled      bool
	MaxEngineers int
	VLANBase     int
	CIDRBase     netip.Prefix
	PortBase     int
	MarkBase     uint32
	FakeIPPools  []netip.Prefix
	FakeIPPrefix int
	Issuer       string
	ClientID     string
	WiFiByHand   bool   // a person enters the Wi-Fi passwords in the controller
	WiFiName     string // the network name they are for
	Portal       Portal
}

// Portal is the section of oc-portal, as far as its ports can clash with something. It listens on
// them at the gateway address of each engineer network, and at the addresses in Listen.
type Portal struct {
	Enabled                 bool
	Port, HTTPPort, DNSPort int
	Listen                  []Listener
}

// Listener is an entry of the list portal.listen or portal.listen_http, which Field names.
type Listener struct {
	Field string
	Addr  netip.AddrPort
}

// Ports are the portal's ports by the name of their option.
func (p Portal) Ports() []PortOption {
	return []PortOption{{"portal.port", p.Port}, {"portal.http_port", p.HTTPPort}, {"portal.dns_port", p.DNSPort}}
}

type PortOption struct {
	Field string
	Port  int
}

// MarkBits are added to an engineer's mark by the firewall, so the marks themselves must be free
// of them: one for connections, and one for what has passed the feature's table.
const (
	ConnMark   = 0x10000
	PassedMark = 0x20000
)

// Default is the configuration of an empty file.
func Default() Config {
	return Config{
		MaxEngineers: 31,
		VLANBase:     400,
		CIDRBase:     netip.MustParsePrefix("10.40.0.0/16"),
		PortBase:     20000,
		MarkBase:     0x4000,
		FakeIPPools:  []netip.Prefix{netip.MustParsePrefix("198.19.0.0/16")},
		FakeIPPrefix: 21,
		WiFiByHand:   true,
		Portal:       Portal{Port: 19443, HTTPPort: 19080, DNSPort: 19053},
	}
}

// Load reads the file. Values that cannot be used are reported as problems and keep their
// default, so that the daemon can still serve and say what is wrong; an unreadable file is
// an error.
func Load(path string) (Config, []Problem, error) {
	c := Default()
	sections, err := uci.Load(path)
	if err != nil {
		return c, nil, err
	}
	var problems []Problem
	bad := func(field, format string, a ...any) {
		problems = append(problems, Problem{Code: "config", Field: field, Message: fmt.Sprintf(format, a...)})
	}
	for _, s := range sections {
		number := func(field string, min, max int, set func(int)) {
			v := s.Get(field, "")
			if v == "" {
				return
			}
			n, err := strconv.ParseInt(v, 0, 64)
			if err != nil || n < int64(min) || n > int64(max) {
				if s.Type == "portal" {
					field = "portal." + field
				}
				bad(field, "%s must be a number from %d to %d", field, min, max)
				return
			}
			set(int(n))
		}
		if s.Type == "portal" {
			c.Portal.Enabled = s.Get("enabled", "0") == "1"
			if c.Portal.Enabled {
				number("port", 1, 65535, func(n int) { c.Portal.Port = n })
				number("http_port", 1, 65535, func(n int) { c.Portal.HTTPPort = n })
				number("dns_port", 1, 65535, func(n int) { c.Portal.DNSPort = n })
				c.Portal.Listen = nil
				for _, list := range []string{"listen", "listen_http"} {
					for _, v := range s.Values(list) {
						// the portal refuses to start with these
						a, err := netip.ParseAddrPort(v)
						if err != nil || a.Port() == 0 || a.Addr().Unmap().IsUnspecified() {
							bad("portal."+list, "portal.%s must be an address of the router and a port, such as 192.0.2.1:8443", list)
							continue
						}
						c.Portal.Listen = append(c.Portal.Listen, Listener{"portal." + list, a})
					}
				}
			}
			continue
		}
		if s.Type != "office" {
			continue
		}
		c.Enabled = s.Get("enabled", "0") == "1"
		number("max_engineers", 1, MaxSlots, func(n int) { c.MaxEngineers = n })
		number("vlan_base", 1, 4093, func(n int) { c.VLANBase = n })
		number("port_base", 1024, 65535, func(n int) { c.PortBase = n })
		number("mark_base", 1, 0x7fffffff, func(n int) { c.MarkBase = uint32(n) })
		number("fakeip_prefix", 16, 24, func(n int) { c.FakeIPPrefix = n })
		if v := s.Get("cidr_base", ""); v != "" {
			p, err := netip.ParsePrefix(v)
			switch {
			case err != nil || !p.Addr().Is4() || p != p.Masked():
				bad("cidr_base", "cidr_base must be an IPv4 network such as 10.40.0.0/16")
			case !p.Addr().IsPrivate():
				bad("cidr_base", "cidr_base must be a private network")
			default:
				c.CIDRBase = p
			}
		}
		if pools := s.Values("fakeip_pool"); len(pools) > 0 {
			c.FakeIPPools = nil
			for _, v := range pools {
				p, err := netip.ParsePrefix(v)
				if err != nil || !p.Addr().Is4() || p != p.Masked() {
					bad("fakeip_pool", "fakeip_pool entries must be IPv4 networks such as 198.19.0.0/16")
					continue
				}
				c.FakeIPPools = append(c.FakeIPPools, p)
			}
		}
		switch v := s.Get("wifi_passwords", "manual"); v {
		case "manual", "automatic":
			c.WiFiByHand = v == "manual"
		default:
			bad("wifi_passwords", "wifi_passwords must be manual or automatic")
		}
		if c.WiFiName = s.Get("wifi_name", ""); len(c.WiFiName) > 32 || strings.IndexFunc(c.WiFiName, func(r rune) bool { return !unicode.IsPrint(r) }) >= 0 {
			bad("wifi_name", "wifi_name must be the name of a Wi-Fi network, at most 32 bytes")
			c.WiFiName = ""
		}
		c.Issuer, c.ClientID = s.Get("issuer", ""), s.Get("client_id", "")
		if c.Issuer != "" && !goodIssuer(c.Issuer) {
			bad("issuer", "issuer must be an https address")
			c.Issuer = ""
		}
	}
	return c, append(problems, c.check()...), nil
}

// goodIssuer allows http on the loopback address only, for tests.
func goodIssuer(s string) bool {
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	return u.Scheme == "https" || u.Scheme == "http" && u.Hostname() == "127.0.0.1"
}

// check finds values that do not fit together.
func (c Config) check() []Problem {
	var out []Problem
	bad := func(field, format string, a ...any) {
		out = append(out, Problem{Code: "config", Field: field, Message: fmt.Sprintf(format, a...)})
	}
	if top := c.VLANBase + c.MaxEngineers; top > 4094 {
		bad("vlan_base", "%d engineers from VLAN %d need VLAN %d; the highest is 4094", c.MaxEngineers, c.VLANBase, top)
	}
	if bits := c.CIDRBase.Bits(); bits > 24 || 1<<(24-bits) <= c.MaxEngineers {
		bad("cidr_base", "%s is too small for %d engineers with a /24 each", c.CIDRBase, c.MaxEngineers)
	}
	if top := c.PortBase + 10*(c.MaxEngineers+1); top > 65536 {
		bad("port_base", "%d engineers from port %d do not fit below port 65536", c.MaxEngineers, c.PortBase)
	}
	if top := c.MarkBase + uint32(c.MaxEngineers); (c.MarkBase|top)&(ConnMark|PassedMark) != 0 {
		bad("mark_base", "the marks %#x to %#x must not have the bits %#x and %#x, which the firewall adds to them", c.MarkBase, top, ConnMark, PassedMark)
	}
	if c.Portal.Enabled {
		among := func(field string, port int) {
			if first, last := c.PortBase, c.PortBase+10*(c.MaxEngineers+1)-1; port >= first && port <= last {
				bad(field, "%s %d is among the ports of the instances, %d to %d", field, port, first, last)
			}
		}
		for _, l := range c.Portal.Listen {
			among(l.Field, int(l.Addr.Port()))
		}
		ports := c.Portal.Ports()
		for i, p := range ports {
			among(p.Field, p.Port)
			for _, q := range ports[:i] {
				if p.Port == q.Port {
					bad(p.Field, "%s and %s are both %d", q.Field, p.Field, p.Port)
				}
			}
		}
	}
	for i, p := range c.FakeIPPools {
		if p.Bits() > c.FakeIPPrefix {
			bad("fakeip_pool", "%s is smaller than one /%d pool", p, c.FakeIPPrefix)
		}
		if p.Overlaps(c.CIDRBase) {
			bad("fakeip_pool", "%s overlaps the engineer networks %s", p, c.CIDRBase)
		}
		for _, q := range c.FakeIPPools[:i] {
			if p.Overlaps(q) {
				bad("fakeip_pool", "%s overlaps %s", p, q)
			}
		}
	}
	return out
}
