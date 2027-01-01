package portal

import (
	"log/slog"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/txehq/OpenClash/office/internal/config"
	"github.com/txehq/OpenClash/office/internal/live"
	"github.com/txehq/OpenClash/office/internal/numbering"
	"github.com/txehq/OpenClash/office/internal/rules"
)

func TestCheckRule(t *testing.T) {
	for _, c := range []struct{ kind, typed, value, wrong string }{
		{"domain", "Example.COM.", "example.com", ""},
		{"domain", "", "", "Enter a domain"},
		{"domain", "https://bank.example/login", "", "Enter bank.example."},
		{"domain_suffix", "*.example.com", "", "Enter example.com."},
		{"domain", "example.com:8443", "", "Enter example.com."},
		{"domain", "user@example.com", "", "Enter example.com."},
		{"domain", "localhost", "", "such as example.com"},
		{"domain", "bücher.example", "", "another spelling"},
		{"domain", "203.0.113.7", "", "Choose “IP range”"},
		{"domain", "203.0.113.0/24", "", "Choose “IP range”"},
		{"ip_cidr", "203.0.113.7", "203.0.113.7/32", ""},
		{"ip_cidr", "203.0.113.0/24", "203.0.113.0/24", ""},
		{"ip_cidr", "203.0.113.7/24", "", "Enter 203.0.113.0/24."},
		{"ip_cidr", "198.51.0.0/16", "", "largest range is a /24, such as 198.51.0.0/24"},
		{"ip_cidr", "192.168.1.0/24", "", "private or reserved"},
		{"ip_cidr", "2001:db8::/32", "", "not an IPv4 range"},
		{"ip_cidr", "example.com", "", "not an IPv4 range"},
		{"regex", "x", "", "Choose what to match."},
	} {
		got, wrong := checkRule(rules.Rule{Type: c.kind, Value: c.typed, Target: "proxy"})
		if c.wrong == "" && (wrong != "" || got.Value != c.value) || c.wrong != "" && !strings.Contains(wrong, c.wrong) {
			t.Errorf("%s %q: %q, %q", c.kind, c.typed, got.Value, wrong)
		}
		// what passes here passes the daemon's check as well
		if c.wrong == "" {
			if _, err := rules.Validate([]rules.Rule{got}, 1, 24, rules.Private()); err != nil {
				t.Errorf("%q: %v", c.typed, err)
			}
		}
	}
}

func TestNoEffect(t *testing.T) {
	company := []rules.Rule{{Type: "domain_suffix", Value: "git.example", Target: "proxy"}, {Type: "ip_cidr", Value: "203.0.113.0/24", Target: "direct"}}
	mine := []rules.Rule{{Type: "domain", Value: "ci.git.example", Target: "direct"}, {Type: "domain", Value: "a.example", Target: "direct"},
		{Type: "domain_suffix", Value: "a.example", Target: "proxy"}, {Type: "domain", Value: "b.a.example", Target: "direct"},
		{Type: "ip_cidr", Value: "203.0.113.9/32", Target: "proxy"}, {Type: "domain", Value: "notgit.example", Target: "direct"}}
	for i, want := range []string{"The company rule for git.example comes first.", "", "", "Your rule for a.example comes first.",
		"The company rule for 203.0.113.0/24 comes first.", ""} {
		if got := noEffect(company, mine, i); got != want {
			t.Errorf("%s: %q, want %q", mine[i].Value, got, want)
		}
		// the same answer as the daemon's own matching
		layer, hit := rules.Set{Company: company, Personal: mine}.Match(strings.TrimSuffix(mine[i].Value, "/32"))
		used := layer == "personal" && *hit == mine[i]
		if mine[i].Type == "domain" && used != (want == "") {
			t.Errorf("%s: used is %v", mine[i].Value, used)
		}
	}
}

