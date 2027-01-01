// Package luci holds the administrator's LuCI pages. These tests keep their parts and the daemon's
// routes together; tests/vm/luci.sh uses them over HTTP.
package luci

import (
	"encoding/json"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
)

var views = []string{"engineers", "control", "company-rules", "reload"}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// calls are the names of api.lua with their routes.
func calls(t *testing.T) map[string]string {
	out := map[string]string{}
	for _, m := range regexp.MustCompile(`(?m)^\t(\w+)\s*= \{ "(\w+)", "(/v1/[^"]+)" \},$`).FindAllStringSubmatch(read(t, "api.lua"), -1) {
		out[m[1]] = m[2] + " " + m[3]
	}
	if len(out) < 20 {
		t.Fatalf("only %d calls found", len(out))
	}
	return out
}

func TestEveryCallIsARouteOfTheDaemon(t *testing.T) {
	admin := read(t, "../internal/api/admin.go")
	if !strings.Contains(admin, `[]string{"stop", "start", "suspend", "resume", "reload"}`) {
		t.Fatal("the routes that are made in a loop have changed")
	}
	for name, route := range calls(t) {
		switch name {
		case "stop", "start", "suspend", "resume", "reload":
			if route != "POST /v1/engineers/{id}/"+name {
				t.Errorf("%s: %s", name, route)
			}
		default:
			if !strings.Contains(admin, `"`+route+`": func`) {
				t.Errorf("%s: the daemon has no %s", name, route)
			}
		}
	}
}

func TestThePagesUseKnownCallsOnly(t *testing.T) {
	known := calls(t)
	used := map[string]bool{"turn_on": true}
	for _, f := range append([]string{"common"}, views...) {
		for _, m := range regexp.MustCompile(`\b(?:call|begin)\('(\w+)'`).FindAllStringSubmatch(read(t, f+".js"), -1) {
			if used[m[1]] = true; known[m[1]] == "" && m[1] != "turn_on" {
				t.Errorf("%s.js uses %s, which api.lua does not have", f, m[1])
			}
		}
	}
	if len(used) < 15 {
		t.Errorf("only %d calls found in the pages", len(used))
	}
}

// The pages tell this one problem, which stops nobody from being added, from the others.
func TestTheMissingSignInIsKnownByItsText(t *testing.T) {
	const text = "issuer and client_id are not set"
	if !strings.Contains(read(t, "common.js"), "'"+text+"'") || !strings.Contains(read(t, "../internal/engine/engine.go"), `Field: "issuer", Message: "`+text) {
		t.Errorf("common.js and the daemon do not agree on %q", text)
	}
}

// LuCI's own helpers and innerHTML take text from people and profiles as HTML. The pages have h().
func TestNoTextBecomesHTML(t *testing.T) {
	bad := regexp.MustCompile(`innerHTML|outerHTML|insertAdjacentHTML|document\.write|\bE\(|dom\.(content|append|create|parse)|showModal|addNotification|localStorage|sessionStorage|\beval\(`)
	for _, f := range append([]string{"common"}, views...) {
		code := regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(read(t, f+".js"), "")
		if m := bad.FindString(code); m != "" {
			t.Errorf("%s.js uses %s", f, m)
		}
	}
}

func TestMenuAndRights(t *testing.T) {
	var menu map[string]struct {
		Action  struct{ Type, Path, Module string }
		Depends struct{ ACL []string }
	}
	if err := json.Unmarshal([]byte(read(t, "menu.json")), &menu); err != nil {
		t.Fatal(err)
	}
	const root = "admin/services/openclash-office"
	for path := range menu {
		if path != root && !strings.HasPrefix(path, root+"/") {
			t.Errorf("%s is not ours", path)
		}
	}
	if acl := menu[root].Depends.ACL; len(acl) != 1 || acl[0] != "openclash-office" {
		t.Errorf("the pages need the right %v", acl)
	}
	for _, v := range views {
		if menu[root+"/"+v].Action.Path != "openclash-office/"+v {
			t.Errorf("no entry for %s", v)
		}
	}
	var raw map[string]struct{ Action struct{ Post bool } }
	if err := json.Unmarshal([]byte(read(t, "menu.json")), &raw); err != nil || !raw[root+"/api"].Action.Post {
		t.Errorf("LuCI would not check the token: %v", err)
	}
	var acl map[string]struct{ Read, Write map[string]any }
	if err := json.Unmarshal([]byte(read(t, "acl.json")), &acl); err != nil {
		t.Fatal(err)
	}
	// rpcd grants a right only when it holds something
	if g := acl["openclash-office"]; len(acl) != 1 || len(g.Read) == 0 || len(g.Write) == 0 {
		t.Errorf("rights: %v", acl)
	}
}

// The pages run in Node against a daemon in memory: testdata/pages.test.mjs.
func TestPages(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal("the pages are not tested: ", err)
		}
		t.Skip("the pages are not tested: ", err)
	}
	out, err := exec.Command(node, "testdata/pages.test.mjs").CombinedOutput()
	if err != nil || !strings.Contains(string(out), "pass ") {
		t.Fatalf("%v\n%s", err, out)
	}
	t.Logf("%s", out)
}
