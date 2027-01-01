package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/txehq/OpenClash/office/internal/api"
	"github.com/txehq/OpenClash/office/internal/backend/fake"
	"github.com/txehq/OpenClash/office/internal/config"
	"github.com/txehq/OpenClash/office/internal/engine"
	"github.com/txehq/OpenClash/office/internal/idtoken"
	"github.com/txehq/OpenClash/office/internal/live"
	"github.com/txehq/OpenClash/office/internal/officelog"
	"github.com/txehq/OpenClash/office/internal/store"
)

const link = "https://sub.example.net/feed/tok3n-Alpha-9f8e7d?key=s3cretQuery"

// tokens stands in for the verifier: the token "<name>" belongs to <name>@example.com.
type tokens struct{}

func (tokens) Verify(_ context.Context, token, nonce string) (idtoken.Claims, error) {
	switch {
	case token == "down":
		return idtoken.Claims{}, idtoken.ErrUnavailable
	case token == "often":
		return idtoken.Claims{}, idtoken.ErrTooMany
	case nonce != "n" || token == "" || token == "forged":
		return idtoken.Claims{}, fmt.Errorf("%w: %s", idtoken.ErrInvalid, token)
	}
	return idtoken.Claims{Issuer: "https://id.example.com", Subject: token, Email: token + "@example.com", EmailVerified: true}, nil
}

type rig struct {
	t             *testing.T
	admin, portal http.Handler
	router        *fake.Router
	st            *store.Store
	everything    bytes.Buffer // every answer, for the secrets check
}

func newRig(t *testing.T) *rig { return newRigWith(t, false) }

func newRigWith(t *testing.T, byHand bool) *rig {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Issuer, cfg.ClientID = "https://id.example.com", "office"
	cfg.WiFiByHand, cfg.WiFiName = byHand, "Office-Eng"
	router := fake.New("")
	router.AddControl()
	e := engine.New(engine.Options{Store: st, Log: officelog.Open(filepath.Join(st.Dir(), "log.jsonl"), time.Now), Config: cfg,
		Backends: router.Backends(), Live: &live.Static{}, Now: time.Now, Logger: slog.New(slog.DiscardHandler)})
	if err := e.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.Close(); st.Close() })
	return &rig{t: t, admin: api.Admin(e), portal: api.Portal(e, tokens{}), router: router, st: st}
}

type reply struct {
	status int
	body   map[string]any
	raw    string
}

func (r reply) code() string {
	e, _ := r.body["error"].(map[string]any)
	c, _ := e["code"].(string)
	return c
}

// Before the sign-in nobody is known: what a stranger sends must stay small in the log.
func TestStrangerCannotFillTheLog(t *testing.T) {
	r := newRig(t)
	long := strings.Repeat("e", 300)
	r.want(r.send(r.portal, "POST", "/v1/session", `{"id_token":"x","nonce":"`+long+`"}`), 400, "bad_request")
	r.want(r.send(r.portal, "POST", "/v1/session", `{"id_token":"`+strings.Repeat("e", 17<<10)+`","nonce":"n"}`), 400, "bad_request")
}

func (r *rig) send(h http.Handler, method, target, body string, header ...string) reply {
	r.t.Helper()
	var in io.Reader
	if body != "" {
		in = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, "http://x/", in)
	path, query, _ := strings.Cut(target, "?")
	req.URL.Path, req.URL.RawQuery = path, query
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Add(header[i], header[i+1])
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	out := reply{status: w.Code, raw: w.Body.String()}
	r.everything.WriteString(out.raw)
	if out.raw != "" {
		if err := json.Unmarshal([]byte(out.raw), &out.body); err != nil {
			r.t.Fatalf("%s %s: not JSON: %s", method, target, out.raw)
		}
	}
	return out
}

func (r *rig) want(got reply, status int, code string) reply {
	r.t.Helper()
	if got.status != status || got.code() != code {
		r.t.Errorf("got %d %q, want %d %q: %s", got.status, got.code(), status, code, got.raw)
	}
	if code != "" {
		e := got.body["error"].(map[string]any)
		if m, _ := e["message"].(string); m == "" || len(got.body) != 1 {
			r.t.Errorf("not the error format: %s", got.raw)
		}
	}
	return got
}

