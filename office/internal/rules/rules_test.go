package rules

import "testing"

func TestValidate(t *testing.T) {
	ok := func(typ, v, want string) {
		t.Helper()
		out, err := Validate([]Rule{{typ, v, Proxy}}, 5, 24, Private())
		if err != nil || out[0].Value != want {
			t.Errorf("%s %q: %v %v", typ, v, out, err)
		}
	}
	bad := func(typ, v, target, code string) {
		t.Helper()
		_, err := Validate([]Rule{{typ, v, target}}, 5, 24, Private())
		if e, is := err.(*Error); !is || e.Code != code {
			t.Errorf("%s %q %s: %v, want %s", typ, v, target, err, code)
		}
	}
	ok(Domain, " WWW.Example.com. ", "www.example.com")
	ok(DomainSuffix, "xn--bcher-kva.example", "xn--bcher-kva.example")
	ok(IPCIDR, "203.0.113.9", "203.0.113.9/32")
	// text that would change the meaning of a rule file
	for _, v := range []string{"", "com", "a..b", "-a.com", "a b.com", "a.com,DIRECT", "a.com\n- MATCH,DIRECT", "*.a.com", "a.com#", "1.2.3.4", "bücher.example"} {
		bad(Domain, v, Proxy, "invalid_rule")
	}
	for _, v := range []string{"203.0.113.0/23", "203.0.113.1/24", "10.0.0.0/24", "2001:db8::/64", "x", "0.0.0.0/0"} {
		bad(IPCIDR, v, Proxy, "invalid_rule")
	}
	bad("geoip", "CN", Proxy, "invalid_rule")
	for _, target := range []string{"", "PROXY", "REJECT", "My group"} {
		bad(Domain, "a.com", target, "target_not_allowed")
	}
	if _, err := Validate([]Rule{{Domain, "a.com", Proxy}, {Domain, "A.com", Direct}}, 5, 24, nil); err == nil {
		t.Error("the same rule twice")
	}
	if _, err := Validate(make([]Rule, 6), 5, 24, nil); err == nil {
		t.Error("too many rules")
	}
}

func TestMatchOrder(t *testing.T) {
	s := Set{Company: []Rule{{Domain, "a.example.com", Direct}, {IPCIDR, "203.0.113.0/24", Direct}},
		Personal: []Rule{{DomainSuffix, "example.com", Proxy}, {Domain, "b.example.com", Direct}}}
	for host, want := range map[string]string{"A.example.com.": "company direct", "b.example.com": "personal proxy",
		"example.com": "personal proxy", "badexample.com": "", "203.0.113.5": "company direct", "203.0.114.5": ""} {
		layer, r := s.Match(host)
		got := ""
		if r != nil {
			got = layer + " " + r.Target
		}
		if got != want {
			t.Errorf("%s: %q, want %q", host, got, want)
		}
	}
}