func TestCertificateIsReloaded(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	c := &certificate{cert: filepath.Join(dir, "cert.pem"), key: filepath.Join(dir, "key.pem"), log: slog.New(slog.DiscardHandler), now: func() time.Time { return now }}
	name := func() string {
		now = now.Add(lookEvery)
		got, err := c.get(nil)
		if err != nil {
			return ""
		}
		return got.Leaf.DNSNames[0]
	}
	if name() != "" {
		t.Error("a certificate out of nothing")
	}
	writeCert(t, dir, "one.example.com")
	if got := name(); got != "one.example.com" {
		t.Error(got)
	}
	good, _ := os.ReadFile(c.key)
	writeCert(t, dir, "two.example.com")
	fresh, _ := os.ReadFile(c.key)
	_ = os.WriteFile(c.key, good, 0o600) // halfway: the new certificate with the old key
	if got := name(); got != "one.example.com" {
		t.Errorf("halfway: %q", got)
	}
	_ = os.WriteFile(c.key+".new", fresh, 0o600)
	_ = os.Rename(c.key+".new", c.key)
	if got := name(); got != "two.example.com" {
		t.Errorf("after the change: %q", got)
	}
	// another pair with the same size and time
	old, _ := os.Stat(c.cert)
	for {
		writeCert(t, dir, "six.example.com")
		if fi, _ := os.Stat(c.cert); fi.Size() == old.Size() {
			break
		}
	}
	for _, f := range []string{c.cert, c.key} {
		_ = os.Chtimes(f, old.ModTime(), old.ModTime())
	}
	if got := name(); got != "six.example.com" {
		t.Errorf("same size and time: %q", got)
	}
	os.Remove(c.cert)
	if got := name(); got != "six.example.com" {
		t.Errorf("without the file: %q", got)
	}
}

func TestLoad(t *testing.T) {
	dir := t.TempDir()
	certs := filepath.Join(dir, "certs", "office")
	if err := os.MkdirAll(certs, 0o755); err != nil {
		t.Fatal(err)
	}
	load := func(office, portal string) (Settings, bool, error) {
		f := filepath.Join(dir, "oc-office")
		_ = os.WriteFile(f, []byte("config office 'office'\n"+office+"config portal 'portal'\n"+portal), 0o600)
		return Load(f)
	}
	on := " option enabled '1'\n"
	office := on + " option portal_host 'Network.example.com'\n option issuer 'https://id.example.com/realms/x'\n option client_id 'office'\n"
	good := on + " list listen '192.0.2.1:443'\n option http_port '8080'\n option certificate '" + certs + "/c.pem'\n option key '" + certs + "/k.pem'\n"

	s, ok, err := load(office, good)
	if err != nil || !ok || s.Origin != "https://network.example.com" || s.ClientID != "office" || len(s.Listen) != 32 || len(s.ListenHTTP) != 31 ||
		s.Listen[0] != "192.0.2.1:443" || s.Listen[1] != "10.40.1.1:19443" || s.Listen[31] != "10.40.31.1:19443" || s.ListenHTTP[0] != "10.40.1.1:8080" {
		t.Errorf("%+v %v %v", s, ok, err)
	}
	// they are the addresses that the numbering gives out
	a, problems := numbering.Next(config.Default(), live.Snapshot{}, nil, false)
	if len(problems) > 0 || s.Listen[1] != a.Gateway.String()+":19443" {
		t.Errorf("slot 1 is at %s: %v", a.Gateway, problems)
	}
	// the shipped file, and either switch alone, serve nothing
	if _, ok, err := Load("../../files/oc-office.config"); ok || err != nil {
		t.Errorf("shipped: %v %v", ok, err)
	}
	for _, c := range [][2]string{{strings.TrimPrefix(office, on), good}, {office, strings.TrimPrefix(good, on)}, {office, ""}} {
		if _, ok, err := load(c[0], c[1]); ok || err != nil {
			t.Errorf("%q: %v %v", c, ok, err)
		}
	}
	for what, c := range map[string][2]string{
		"portal_host must":  {"Network.example.com", "https://network.example.com"},
		"portal_host":       {"Network.example.com", ""},
		"every address":     {"192.0.2.1:443", "0.0.0.0:443"},
		"internet side":     {"192.0.2.1:443", "[::]:443"},
		"not an address":    {"192.0.2.1:443", "lan:443"},
		"http_port must":    {"8080", "http"},
		"full path":         {certs + "/k.pem", "k.pem"},
		"own, not in /etc:": {certs + "/c.pem", "/etc/c.pem"},
		"cannot be read":    {certs + "/c.pem", dir + "/none/c.pem"},
	} {
		if _, _, err := load(strings.Replace(office, c[0], c[1], 1), strings.Replace(good, c[0], c[1], 1)); err == nil || !strings.Contains(err.Error(), what) {
			t.Errorf("%s: %v", what, err)
		}
	}
}

func TestNetwork(t *testing.T) {
	for in, want := range map[string]string{"10.40.3.7:5000": "10.40.3.0/24", "[::ffff:10.40.3.7]:1": "10.40.3.0/24", "[2001:db8::1]:1": "2001:db8::/64"} {
		if got := network(in); got != netip.MustParsePrefix(want) {
			t.Errorf("%s: %s", in, got)
		}
	}
}
