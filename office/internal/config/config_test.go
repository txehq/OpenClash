package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func load(t *testing.T, options string) (Config, []Problem) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "oc-office")
	if err := os.WriteFile(p, []byte("config office 'office'\n"+options), 0o600); err != nil {
		t.Fatal(err)
	}
	c, problems, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	return c, problems
}

func TestPortalHost(t *testing.T) {
	for v, want := range map[string]string{
		"":                                       "",
		"office.example.com":                     "office.example.com",
		"Office.Example.COM":                     "office.example.com",
		"office":                                 "!",
		"192.0.2.1":                              "!",
		"office.example.com.":                    "!",
		"*.example.com":                          "!",
		"-a.example.com":                         "!",
		"a b.example.com":                        "!",
		"office.example.com:443":                 "!",
		"https://office.example.com":             "!",
		strings.Repeat("a", 64) + ".example.com": "!",
	} {
		c, problems := load(t, "\toption portal_host '"+v+"'\n")
		if refused := len(problems) == 1 && problems[0].Field == "portal_host"; refused != (want == "!") {
			t.Errorf("%q: problems %v", v, problems)
		} else if !refused && c.PortalHost != want || refused && c.PortalHost != "" {
			t.Errorf("%q: got %q", v, c.PortalHost)
		}
	}
}

func TestDNS(t *testing.T) {
	good := []string{"192.0.2.53", "192.0.2.53:5353", "tls://192.0.2.53", "https://192.0.2.53/dns-query", "192.168.50.1"}
	c, problems := load(t, "\tlist dns '"+strings.Join(good, "'\n\tlist dns '")+"'\n")
	if len(problems) > 0 || !slices.Equal(c.DNS, good) {
		t.Errorf("good servers: %v, problems %v", c.DNS, problems)
	}
	for _, v := range []string{"dns.example.com", "https://dns.example.com/dns-query", "127.0.0.1", "127.0.0.1:53", "0.0.0.0",
		"224.0.0.1", "255.255.255.255", "2001:db8::1", "192.0.2.53:0", "192.0.2.53:99999", "udp://192.0.2.53", "system", "dhcp://eth0",
		"https://192.0.2.53/dns-query#proxy", "https://user@192.0.2.53/", "10.40.3.1", "198.19.0.1", "https://198.19.4.4/dns-query"} {
		c, problems := load(t, "\tlist dns '"+v+"'\n")
		if len(problems) != 1 || problems[0].Field != "dns" {
			t.Errorf("%q: problems %v, servers %v", v, problems, c.DNS)
		}
	}
}
