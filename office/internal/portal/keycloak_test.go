package portal

import (
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
)

// TestKeycloak signs in through a real Keycloak (tests/portal/keycloak.sh starts one) and a
// portal that runs already:
//
//	OC_PORTAL=https://portal.localhost:19443 go test -run TestKeycloak ./internal/portal
//
// It needs the engineers that tests/portal/run.sh adds.
func TestKeycloak(t *testing.T) {
	at := os.Getenv("OC_PORTAL")
	if at == "" {
		t.Skip("OC_PORTAL is not set")
	}
	u, err := url.Parse(at)
	if err != nil {
		t.Fatal(err)
	}
	r := &rig{t: t, addr: "127.0.0.1:" + u.Port()}
	enter := func(b *browser, from, user string) *page {
		t.Helper()
		req, _ := http.NewRequest("GET", at+from, nil)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		p := b.send(req)
		m := regexp.MustCompile(`<form id="kc-form-login"[^>]* action="([^"]*)"`).FindStringSubmatch(p.body)
		if m == nil {
			t.Fatalf("no sign-in form at %s: %s", p.url, p.text())
		}
		form := url.Values{"username": {user}, "password": {"test-only"}}
		req, _ = http.NewRequest("POST", strings.ReplaceAll(m[1], "&amp;", "&"), strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		return b.send(req)
	}
	b := r.browserAt(u.Host)
	enter(b, "/signin", "alex").want(t, 200, "Alex Example", "My rules")
	req, _ := http.NewRequest("POST", at+"/signout", nil)
	req.Header.Set("Origin", at)
	b.send(req).want(t, 200, "You are signed out here")
	// Keycloak still knows the browser: no password this time
	req, _ = http.NewRequest("GET", at+"/signin", nil)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	b.send(req).want(t, 200, "Alex Example")

	enter(r.browserAt(u.Host), "/signin", "stranger").want(t, 403, "You don’t have an office network profile")
	// an address that Keycloak has not verified binds nobody
	enter(r.browserAt(u.Host), "/signin", "unverified").want(t, 403, "You don’t have an office network profile")
}