// op waits for a long operation.
func (r *rig) op(got reply) reply {
	r.t.Helper()
	r.want(got, 202, "")
	id, _ := got.body["op"].(string)
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(2 * time.Millisecond) {
		if o := r.send(r.admin, "GET", "/v1/ops/"+id, ""); o.body["state"] != "running" {
			return o
		}
	}
	r.t.Fatal("the operation does not end")
	return reply{}
}

func (r *rig) done(got reply) {
	r.t.Helper()
	if o := r.op(got); o.body["state"] != "done" {
		r.t.Fatalf("operation: %s", o.raw)
	}
}

func (r *rig) add(name string) string {
	r.t.Helper()
	got := r.send(r.admin, "POST", "/v1/engineers", fmt.Sprintf(`{"name":%q,"email":"%s@example.com","subscription":%q,"follow":true}`, name, name, link))
	r.done(got)
	return got.body["id"].(string)
}

func (r *rig) session(name string) []string {
	r.t.Helper()
	got := r.want(r.send(r.portal, "POST", "/v1/session", fmt.Sprintf(`{"id_token":%q,"nonce":"n"}`, name)), 200, "")
	exp, err := time.Parse(time.RFC3339, got.body["expires"].(string))
	if err != nil || time.Until(exp) > 8*time.Hour {
		r.t.Errorf("expires %v %v", exp, err)
	}
	return []string{"Authorization", "Bearer " + got.body["session"].(string)}
}

