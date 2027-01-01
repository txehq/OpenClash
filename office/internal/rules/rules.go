// Package rules validates the company and personal rules and finds the one that matches.
package rules

import (
	"fmt"
	"net/netip"
	"strings"
)

// Types and targets a rule can have.
const (
	Domain       = "domain"        // exactly this name
	DomainSuffix = "domain_suffix" // this name and every name below it
	IPCIDR       = "ip_cidr"       // an IPv4 range

	Proxy  = "proxy" // the profile's main group
	Direct = "direct"
)

const (
	MaxPersonal = 200
	MaxCompany  = 500
)

type Rule struct {
	Type   string `json:"type"`
	Value  string `json:"value"`
	Target string `json:"target"`
}

// Set is what one instance applies before its profile's own rules: company rules, then
// personal rules, each in the order shown.
type Set struct {
	Company  []Rule `json:"company"`
	Personal []Rule `json:"personal"`
}

// Network is a range no rule may cover, with the reason.
type Network struct {
	Prefix netip.Prefix
	What   string
}

// Private is every range that is not public internet.
func Private() []Network {
	var out []Network
	for _, p := range []string{"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16",
		"172.16.0.0/12", "192.168.0.0/16", "198.18.0.0/15", "224.0.0.0/4", "240.0.0.0/4"} {
		out = append(out, Network{netip.MustParsePrefix(p), "a private or reserved network"})
	}
	return out
}

// Error names the rule and the field that is wrong. Code is an API error code.
type Error struct {
	Code, Field, Message string
}

func (e *Error) Error() string { return e.Message }

// Validate checks a list and returns it in its stored form (lower case, no final dot).
// smallest is the shortest prefix length allowed: 24 for personal rules.
func Validate(in []Rule, max, smallest int, forbidden []Network) ([]Rule, error) {
	if len(in) > max {
		return nil, &Error{"invalid_rule", "rules", fmt.Sprintf("there can be at most %d rules", max)}
	}
	out := make([]Rule, 0, len(in))
	seen := map[string]int{}
	for i, r := range in {
		fail := func(code, field, format string, a ...any) error {
			return &Error{code, fmt.Sprintf("rules[%d].%s", i, field), fmt.Sprintf(format, a...)}
		}
		if r.Target != Proxy && r.Target != Direct {
			return nil, fail("target_not_allowed", "target", "the target must be proxy or direct")
		}
		switch r.Type {
		case Domain, DomainSuffix:
			r.Value = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(r.Value)), ".")
			if !ValidDomain(r.Value) {
				return nil, fail("invalid_rule", "value", "this is not a domain name such as example.com")
			}
		case IPCIDR:
			r.Value = strings.TrimSpace(r.Value)
			if a, err := netip.ParseAddr(r.Value); err == nil {
				r.Value = a.String() + "/32"
			}
			p, err := netip.ParsePrefix(r.Value)
			if err != nil || !p.Addr().Is4() || p != p.Masked() {
				return nil, fail("invalid_rule", "value", "this is not an IPv4 range such as 203.0.113.0/24")
			}
			if p.Bits() < smallest {
				return nil, fail("invalid_rule", "value", "the range must be /%d or smaller", smallest)
			}
			for _, n := range forbidden {
				if n.Prefix.Overlaps(p) {
					return nil, fail("invalid_rule", "value", "%s covers %s", p, n.What)
				}
			}
			r.Value = p.String()
		default:
			return nil, fail("invalid_rule", "type", "the type must be domain, domain_suffix or ip_cidr")
		}
		key := r.Type + " " + r.Value
		if j, ok := seen[key]; ok {
			return nil, fail("invalid_rule", "value", "this is the same as rule %d", j+1)
		}
		seen[key] = i
		out = append(out, r)
	}
	return out, nil
}

// ValidDomain accepts a name of two or more labels of letters, digits and hyphens. An
// internationalized name must be given in its xn-- form.
func ValidDomain(s string) bool {
	if len(s) > 253 {
		return false
	}
	labels := strings.Split(s, ".")
	if len(labels) < 2 {
		return false
	}
	for _, l := range labels {
		if l == "" || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' {
			return false
		}
		for _, c := range l {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	// an all-digit last label is an address, not a name
	return strings.Trim(labels[len(labels)-1], "0123456789") != ""
}

// Match returns the first rule for host and its layer, "company" or "personal". A range
// matches an address only: a name is not resolved.
func (s Set) Match(host string) (layer string, rule *Rule) {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	addr, addrErr := netip.ParseAddr(host)
	for _, l := range []struct {
		name string
		list []Rule
	}{{"company", s.Company}, {"personal", s.Personal}} {
		for _, r := range l.list {
			hit := false
			switch r.Type {
			case Domain:
				hit = host == r.Value
			case DomainSuffix:
				hit = host == r.Value || strings.HasSuffix(host, "."+r.Value)
			case IPCIDR:
				p, err := netip.ParsePrefix(r.Value)
				hit = err == nil && addrErr == nil && p.Contains(addr)
			}
			if hit {
				return l.name, &r
			}
		}
	}
	return "", nil
}
