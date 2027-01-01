package portal

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/txehq/OpenClash/office/internal/rules"
)

// draft is what the person has on their page: the rules they are working on, the version these
// started from, and a rule that is open for editing with whatever was typed. It travels in the
// form, so nothing of it is kept here and it survives every answer.
type draft struct {
	Who   string // the sign-in this page was made for, see whose
	Rev   int
	Rules []rules.Rule
	Edit  int // the open rule; len(Rules) is a new one; -1 is none
	Typed rules.Rule
	Other bool   // the rules were changed elsewhere, and both versions are shown
	Host  string // "check a site"
}

// whose marks a page with its sign-in, without telling the session. The same browser can sign in
// as someone else while an old page is still open.
func whose(session string) string {
	h := sha256.Sum256([]byte("page\x00" + session))
	return hex.EncodeToString(h[:8])
}

func read(f url.Values) (d draft, err error) {
	if d.Rev, err = strconv.Atoi(f.Get("rev")); err != nil {
		return d, err
	}
	if len(f["rule"]) > rules.MaxPersonal {
		return d, fmt.Errorf("%d rules", len(f["rule"]))
	}
	for _, s := range f["rule"] {
		w := strings.Split(s, " ")
		if len(w) != 3 {
			return d, fmt.Errorf("a rule of %d words", len(w))
		}
		d.Rules = append(d.Rules, rules.Rule{Type: w[0], Value: w[1], Target: w[2]})
	}
	d.Edit = -1
	if s := f.Get("edit"); s != "" {
		if d.Edit, err = strconv.Atoi(s); err != nil || d.Edit < 0 || d.Edit > len(d.Rules) {
			return d, fmt.Errorf("no such rule to edit")
		}
		d.Typed = rules.Rule{Type: f.Get("type"), Value: f.Get("value"), Target: f.Get("target")}
	}
	d.Who = f.Get("who")
	d.Other, d.Host = f.Get("other") != "", f.Get("host")
	return d, nil
}

// Packed is one rule as it travels in the form. A stored rule holds no spaces.
func packed(r rules.Rule) string { return r.Type + " " + r.Value + " " + r.Target }

func (d *draft) open(i int) { d.Edit, d.Typed = i, d.Rules[i] }

// fold puts the open rule into the list, or says what is wrong with it and leaves it open.
func (d *draft) fold(blankIsFine bool) (wrong string) {
	if d.Edit < 0 {
		return ""
	}
	if blankIsFine && d.Edit == len(d.Rules) && strings.TrimSpace(d.Typed.Value) == "" {
		d.Edit = -1
		return ""
	}
	r, wrong := checkRule(d.Typed)
	if wrong != "" {
		return wrong
	}
	for i, o := range d.Rules {
		if i != d.Edit && o.Type == r.Type && o.Value == r.Value {
			return "You already have a rule for " + r.Value + "."
		}
	}
	if d.Edit < len(d.Rules) {
		d.Rules[d.Edit] = r
	} else if len(d.Rules) == rules.MaxPersonal {
		return fmt.Sprintf("You can have up to %d rules. Remove one first.", rules.MaxPersonal)
	} else {
		d.Rules = append(d.Rules, r)
	}
	d.Edit = -1
	return ""
}

// checkRule is for a quick answer in plain words. The daemon checks again and decides.
func checkRule(r rules.Rule) (out rules.Rule, wrong string) {
	typed := strings.TrimSpace(r.Value)
	r.Value = typed
	if r.Target != rules.Proxy && r.Target != rules.Direct {
		return r, "Choose Proxy or Direct."
	}
	switch r.Type {
	case rules.Domain, rules.DomainSuffix:
		if typed == "" {
			return r, "Enter a domain, such as example.com."
		}
		_, notAddr := netip.ParseAddr(typed)
		_, notRange := netip.ParsePrefix(typed)
		if notAddr == nil || notRange == nil {
			return r, fmt.Sprintf("“%s” is an IP address. Choose “IP range” under Match.", short(typed))
		}
		r.Value = strings.TrimSuffix(strings.ToLower(typed), ".")
		if rules.ValidDomain(r.Value) {
			return r, ""
		}
		r.Value = typed
		if h := siteOf(typed); rules.ValidDomain(h) {
			return r, fmt.Sprintf("“%s” is not a domain. Enter %s.", short(typed), h)
		}
		if strings.IndexFunc(typed, func(c rune) bool { return c > 127 }) >= 0 {
			return r, fmt.Sprintf("“%s” has letters that need another spelling here. Open the site and copy its address from the browser.", short(typed))
		}
		return r, fmt.Sprintf("“%s” is not a domain. Enter one such as example.com.", short(typed))
	case rules.IPCIDR:
		if typed == "" {
			return r, "Enter an IP range, such as 203.0.113.0/24."
		}
		if a, err := netip.ParseAddr(typed); err == nil && a.Is4() {
			r.Value = a.String() + "/32"
		}
		p, err := netip.ParsePrefix(r.Value)
		r.Value = typed
		switch {
		case err != nil || !p.Addr().Is4():
			return r, fmt.Sprintf("“%s” is not an IPv4 range. Enter one such as 203.0.113.0/24.", short(typed))
		case p.Bits() < 24:
			return r, fmt.Sprintf("%s is too large. The largest range is a /24, such as %s/24.", p, p.Masked().Addr())
		case p != p.Masked():
			return r, fmt.Sprintf("“%s” is not a range. Enter %s.", short(typed), p.Masked())
		}
		for _, n := range rules.Private() {
			if n.Prefix.Overlaps(p) {
				return r, fmt.Sprintf("%s is a private or reserved network. Rules work only for the internet.", p)
			}
		}
		r.Value = p.String()
		return r, ""
	}
	return r, "Choose what to match."
}

func short(s string) string {
	if r := []rune(s); len(r) > 80 {
		return string(r[:80]) + "…"
	}
	return s
}

// siteOf finds the name or address in what people paste: a link, host:port, *.example.com.
func siteOf(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if _, rest, ok := strings.Cut(s, "://"); ok {
		s = rest
	}
	if i := strings.IndexAny(s, "/?#"); i >= 0 {
		s = s[:i]
	}
	s = s[strings.LastIndex(s, "@")+1:]
	s, _, _ = strings.Cut(s, ":")
	return strings.TrimSuffix(strings.TrimPrefix(s, "*."), ".")
}

func same(a, b []rules.Rule) bool { return slices.Equal(a, b) }

// covers says that b never gets a turn when a comes before it.
func covers(a, b rules.Rule) bool {
	switch a.Type {
	case rules.Domain:
		return b.Type == rules.Domain && a.Value == b.Value
	case rules.DomainSuffix:
		return b.Type != rules.IPCIDR && (a.Value == b.Value || strings.HasSuffix(b.Value, "."+a.Value))
	case rules.IPCIDR:
		p, err1 := netip.ParsePrefix(a.Value)
		q, err2 := netip.ParsePrefix(b.Value)
		return b.Type == rules.IPCIDR && err1 == nil && err2 == nil && p.Bits() <= q.Bits() && p.Contains(q.Addr())
	}
	return false
}

// noEffect says why rule i is never used, or "".
func noEffect(company, mine []rules.Rule, i int) string {
	for _, c := range company {
		if covers(c, mine[i]) {
			return "The company rule for " + c.Value + " comes first."
		}
	}
	for _, m := range mine[:i] {
		if covers(m, mine[i]) {
			return "Your rule for " + m.Value + " comes first."
		}
	}
	return ""
}