// TestAdminRoutes goes through every admin route of docs/office-network.md.
func TestAdminRoutes(t *testing.T) {
	r := newRig(t)
	a := func(method, target, body string) reply { t.Helper(); return r.send(r.admin, method, target, body) }
	if got := r.want(a("GET", "/v1/engineers", ""), 200, ""); fmt.Sprint(got.body["engineers"]) != "[]" {
		t.Error(got.raw)
	}
	r.want(a("POST", "/v1/engineers", `{"name":"alex","email":"x","subscription":"`+link+`"}`), 400, "bad_request")
	r.want(a("POST", "/v1/engineers", `{"name":"alex","slot":3}`), 400, "bad_request")
	r.want(a("POST", "/v1/engineers", `{}{}`), 400, "bad_request")
	r.want(a("GET", "/v1/control/selections", ""), 409, "instance_down")
	id := r.add("alex")
	p := "/v1/engineers/" + id
	r.want(a("POST", "/v1/engineers", `{"name":"alex","email":"alex@example.com","subscription":"`+link+`","follow":false}`), 409, "email_in_use")
	got := r.want(a("GET", p, ""), 200, "")
	if got.body["state"] != "online" || got.body["slot"] != 1.0 || got.body["vlan"] != 401.0 || got.body["exit_ip"] != "203.0.113.1" || got.body["cidr"] != "10.40.1.0/24" {
		t.Error(got.raw)
	}
	r.want(a("GET", "/v1/engineers/eng_nobody", ""), 404, "not_found")

	r.want(a("POST", p+"/start", ""), 409, "wrong_state")
	r.done(a("POST", p+"/stop", ""))
	r.done(a("POST", p+"/start", ""))
	r.done(a("POST", p+"/suspend", ""))
	r.done(a("POST", p+"/resume", ""))
	r.done(a("POST", p+"/reload", ""))
	r.want(a("POST", p+"/retry", ""), 409, "nothing_to_retry")
	r.done(a("PUT", p+"/follow", `{"follow":false}`))
	r.want(a("PUT", p+"/follow", `{}`), 400, "bad_request")
	r.want(a("POST", "/v1/engineers/eng_nobody/stop", ""), 404, "not_found")
	r.want(a("POST", p+"/explode", ""), 404, "not_found")

	r.want(a("PUT", p+"/subscription", `{"subscription":"x"}`), 400, "bad_request")
	r.done(a("PUT", p+"/subscription", `{"subscription":"`+link+`2"}`))
	r.want(a("PUT", "/v1/engineers/eng_nobody/subscription", `{"subscription":"`+link+`"}`), 404, "not_found")
	r.want(a("POST", "/v1/engineers/eng_nobody/wifi-password/show", ""), 404, "not_found")
	for range 2 { // the one of the set-up, and a new one
		w := httptest.NewRecorder() // not through send: this answer, and no other, holds the password
		r.admin.ServeHTTP(w, httptest.NewRequest("POST", "http://x"+p+"/wifi-password/show", nil))
		want := `{"password":"` + r.st.Get().Engineers[id].WiFiPassword.Reveal() + `"}`
		if w.Code != 200 || strings.TrimSpace(w.Body.String()) != want || w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("show: %d %v", w.Code, w.Header())
		}
		r.want(a("POST", p+"/wifi-password/show", ""), 409, "already_shown")
		r.done(a("POST", p+"/wifi-password/replace", ""))
	}
	if got = r.want(a("GET", p, ""), 200, ""); got.body["wifi_password"] != "ready" {
		t.Error(got.raw)
	}

	if got = r.want(a("GET", "/v1/control", ""), 200, ""); got.body["state"] != "not_set_up" {
		t.Error(got.raw)
	}
	r.want(a("PUT", "/v1/control/profile", `{"subscription":""}`), 400, "bad_request")
	r.done(a("PUT", "/v1/control/profile", `{"subscription":"`+link+`"}`))
	if got = r.want(a("GET", "/v1/control", ""), 200, ""); got.body["state"] != "online" || got.body["exit_ip"] == "" {
		t.Error(got.raw)
	}
	got = r.want(a("GET", "/v1/control/selections", ""), 200, "")
	if !strings.Contains(got.raw, `"name":"Main"`) {
		t.Error(got.raw)
	}
	r.done(a("PUT", "/v1/control/selections", `{"group":"Main","node":"node-1"}`))
	r.want(a("PUT", "/v1/control/selections", `{"group":"Main","node":"x"}`), 400, "bad_request")

	r.want(a("GET", "/v1/company-rules", ""), 200, "")
	rule := `{"type":"domain","value":"c.example.com","target":"direct"}`
	r.done(a("PUT", "/v1/company-rules", `{"rev":0,"rules":[`+rule+`]}`))
	r.want(a("PUT", "/v1/company-rules", `{"rev":0,"rules":[]}`), 409, "stale_rev")
	r.want(a("PUT", "/v1/company-rules", `{"rules":[]}`), 400, "bad_request")
	r.want(a("PUT", "/v1/company-rules", `{"rev":1,"rules":[{"type":"domain","value":"a,b","target":"direct"}]}`), 422, "invalid_rule")
	r.want(a("PUT", "/v1/company-rules", `{"rev":1,"rules":[{"type":"domain","value":"a.example.com","target":"REJECT"}]}`), 422, "target_not_allowed")
	r.done(a("POST", "/v1/reload-all", ""))

	if got = r.want(a("GET", "/v1/office-access", ""), 200, ""); got.body["in_force"] != true || got.body["rev"] != 0.0 {
		t.Error(got.raw)
	}
	r.done(a("PUT", "/v1/office-access", `{"rev":0,"rules":[{"address":"192.0.2.10","protocol":"tcp","port":443}]}`))
	r.want(a("PUT", "/v1/office-access", `{"rev":0,"rules":[]}`), 409, "stale_rev")
	r.want(a("PUT", "/v1/office-access", `{"rev":1,"rules":[{"address":"10.40.2.1","protocol":"tcp","port":443}]}`), 400, "bad_request")
	r.want(a("PUT", "/v1/office-access", `{"rev":1,"rules":[{"address":"192.0.2.10","protocol":"tcp","port":0}]}`), 400, "bad_request")

	if got = r.want(a("GET", "/v1/preflight", ""), 200, ""); got.body["ok"] != true {
		t.Error(got.raw)
	}
	r.want(a("GET", "/v1/ops/op_nothing", ""), 404, "not_found")
	got = r.want(a("GET", "/v1/ops", ""), 200, "")
	seen := map[string]int{}
	for _, o := range got.body["ops"].([]any) {
		seen[fmt.Sprint(o.(map[string]any)["kind"], " ", o.(map[string]any)["state"])]++
	}
	if want := map[string]int{"reload_all done": 1, "company_rules done": 1, "office_access done": 1, "control_select done": 1, "control_profile done": 1}; !maps.Equal(seen, want) {
		t.Errorf("%v", seen)
	}
	if got = r.want(a("GET", p, ""), 200, ""); got.body["devices"] != 0.0 {
		t.Error(got.raw)
	}
	r.router.Edit(func(w *fake.World) { w.Fail["Network.Devices"] = "not known" })
	if got = r.want(a("GET", p, ""), 200, ""); got.body["devices"] != nil || got.body["state"] != "online" {
		t.Error(got.raw)
	}
	r.want(a("GET", p+"/delete-preview", ""), 200, "")
	r.want(a("DELETE", p, `{"confirm_name":"alexa"}`), 400, "confirm_mismatch")
	r.done(r.send(r.admin, "DELETE", p, `{"confirm_name":"alex"}`, api.ActorHeader, "Office Admin"))
	r.want(a("GET", p, ""), 404, "not_found")

	got = r.want(a("GET", "/v1/log", ""), 200, "")
	first := got.body["entries"].([]any)[0].(map[string]any)
	if first["who"] != "alex" || first["by"] != "Office Admin" || first["action"] != "delete" || first["result"] != "done" {
		t.Error(first)
	}
	r.noSecrets()
}

