// Package config reads /etc/config/oc-office.
package config

import (
	"fmt"
	"net/netip"
	"net/url"
	"strconv"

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
}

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
		if s.Type != "office" {
			continue
		}
		c.Enabled = s.Get("enabled", "0") == "1"
		number := func(field string, min, max int, set func(int)) {
			v := s.Get(field, "")
			if v == "" {
				return
			}
			n, err := strconv.ParseInt(v, 0, 64)
			if err != nil || n < int64(min) || n > int64(max) {
				bad(field, "%s must be a number from %d to %d", field, min, max)
				return
			}
			set(int(n))
		}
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
	// bits 16 and 17 tell the marks of the cores and of passed packets from these (numbering)
	if (c.MarkBase|(c.MarkBase+MaxSlots))&0x30000 != 0 {
		bad("mark_base", "mark_base must leave bits 16 and 17 of a mark free, such as 0x4000")
	}
	if bits := c.CIDRBase.Bits(); bits > 24 || 1<<(24-bits) <= c.MaxEngineers {
		bad("cidr_base", "%s is too small for %d engineers with a /24 each", c.CIDRBase, c.MaxEngineers)
	}
	if top := c.PortBase + 10*(c.MaxEngineers+1); top > 65536 {
		bad("port_base", "%d engineers from port %d do not fit below port 65536", c.MaxEngineers, c.PortBase)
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