// The portal's socket has none of the administrator's routes, whoever asks.
func TestPortalHasNoAdminRoutes(t *testing.T) {
	r := newRig(t)
	id := r.add("alex")
	p, in := "/v1/engineers/"+id, `{"subscription":"`+link+`"}`
	for _, header := range [][]string{nil, r.session("alex")} {
		for _, c := range [][3]string{{"PUT", p + "/subscription", in}, {"POST", p + "/wifi-password/show"}, {"POST", p + "/wifi-password/replace"},
			{"GET", "/v1/control"}, {"PUT", "/v1/control/profile", in}, {"GET", p}} {
			r.want(r.send(r.portal, c[0], c[1], c[2], header...), 404, "not_found")
		}
	}
	if e := r.st.Get().Engineers[id]; e.WiFiShown || e.LastOp == "" {
		t.Error("something happened")
	}
	r.noSecrets()
}

func (r *rig) noSecrets() {
	r.t.Helper()
	all := r.everything.String()
	bad := []string{"tok3n", "s3cretQuery", "sub.example.net"}
	for _, e := range r.st.Get().Engineers {
		bad = append(bad, e.WiFiPassword.Reveal())
	}
	for _, s := range bad {
		if strings.Contains(all, s) {
			r.t.Errorf("an answer holds %q", s)
		}
	}
}

// Administrators see who shares an exit address, for as long as it is so. The portal never names
// another engineer.
func TestSameExit(t *testing.T) {
	r := newRig(t)
	ids := map[string]string{}
	for _, n := range []string{"alex", "blake", "casey"} {
		ids[n] = r.add(n)
	}
	same := func(name, want string) {
		t.Helper()
		got := r.want(r.send(r.admin, "GET", "/v1/engineers/"+ids[name], ""), 200, "")
		if fmt.Sprint(got.body["same_exit"]) != want || got.body["state"] != "online" {
			t.Errorf("%s: %s, want %s", name, got.raw, want)
		}
	}
	same("alex", "[]")
	err := r.st.Update(func(s *store.State) error {
		s.Engineers[ids["blake"]].ExitIP = s.Engineers[ids["alex"]].ExitIP
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	same("alex", "[blake]")
	same("blake", "[alex]")
	same("casey", "[]")
	me := r.want(r.send(r.portal, "GET", "/v1/me", "", r.session("alex")...), 200, "")
	if strings.Contains(me.raw, "blake") || strings.Contains(me.raw, "same_exit") {
		t.Errorf("the portal says %s", me.raw)
	}
	r.done(r.send(r.admin, "POST", "/v1/engineers/"+ids["blake"]+"/stop", ""))
	same("alex", "[]")
}

// TestPortalRoutes goes through every portal route and every code of the design.
func TestPortalRoutes(t *testing.T) {
	r := newRig(t)
	id := r.add("alex")
	p := func(method, target, body string, h ...string) reply {
		t.Helper()
		return r.send(r.portal, method, target, body, h...)
	}
	r.want(p("POST", "/v1/session", `{"id_token":"forged","nonce":"n"}`), 401, "invalid_token")
	r.want(p("POST", "/v1/session", `{"id_token":"alex","nonce":"other"}`), 401, "invalid_token")
	r.want(p("POST", "/v1/session", `{"id_token":"down","nonce":"n"}`), 503, "sign_in_unavailable")
	r.want(p("POST", "/v1/session", `{"id_token":"often","nonce":"n"}`), 429, "too_many_sign_ins")
	r.want(p("POST", "/v1/session", `{"id_token":"stranger","nonce":"n"}`), 403, "no_profile")
	r.want(p("GET", "/v1/me", ""), 401, "session_expired")
	s := r.session("alex")
	got := r.want(p("GET", "/v1/me", "", s...), 200, "")
	if got.body["name"] != "alex" || got.body["state"] != "online" || got.body["rules_rev"] != 0.0 || len(got.body) != 4 {
		t.Error(got.raw)
	}
	got = r.want(p("GET", "/v1/me/rules", "", s...), 200, "")
	if got.raw != `{"company":[],"history":[],"personal":[],"rev":0}`+"\n" {
		t.Error(got.raw)
	}
	put := func(rev int, rule string) reply {
		t.Helper()
		return p("PUT", "/v1/me/rules", fmt.Sprintf(`{"rev":%d,"rules":[%s]}`, rev, rule), s...)
	}
	r.want(put(0, `{"type":"domain_suffix","value":"example.org","target":"direct"}`), 200, "")
	r.want(put(0, ``), 409, "stale_rev")
	r.want(put(1, `{"type":"domain","value":"x","target":"direct"}`), 422, "invalid_rule")
	r.want(put(1, `{"type":"ip_cidr","value":"198.51.100.0/23","target":"direct"}`), 422, "invalid_rule")
	r.want(put(1, `{"type":"domain","value":"x.example.com","target":"Other group"}`), 422, "target_not_allowed")
	got = r.want(p("GET", "/v1/me/check?host=www.example.org", "", s...), 200, "")
	if got.body["target"] != "direct" || got.body["layer"] != "personal" || got.body["rule"] == nil {
		t.Error(got.raw)
	}
	got = r.want(p("GET", "/v1/me/check?host=www.example.com", "", s...), 200, "")
	if got.body["layer"] != "profile" || got.body["target"] != "proxy" {
		t.Error(got.raw)
	}
	r.want(p("GET", "/v1/me/check?host=a%20b", "", s...), 400, "bad_request")
	r.want(p("POST", "/v1/me/rules/undo", `{"rev":1}`, s...), 200, "")
	r.want(p("POST", "/v1/me/rules/undo", `{"rev":2}`, s...), 409, "nothing_to_undo")

	n := 0
	r.router.Before = func(_ context.Context, call string, _ int) error {
		if call == "Rules.Apply" {
			if n++; n == 1 {
				return errors.New("no")
			}
		}
		return nil
	}
	r.want(put(2, `{"type":"domain","value":"x.example.com","target":"proxy"}`), 502, "apply_failed_restored")

	// stopped: the portal shows, and changes nothing
	r.done(r.send(r.admin, "POST", "/v1/engineers/"+id+"/stop", ""))
	if got = r.want(p("GET", "/v1/me", "", s...), 200, ""); got.body["state"] != "stopped" {
		t.Error(got.raw)
	}
	r.want(put(2, ``), 409, "instance_down")
	r.want(p("GET", "/v1/me/check?host=example.com", "", s...), 409, "instance_down")

	s2 := r.session("alex")
	r.want(p("DELETE", "/v1/session", "", s...), 204, "")
	r.want(p("GET", "/v1/me", "", s...), 401, "session_expired")
	r.want(p("GET", "/v1/me", "", s2...), 200, "")
	r.done(r.send(r.admin, "POST", "/v1/engineers/"+id+"/suspend", ""))
	r.want(p("GET", "/v1/me", "", s2...), 401, "session_expired")
	r.want(p("POST", "/v1/session", `{"id_token":"alex","nonce":"n"}`), 403, "suspended")
	r.noSecrets()
}

// TestHostilePortal is a portal that an attacker controls. It holds alex's session and
// tries everything it can send to reach blake or an admin route.
func TestHostilePortal(t *testing.T) {
	r := newRig(t)
	r.add("alex")
	blake := r.add("blake")
	s := r.session("alex")
	blakeRules := func() string {
		p, err := r.st.LoadRules(blake)
		if err != nil {
			t.Fatal(err)
		}
		return fmt.Sprint(p)
	}
	before := blakeRules()

	// no admin route exists here, with or without a session, however it is spelled
	for _, method := range []string{"GET", "POST", "PUT", "DELETE", "PATCH", "OPTIONS", "CONNECT", "HEAD"} {
		for _, path := range []string{"/v1/engineers", "/v1/engineers/" + blake, "/v1/engineers/" + blake + "/suspend",
			"/v1/engineers/" + blake + "/follow", "/v1/engineers/" + blake + "/delete-preview", "/v1/control/selections",
			"/v1/company-rules", "/v1/reload-all", "/v1/office-access", "/v1/preflight", "/v1/ops/x", "/v1/log",
			"/v1/me/../engineers", "/v1/me/rules/../../engineers", "//v1/engineers", "/v1//engineers", "/V1/engineers",
			"/v1/me/" + blake, "/v1/me/rules/" + blake, "/v1/engineers/" + blake + "/rules", "/"} {
			got := r.send(r.portal, method, path, "", s...)
			if got.status != 404 || got.code() != "not_found" {
				t.Errorf("%s %s: %d %s", method, path, got.status, got.raw)
			}
		}
	}

	// naming blake in every place a request has still gives alex
	headers := append([]string{"X-Office-Actor", "blake", "X-Engineer", blake, "X-Engineer-Id", blake, "X-Slot", "2",
		"X-Forwarded-User", "blake@example.com", "X-Original-URL", "/v1/engineers", "X-HTTP-Method-Override", "DELETE",
		"Cookie", "session=" + blake + "; engineer=" + blake}, s...)
	query := "?engineer=" + blake + "&id=" + blake + "&slot=2&email=blake@example.com&session=" + blake
	if got := r.want(r.send(r.portal, "GET", "/v1/me"+query, "", headers...), 200, ""); got.body["name"] != "alex" {
		t.Errorf("got %s", got.raw)
	}
	rule := `{"type":"domain","value":"evil.example.com","target":"direct"}`
	r.want(r.send(r.portal, "PUT", "/v1/me/rules"+query, `{"rev":0,"rules":[`+rule+`]}`, headers...), 200, "")
	if after := blakeRules(); after != before {
		t.Errorf("blake's rules changed: %s", after)
	}

	// a body that names someone is refused whole
	for _, extra := range []string{`"engineer":"` + blake + `"`, `"id":"` + blake + `"`, `"slot":2`, `"email":"blake@example.com"`, `"name":"blake"`} {
		r.want(r.send(r.portal, "PUT", "/v1/me/rules", `{"rev":1,"rules":[],`+extra+`}`, s...), 400, "bad_request")
		r.want(r.send(r.portal, "POST", "/v1/me/rules/undo", `{"rev":1,`+extra+`}`, s...), 400, "bad_request")
		r.want(r.send(r.portal, "POST", "/v1/session", `{"id_token":"alex","nonce":"n",`+extra+`}`), 400, "bad_request")
	}

	// things that are not a session handle are not one
	for _, h := range []string{blake, "Bearer " + blake, "Bearer", "Bearer ", "Basic " + blake, "Bearer blake@example.com",
		"Bearer 2", s[1] + "x", strings.ToUpper(s[1]), "Bearer null", "Bearer " + strings.Repeat("A", 43)} {
		r.want(r.send(r.portal, "GET", "/v1/me", "", "Authorization", h), 401, "session_expired")
	}
	// two handles: the first counts, they are not mixed
	r.want(r.send(r.portal, "GET", "/v1/me", "", "Authorization", "Bearer "+blake, "Authorization", s[1]), 401, "session_expired")

	// an oversized body is cut off
	r.want(r.send(r.portal, "PUT", "/v1/me/rules", `{"rev":1,"rules":[`+strings.Repeat(" ", 2<<20)+`]}`, s...), 400, "bad_request")
	// the error for a broken body does not repeat it
	if got := r.send(r.portal, "POST", "/v1/session", `{"id_token":"SECRET`, s...); strings.Contains(got.raw, "SECRET") {
		t.Error(got.raw)
	}
	r.noSecrets()
}

// The whole way by hand over HTTP. The password is in the answer of one route only.
func TestByHandOverHTTP(t *testing.T) {
	r := newRigWith(t, true)
	a := func(method, target, body string) reply { return r.send(r.admin, method, target, body) }
	settled := func(p string, want string) {
		t.Helper()
		for end := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
			got := a("GET", p, "")
			if got.body["state"] == want {
				return
			}
			if time.Now().After(end) {
				t.Fatalf("not %s: %s", want, got.raw)
			}
		}
	}
	got := r.want(a("POST", "/v1/engineers", `{"name":"Alex","email":"alex@example.com","subscription":"`+link+`"}`), 202, "")
	p := "/v1/engineers/" + got.body["id"].(string)
	op := "/v1/ops/" + got.body["op"].(string)
	settled(op, "waiting")
	got = r.want(a("GET", p, ""), 200, "")
	step, _ := got.body["wifi_step"].(map[string]any)
	if got.body["wifi_password"] != "pending" || got.body["state"] != "online" || step["do"] != "add" || step["wifi_name"] != "Office-Eng" || step["vlan"] != 401.0 ||
		step["confirm"] != "I added it by hand in Omada" {
		t.Errorf("the engineer: %s", got.raw)
	}
	if list := r.want(a("GET", "/v1/engineers", ""), 200, ""); !strings.Contains(list.raw, `"wifi_step"`) {
		t.Error("the step is not in the list")
	}
	id := step["id"].(string)
	r.want(a("POST", p+"/wifi-step/confirm", `{"step":"`+id+`"}`), 409, "not_shown")
	w := httptest.NewRecorder() // not through send: this answer, and no other, holds the password
	r.admin.ServeHTTP(w, httptest.NewRequest("POST", "http://x"+p+"/wifi-password/show", nil))
	password := r.st.Get().Engineers[p[len("/v1/engineers/"):]].WiFiPassword.Reveal()
	if want := `{"password":"` + password + `","step":"` + id + `"}`; w.Code != 200 || strings.TrimSpace(w.Body.String()) != want {
		t.Errorf("show: %d", w.Code)
	}
	r.want(a("POST", p+"/wifi-step/confirm", `{"step":"9-add"}`), 409, "step_changed")
	r.want(a("POST", p+"/wifi-step/confirm", `{}`), 409, "step_changed")
	r.want(a("POST", "/v1/engineers/eng_nobody/wifi-step/confirm", `{"step":"`+id+`"}`), 404, "not_found")
	r.want(a("POST", p+"/wifi-step/confirm", `{"step":"`+id+`"}`), 202, "")
	settled(op, "done")
	if got = r.want(a("GET", p, ""), 200, ""); got.body["wifi_password"] != "shown" || got.body["wifi_step"] != nil {
		t.Errorf("after the confirmation: %s", got.raw)
	}
	if _, there := got.body["may_still_work"]; there {
		t.Errorf("online: %s", got.raw)
	}
	got = r.want(a("DELETE", p, `{"confirm_name":"Alex"}`), 202, "")
	settled("/v1/ops/"+got.body["op"].(string), "waiting")
	if still := r.want(a("GET", p, ""), 200, ""); !strings.Contains(still.raw, `"may_still_work":["wifi_password"]`) {
		t.Errorf("deleted and not confirmed: %s", still.raw)
	}
	r.want(a("POST", p+"/wifi-step/confirm", `{"step":"1-remove"}`), 202, "")
	settled("/v1/ops/"+got.body["op"].(string), "done")
	r.want(a("GET", p, ""), 404, "not_found")

	got = r.want(a("POST", "/v1/engineers", `{"name":"Wired","email":"w@example.com","subscription":"`+link+`","wifi":false}`), 202, "")
	settled("/v1/ops/"+got.body["op"].(string), "done")
	if got = r.want(a("GET", "/v1/engineers/"+got.body["id"].(string), ""), 200, ""); got.body["wifi_password"] != "none" {
		t.Errorf("without Wi-Fi: %s", got.raw)
	}
	if strings.Contains(r.everything.String(), password) {
		t.Error("the password is in another answer")
	}
}
