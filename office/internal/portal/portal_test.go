package portal

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"html"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/txehq/OpenClash/office/internal/api"
	"github.com/txehq/OpenClash/office/internal/backend"
	"github.com/txehq/OpenClash/office/internal/backend/fake"
	"github.com/txehq/OpenClash/office/internal/config"
	"github.com/txehq/OpenClash/office/internal/engine"
	"github.com/txehq/OpenClash/office/internal/idtoken"
	"github.com/txehq/OpenClash/office/internal/live"
	"github.com/txehq/OpenClash/office/internal/officelog"
	"github.com/txehq/OpenClash/office/internal/rules"
	"github.com/txehq/OpenClash/office/internal/secret"
	"github.com/txehq/OpenClash/office/internal/store"
)

const origin = "https://network.example.com"

// idp is a sign-in service that checks what the portal sends, as Keycloak does.
type idp struct {
	*httptest.Server
	key *rsa.PrivateKey

	mu    sync.Mutex
	user  string                // who is signed in there
	nonce string                // instead of the one asked for
	deny  bool                  // the person said no
	down  bool                  // it answers 503
	codes map[string]url.Values // code: the request it was given for
	posts []url.Values          // what the token address got
}

func newIDP(t *testing.T) *idp {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	p := &idp{key: key, user: "alex", codes: map[string]url.Values{}}
	p.Server = httptest.NewServer(p)
	t.Cleanup(p.Close)
	return p
}

func (p *idp) set(fn func()) { p.mu.Lock(); defer p.mu.Unlock(); fn() }

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func (p *idp) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.down {
		w.WriteHeader(503)
		return
	}
	send := func(v any) { _ = json.NewEncoder(w).Encode(v) }
	switch r.URL.Path {
	case "/.well-known/openid-configuration":
		send(map[string]any{"issuer": p.URL, "authorization_endpoint": p.URL + "/auth", "token_endpoint": p.URL + "/token", "jwks_uri": p.URL + "/keys"})
	case "/keys":
		send(map[string]any{"keys": []any{map[string]string{"kty": "RSA", "alg": "RS256", "use": "sig", "kid": "1",
			"n": b64(p.key.N.Bytes()), "e": b64(big.NewInt(int64(p.key.E)).Bytes())}}})
	case "/auth":
		q := r.URL.Query()
		if q.Get("redirect_uri") != origin+"/callback" || q.Get("client_id") != "office" || q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" || q.Get("nonce") == "" {
			w.WriteHeader(400)
			return
		}
		back := url.Values{"state": {q.Get("state")}, "iss": {p.URL}}
		if p.deny {
			back.Set("error", "access_denied")
		} else {
			code := b64([]byte(fmt.Sprint("code", len(p.codes))))
			p.codes[code] = q
			back.Set("code", code)
		}
		http.Redirect(w, r, q.Get("redirect_uri")+"?"+back.Encode(), 302)
	case "/token":
		_ = r.ParseForm()
		p.posts = append(p.posts, r.PostForm)
		asked := p.codes[r.PostForm.Get("code")]
		sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
		if asked == nil || b64(sum[:]) != asked.Get("code_challenge") || r.PostForm.Get("redirect_uri") != asked.Get("redirect_uri") {
			w.WriteHeader(400)
			send(map[string]string{"error": "invalid_grant"})
			return
		}
		delete(p.codes, r.PostForm.Get("code"))
		nonce := asked.Get("nonce")
		if p.nonce != "" {
			nonce = p.nonce
		}
		claims, _ := json.Marshal(map[string]any{"iss": p.URL, "sub": "id-" + p.user, "aud": "office", "nonce": nonce,
			"exp": time.Now().Add(time.Minute).Unix(), "iat": time.Now().Unix(), "email": p.user + "@example.com", "email_verified": true})
		head := b64([]byte(`{"alg":"RS256","kid":"1"}`)) + "." + b64(claims)
		h := sha256.Sum256([]byte(head))
		sig, _ := rsa.SignPKCS1v15(nil, p.key, crypto.SHA256, h[:])
		send(map[string]string{"id_token": head + "." + b64(sig), "access_token": "ACCESS-SECRET", "refresh_token": "REFRESH-SECRET"})
	default:
		w.WriteHeader(404)
	}
}

// rig is the portal over TLS, the daemon's real API on a real socket, and a pretend router.
type rig struct {
	t      *testing.T
	idp    *idp
	router *fake.Router
	engine *engine.Engine
	st     *store.Store
	addr   string // of the portal
	plain  string // of its plain HTTP
	sock   *http.Server
	log    *safeBuffer
	dir    string
}

type safeBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (b *safeBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}
func (b *safeBuffer) String() string { b.mu.Lock(); defer b.mu.Unlock(); return b.b.String() }

func writeCert(t *testing.T, dir, name string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tpl := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), DNSNames: []string{name},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	k, _ := x509.MarshalPKCS8PrivateKey(key)
	for f, b := range map[string]*pem.Block{"cert.pem": {Type: "CERTIFICATE", Bytes: der}, "key.pem": {Type: "PRIVATE KEY", Bytes: k}} {
		if err := os.WriteFile(filepath.Join(dir, f), pem.EncodeToMemory(b), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func newRig(t *testing.T) *rig {
	t.Helper()
	r := &rig{t: t, idp: newIDP(t), log: &safeBuffer{}, dir: t.TempDir()}
	log := slog.New(slog.NewTextHandler(r.log, nil))
	var err error
	if r.st, err = store.Open(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Issuer, cfg.ClientID, cfg.WiFiName = r.idp.URL, "office", "Office-Eng"
	r.router = fake.New("")
	r.router.AddControl()
	r.engine = engine.New(engine.Options{Store: r.st, Log: officelog.Open(filepath.Join(r.dir, "log"), time.Now), Config: cfg,
		Backends: r.router.Backends(), Live: &live.Static{Addrs: []netip.Addr{netip.MustParseAddr("203.0.113.200")}}, Now: time.Now, Logger: log})
	if err := r.engine.Start(); err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(r.dir, "portal.sock")
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	r.sock = &http.Server{Handler: api.Portal(r.engine, idtoken.New(r.idp.URL, "office", filepath.Join(r.dir, "used"), time.Now))}
	go func() { _ = r.sock.Serve(l) }()

	writeCert(t, r.dir, "network.example.com")
	open := func() net.Listener {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	web, plain := open(), open()
	r.addr, r.plain = web.Addr().String(), plain.Addr().String()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	set := Settings{Origin: origin, Cert: filepath.Join(r.dir, "cert.pem"), Key: filepath.Join(r.dir, "key.pem"), Issuer: r.idp.URL, ClientID: "office"}
	go func() {
		done <- Serve(ctx, set, socket, []net.Listener{web}, []net.Listener{plain}, log)
	}()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
		r.sock.Close()
		r.engine.Close()
		r.st.Close()
	})
	return r
}

func (r *rig) add(name, shown string) string {
	r.t.Helper()
	id, _, err := r.engine.Create(context.Background(), "test", engine.NewEngineer{Name: shown, Email: name + "@example.com", Link: secret.Text("https://sub.example.net/x")})
	if err != nil {
		r.t.Fatal(err)
	}
	r.until(func() bool { return r.st.Get().Engineers[id].State == store.Online })
	return id
}

func (r *rig) until(ok func() bool) {
	r.t.Helper()
	for end := time.Now().Add(10 * time.Second); !ok(); time.Sleep(2 * time.Millisecond) {
		if time.Now().After(end) {
			r.t.Fatal("it does not happen")
		}
	}
}

func (r *rig) do(id, what string) {
	r.t.Helper()
	if _, err := r.engine.Begin(id, what, "test", nil); err != nil {
		r.t.Fatal(err)
	}
	r.until(func() bool { s := r.st.Get(); return !s.Ops[s.Engineers[id].LastOp].Ended.IsZero() })
}

// browser keeps cookies and sends what a browser sends with our own forms.
type browser struct {
	r    *rig
	c    *http.Client
	jar  http.CookieJar
	last *page
}

type page struct {
	status int
	body   string
	header http.Header
	url    *url.URL
}

func (r *rig) browser() *browser { return r.browserAt("network.example.com:443") }

// browserAt is a browser for which this host and port are the portal.
func (r *rig) browserAt(host string) *browser {
	jar, _ := cookiejar.New(nil)
	tr := &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, DialContext: func(ctx context.Context, n, addr string) (net.Conn, error) {
		switch addr {
		case host:
			addr = r.addr
		case "network.example.com:80":
			addr = r.plain
		}
		return (&net.Dialer{}).DialContext(ctx, n, addr)
	}}
	r.t.Cleanup(tr.CloseIdleConnections)
	return &browser{r: r, jar: jar, c: &http.Client{Jar: jar, Transport: tr}}
}

func (b *browser) send(req *http.Request) *page {
	b.r.t.Helper()
	resp, err := b.c.Do(req)
	if err != nil {
		b.r.t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		b.r.t.Fatal(err)
	}
	b.last = &page{resp.StatusCode, string(body), resp.Header, resp.Request.URL}
	return b.last
}

func (b *browser) get(path string, header ...string) *page {
	b.r.t.Helper()
	req, _ := http.NewRequest("GET", origin+path, nil)
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	return b.send(req)
}

func (b *browser) post(path string, form url.Values, header ...string) *page {
	b.r.t.Helper()
	req, _ := http.NewRequest("POST", origin+path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", origin)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	for i := 0; i+1 < len(header); i += 2 {
		if req.Header.Del(header[i]); header[i+1] != "" {
			req.Header.Set(header[i], header[i+1])
		}
	}
	return b.send(req)
}

var (
	inputTag  = regexp.MustCompile(`<input[^>]*>`)
	selectTag = regexp.MustCompile(`(?s)<select[^>]* name="([a-z]+)".*?</select>`)
	chosen    = regexp.MustCompile(`<option value="([^"]*)" selected>`)
	attr      = regexp.MustCompile(`(name|value)="([^"]*)"`)
)

// form is what the page's rules form holds, with the given changes: name, value, ...
func (p *page) form(change ...string) url.Values {
	f := url.Values{}
	for _, tag := range inputTag.FindAllString(p.body, -1) {
		a := map[string]string{}
		for _, m := range attr.FindAllStringSubmatch(tag, -1) {
			a[m[1]] = html.UnescapeString(m[2])
		}
		f.Add(a["name"], a["value"])
	}
	for _, m := range selectTag.FindAllStringSubmatch(p.body, -1) {
		if c := chosen.FindStringSubmatch(m[0]); c != nil {
			f.Set(m[1], c[1])
		}
	}
	for i := 0; i+1 < len(change); i += 2 {
		f.Set(change[i], change[i+1])
	}
	return f
}

// press presses a button of the page that is open, which must be there.
func (b *browser) press(do string, change ...string) *page {
	b.r.t.Helper()
	if !strings.Contains(b.last.body, `name="do" value="`+do+`"`) {
		b.r.t.Fatalf("there is no button %q on:\n%s", do, b.last.text())
	}
	return b.post("/rules", b.last.form(append(change, "do", do)...))
}

func (b *browser) signIn(user string) *page {
	b.r.t.Helper()
	b.r.idp.set(func() { b.r.idp.user = user })
	return b.get("/signin", "Sec-Fetch-Site", "same-origin")
}

var (
	tags   = regexp.MustCompile(`<[^>]*>`)
	spaces = regexp.MustCompile(`\s+`)
)

// text is the page as it is read.
func (p *page) text() string {
	return spaces.ReplaceAllString(html.UnescapeString(tags.ReplaceAllString(p.body, "")), " ")
}

func (p *page) want(t *testing.T, status int, texts ...string) *page {
	t.Helper()
	if p.status != status {
		t.Errorf("status %d, want %d", p.status, status)
	}
	for _, s := range texts {
		if !strings.Contains(p.text(), s) {
			t.Errorf("no %q in:\n%s", s, p.text())
		}
	}
	return p
}

func (p *page) not(t *testing.T, texts ...string) *page {
	t.Helper()
	for _, s := range texts {
		if strings.Contains(p.text(), s) {
			t.Errorf("there is %q in:\n%s", s, p.text())
		}
	}
	return p
}

func (b *browser) cookie(name string) string {
	u, _ := url.Parse(origin + "/")
	for _, c := range b.jar.Cookies(u) {
		if c.Name == name {
			return c.Value
		}
	}
	return ""
}

func (r *rig) rules(id string) string {
	r.t.Helper()
	p, err := r.st.LoadRules(id)
	if err != nil {
		r.t.Fatal(err)
	}
	return fmt.Sprint(p.Rev, p.Rules)
}

// failApply makes the next n calls of Rules.Apply fail.
func (r *rig) failApply(n int) {
	var mu sync.Mutex
	r.router.Before = func(_ context.Context, call string, _ int) error {
		mu.Lock()
		defer mu.Unlock()
		if call == "Rules.Apply" && n > 0 {
			n--
			return &backend.Error{Message: "the DNS check failed"}
		}
		return nil
	}
}

func TestSignInAndOut(t *testing.T) {
	r := newRig(t)
	r.add("alex", "Alex")
	b := r.browser()
	b.get("/").want(t, 200, "Sign in", "Your office internet may be stopped.")
	p := b.signIn("alex").want(t, 200, "Alex · your exit IP 203.0.113.1", "You have no rules.")
	if p.url.String() != origin+"/" {
		t.Errorf("the address is %s: the code must not stay in it", p.url)
	}
	sent := r.idp.posts[0]
	if sent.Get("code_verifier") == "" || sent.Has("client_secret") {
		t.Errorf("token request: %v", sent)
	}
	session := b.cookie(sessionCookie)
	if session == "" || b.cookie(signInCookie) != "" {
		t.Error("cookies after the sign-in")
	}
	b.post("/signout", nil).want(t, 200, "You are signed out here")
	if b.cookie(sessionCookie) != "" {
		t.Error("the cookie is still there")
	}
	// a stolen copy of the cookie is worth nothing after the sign-out
	b.get("/", "Cookie", sessionCookie+"="+session).want(t, 200, "You are signed out").not(t, "Alex")
	for _, s := range []string{"ACCESS-SECRET", "REFRESH-SECRET", session, sent.Get("code"), sent.Get("code_verifier")} {
		if strings.Contains(r.log.String(), s) {
			t.Errorf("the log holds %q", s)
		}
	}
}

func TestNewSignInEndsTheOldSession(t *testing.T) {
	r := newRig(t)
	r.add("alex", "Alex")
	b := r.browser()
	b.signIn("alex")
	old := b.cookie(sessionCookie)
	b.signIn("alex").want(t, 200, "Alex")
	r.browser().get("/", "Cookie", sessionCookie+"="+old).not(t, "Alex")
}

// The daemon takes 20 sign-ins of one account within about an hour. The next one is told so, and not
// that sign-in is down.
func TestTooManySignIns(t *testing.T) {
	r := newRig(t)
	r.add("alex", "Alex")
	in := func(i int) *page {
		b := r.browser() // each from a network of its own, or the portal's own limit comes first
		b.c.Transport.(*http.Transport).DialContext = func(ctx context.Context, n, addr string) (net.Conn, error) {
			if addr != "network.example.com:443" { // the sign-in service
				return (&net.Dialer{}).DialContext(ctx, n, addr)
			}
			return (&net.Dialer{LocalAddr: &net.TCPAddr{IP: net.IPv4(127, 0, byte(i), 1)}}).DialContext(ctx, n, r.addr)
		}
		return b.signIn("alex")
	}
	for i := range 20 {
		in(i+1).want(t, 200)
	}
	in(21).want(t, 429, "Too many sign-ins with this account", "Your rules stay as they are. Try again in an hour.")
}

func TestSignInRefused(t *testing.T) {
	r := newRig(t)
	id := r.add("alex", "Alex")
	in := func(b *browser) bool { return b.cookie(sessionCookie) != "" }

	b := r.browser()
	b.signIn("stranger").want(t, 403, "You don’t have an office network profile", "Ask an office network administrator to add you.", "Use another account")
	r.idp.set(func() { r.idp.nonce = "another" })
	b.signIn("alex").want(t, 400, "Sign-in did not finish")
	r.idp.set(func() { r.idp.nonce, r.idp.deny = "", true })
	b.signIn("alex").want(t, 400, "Sign-in did not finish")
	r.idp.set(func() { r.idp.deny, r.idp.down = false, true })
	b.signIn("alex").want(t, 503, "Sign-in is unavailable", "Your rules stay as they are.", "It may be stopped. Ask an office network administrator.")
	r.idp.set(func() { r.idp.down = false })

	// An attacker's own sign-in, handed to someone else: their browser has not begun it.
	c := r.browser()
	c.c.CheckRedirect = func(q *http.Request, _ []*http.Request) error {
		if q.URL.Path == "/callback" {
			return http.ErrUseLastResponse
		}
		return nil
	}
	back := c.signIn("alex").header.Get("Location")
	query := strings.TrimPrefix(back, origin)
	b.get(query).want(t, 400, "Sign-in did not finish")
	// the same in the browser that began it, with one thing changed
	u, _ := url.Parse(back)
	for name, value := range map[string]string{"state": "x", "iss": "https://other.example.com", "code": ""} {
		q := u.Query()
		q.Set(name, value)
		d := r.browser()
		d.c.CheckRedirect = c.c.CheckRedirect
		d.jar = c.jar
		d.get("/callback?"+q.Encode(), "Cookie", signInCookie+"="+c.cookie(signInCookie)).want(t, 400, "Sign-in did not finish")
	}
	c.c.CheckRedirect = nil
	c.get(query).want(t, 200, "Alex")
	// and again: the code and the cookie count once
	c.get(query).want(t, 400, "Sign-in did not finish")
	if in(b) {
		t.Error("a refused sign-in left a session")
	}

	r.do(id, "suspend")
	c.get("/").want(t, 200, "You are signed out")
	c.signIn("alex").want(t, 403, "Your office network access is suspended")
	if in(c) {
		t.Error("a suspended person has a session")
	}
	// other=login asks again who it is
	c.c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	if l := c.get("/signin?account=other", "Sec-Fetch-Site", "same-origin").header.Get("Location"); !strings.Contains(l, "prompt=login") {
		t.Error(l)
	}
}

// Only a form of our own page changes anything.
func TestCrossSite(t *testing.T) {
	r := newRig(t)
	id := r.add("alex", "Alex")
	b := r.browser()
	b.signIn("alex")
	form := url.Values{"who": {b.last.form().Get("who")}, "rev": {"0"}, "rule": {"domain evil.example.com direct"}, "do": {"apply"}}
	before := r.rules(id)
	for _, h := range [][]string{
		{"Origin", ""},
		{"Origin", "", "Sec-Fetch-Site", ""},
		{"Origin", "null"},
		{"Origin", "https://evil.example.org", "Sec-Fetch-Site", "cross-site"},
		{"Origin", "https://evil.example.org", "Sec-Fetch-Site", ""},
		{"Origin", "https://wiki.example.com", "Sec-Fetch-Site", "same-site"}, // a neighbour: SameSite alone lets it in
		{"Origin", "http://network.example.com"},
		{"Origin", origin + ":8443"},
		{"Origin", origin + ".evil.example.org"},
		{"Origin", origin, "Sec-Fetch-Site", "cross-site"},
	} {
		for _, path := range []string{"/rules", "/signout"} {
			b.post(path, form, h...).want(t, 403, "Nothing was changed.")
		}
	}
	if r.rules(id) != before {
		t.Error("the rules changed")
	}
	b.get("/rules?do=apply&rev=0&rule=domain+evil.example.com+direct").want(t, 200, "You have no rules.")
	b.get("/signout").want(t, 404)
	b.get("/").want(t, 200, "Alex")
	// and the same form from our page works
	b.post("/rules", form).want(t, 200, "Applied.", "evil.example.com")

	b.c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	for _, site := range []string{"cross-site", "same-site"} {
		if p := b.get("/signin", "Sec-Fetch-Site", site); p.header.Get("Location") != "/" || p.header.Get("Set-Cookie") != "" {
			t.Errorf("another site started a sign-in: %v", p.header)
		}
	}
}

func TestHeadersAndCookies(t *testing.T) {
	r := newRig(t)
	r.add("alex", "Alex")
	b := r.browser()
	b.c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	check := func(p *page) {
		t.Helper()
		for k, v := range map[string]string{
			"Content-Security-Policy": "default-src 'none'; style-src 'self'; img-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'",
			"X-Frame-Options":         "DENY", "X-Content-Type-Options": "nosniff", "Referrer-Policy": "same-origin",
			"Strict-Transport-Security": "max-age=31536000",
		} {
			if p.header.Get(k) != v {
				t.Errorf("%s: %s is %q", p.url, k, p.header.Get(k))
			}
		}
		for _, c := range (&http.Response{Header: p.header}).Cookies() {
			if !strings.HasPrefix(c.Name, "__Host-") || !c.Secure || !c.HttpOnly || c.SameSite != http.SameSiteLaxMode || c.Path != "/" || c.Domain != "" {
				t.Errorf("cookie %s", c.Raw)
			}
			if c.Name == sessionCookie && (c.MaxAge > 8*3600 || c.MaxAge < 7*3600) {
				t.Errorf("the session cookie lasts %d s", c.MaxAge)
			}
		}
		if !strings.Contains(p.url.Path, ".") && p.header.Get("Cache-Control") != "no-store" {
			t.Errorf("%s may be stored", p.url)
		}
	}
	check(b.get("/"))
	check(b.get("/nothing").want(t, 404))
	p := b.get("/signin", "Sec-Fetch-Site", "none")
	for p.status/100 == 3 && p.url.Path != "/" {
		if p.url.Host == "network.example.com" {
			check(p)
		}
		to, _ := p.url.Parse(p.header.Get("Location"))
		req, _ := http.NewRequest("GET", to.String(), nil)
		p = b.send(req)
	}
	check(p.want(t, 200, "Alex"))
	check(b.post("/rules", url.Values{}).want(t, 400))
	check(b.post("/rules", url.Values{}, "Origin", "null").want(t, 403))
	for _, f := range regexp.MustCompile(`href="(/[a-z]+\.[a-z]+\?v=[0-9a-f]+)"`).FindAllStringSubmatch(p.body, -1) {
		check(b.get(f[1]).want(t, 200))
	}
	// another name for the same address is refused: DNS rebinding
	req, _ := http.NewRequest("GET", origin+"/", nil)
	req.Host = "evil.example.org"
	check(b.send(req).want(t, 421))
}

// What a name or a typed value holds is text and never markup.
func TestEscaped(t *testing.T) {
	r := newRig(t)
	r.add("alex", `<script>alert(1)</script>"'&`)
	b := r.browser()
	p := b.signIn("alex").want(t, 200, `<script>alert(1)</script>"'&`)
	bad := regexp.MustCompile(`(?i)<script|<img|<svg|\son[a-z]+\s*=|javascript:|style=`)
	clean := func(p *page) {
		t.Helper()
		// what is in quotes is a value, and what is between tags is text: neither does anything
		outside := strings.Join(tags.FindAllString(regexp.MustCompile(`"[^"]*"`).ReplaceAllString(p.body, `""`), -1), "\n")
		if m := bad.FindString(outside); m != "" {
			t.Errorf("the page holds %q:\n%s", m, p.body)
		}
	}
	clean(p)
	for _, x := range []string{`"><script>alert(1)</script>`, `' onfocus=alert(1) autofocus='`, `<img src=x onerror=alert(1)>`, "a\x00b</title><script>", `{{.}}`, `https://x.example.com/"onclick=alert(1)`} {
		b.get("/")
		clean(b.press("add"))
		p := b.press("done", "value", x, "host", x).want(t, 422)
		clean(p)
		if got := p.form().Get("value"); got != x && !strings.Contains(x, "\x00") {
			t.Errorf("typed %q, kept %q", x, got)
		}
		clean(b.press("check", "host", x))
		clean(b.post("/rules", url.Values{"rev": {"0"}, "rule": {strings.ReplaceAll(x, " ", "") + " " + strings.ReplaceAll(x, " ", "") + " <b>"}, "do": {"apply"}}))
	}
}

// A browser under someone else's control still reaches only the person of its session.
func TestOnlyOnesOwn(t *testing.T) {
	r := newRig(t)
	r.add("alex", "Alex")
	blake := r.add("blake", "Blake")
	if _, err := r.engine.SetPersonal(blake, 0, []rules.Rule{{Type: "domain", Value: "private.blake.example.com", Target: "direct"}}, false); err != nil {
		t.Fatal(err)
	}
	before := r.rules(blake)
	b := r.browser()
	b.signIn("alex")
	everywhere := "engineer=" + blake + "&id=" + blake + "&slot=2&email=blake@example.com&name=Blake&session=" + blake
	extra, _ := url.ParseQuery(everywhere)
	headers := []string{"X-Engineer", blake, "X-Office-Actor", "Blake", "X-Forwarded-User", "blake@example.com", "Authorization", "Bearer " + blake, "X-Forwarded-For", "10.40.2.5"}
	for _, p := range []string{"/", "/blake", "/rules/" + blake, "/v1/me", "/v1/engineers", "/v1/engineers/" + blake, "/../v1/engineers", "/%2e%2e/v1/engineers"} {
		b.get(p+"?"+everywhere, headers...).not(t, "Blake", "private.blake")
	}
	for _, do := range []string{"apply", "undo", "check", "enter", "continue", "edit-0", "remove-0", "up-0", "down-99", "edit--1", "x"} {
		f := url.Values{"rev": {"0"}, "rule": {"domain a.example.com direct"}, "do": {do}, "host": {"private.blake.example.com&engineer=" + blake}}
		for k, v := range extra {
			f[k] = v
		}
		b.post("/rules?"+everywhere, f, headers...).not(t, "Blake", "because of your rule for private")
	}
	for _, s := range []string{blake, "blake@example.com", "", "2", strings.Repeat("A", 43), strings.Repeat("A", 5000)} {
		r.browser().get("/", "Cookie", sessionCookie+"="+s).not(t, "Blake", "Alex")
	}
	// two session cookies are none
	r.browser().get("/", "Cookie", sessionCookie+"="+b.cookie(sessionCookie)+"; "+sessionCookie+"="+blake).not(t, "Blake", "Alex")
	if r.rules(blake) != before {
		t.Error("blake's rules changed")
	}
}

func TestEditing(t *testing.T) {
	r := newRig(t)
	id := r.add("alex", "Alex")
	b := r.browser()
	b.signIn("alex")
	add := func(kind, value, target string) *page {
		t.Helper()
		b.press("add")
		return b.press("done", "type", kind, "value", value, "target", target)
	}
	add("domain_suffix", " Docs.Vendor.example. ", "proxy").want(t, 200, "docs.vendor.example", "Not applied yet")
	add("domain", "bank.example", "direct")
	add("ip_cidr", "203.0.113.9", "direct").want(t, 200, "203.0.113.9/32")
	if got := r.rules(id); got != "0 []" {
		t.Errorf("applied too early: %s", got)
	}
	b.press("apply").want(t, 200, "Applied.").not(t, "Not applied yet")
	all := "1 [{domain_suffix docs.vendor.example proxy} {domain bank.example direct} {ip_cidr 203.0.113.9/32 direct}]"
	if got := r.rules(id); got != all {
		t.Error(got)
	}
	b.get("/").not(t, "Applied.") // it is said once

	// reorder, edit and remove, then apply at once with a rule still open
	p := b.press("up-1")
	if !strings.Contains(p.body, `aria-label="Move bank.example down" autofocus`) {
		t.Error("the keyboard is not on the rule that moved")
	}
	b.press("down-1").want(t, 200, "203.0.113.9/32")
	b.press("remove-1")
	b.press("edit-1")
	b.press("apply", "value", "docs2.vendor.example", "target", "direct").want(t, 200, "Applied.")
	if got := r.rules(id); got != "2 [{domain bank.example direct} {domain_suffix docs2.vendor.example direct}]" {
		t.Error(got)
	}
	b.last.want(t, 200, "Earlier versions (2)", "Replaced just now")

	b.press("check", "host", "https://www.docs2.vendor.example/x?y").want(t, 200, "Goes to Direct, because of your rule for docs2.vendor.example.")
	b.press("check", "host", "other.example.org:443").want(t, 200, "Goes to Proxy, because of your profile.")
	b.press("check", "host", "not a site").want(t, 200, "“not a site” is not a site.")

	b.press("remove-0")
	b.press("discard").want(t, 200, "bank.example").not(t, "Not applied yet")
	b.press("undo").want(t, 200, "Last change undone.")
	if got := r.rules(id); got != strings.Replace(all, "1 ", "3 ", 1) {
		t.Error(got)
	}
	b.press("undo")
	b.last.want(t, 200, "You have no rules.")
	if strings.Contains(b.last.body, `value="undo"`) {
		t.Error("there is nothing left to undo")
	}
	// Enter in a text field does what one expects
	b.press("add")
	b.press("enter", "value", "enter.example.com").want(t, 200, "Not applied yet", "enter.example.com")
	b.press("enter", "host", "enter.example.com").want(t, 200, "Goes to Proxy", "Changes you have not applied don’t count.")
}

func TestRefusedRuleKeepsTheWords(t *testing.T) {
	r := newRig(t)
	id := r.add("alex", "Alex")
	b := r.browser()
	b.signIn("alex")
	b.press("add")
	b.press("done", "value", "first.example.com")
	b.press("add")
	// "apply" with a wrong rule open applies nothing
	p := b.press("apply", "value", "https://bank.example/login", "target", "direct", "type", "domain").
		want(t, 422, "“https://bank.example/login” is not a domain. Enter bank.example.", "first.example.com").not(t, "Applied.")
	f := p.form()
	if f.Get("value") != "https://bank.example/login" || f.Get("target") != "direct" || f.Get("type") != "domain" {
		t.Errorf("not kept: %v", f)
	}
	if !strings.Contains(p.body, `aria-invalid="true" aria-describedby="wrong"`) {
		t.Error("the field is not marked")
	}
	if got := r.rules(id); got != "0 []" {
		t.Error(got)
	}
	b.press("cancel").want(t, 200, "first.example.com").not(t, "bank.example")
	// one that only the daemon can refuse, here because it is the router's own address
	b.press("add")
	b.press("done", "type", "ip_cidr", "value", "203.0.113.200").want(t, 200, "203.0.113.200/32")
	b.press("apply").want(t, 422, "203.0.113.200/32 covers an address of the router.")
	if got := b.last.form().Get("value"); got != "203.0.113.200/32" {
		t.Errorf("the refused rule is not open: %q", got)
	}
	if got := r.rules(id); got != "0 []" {
		t.Error(got)
	}
}

func TestEditedElsewhere(t *testing.T) {
	r := newRig(t)
	id := r.add("alex", "Alex")
	one, two := r.browser(), r.browser()
	one.signIn("alex")
	two.signIn("alex")
	one.press("add")
	one.press("done", "value", "mine.example.com")
	two.press("add")
	two.press("apply", "value", "theirs.example.com").want(t, 200, "Applied.")

	one.press("apply").want(t, 409, "Your rules changed in another window.", "Your edit is not saved.", "Newer rules", "theirs.example.com", "Your edit", "mine.example.com").not(t, "Applied.")
	if got := r.rules(id); got != "1 [{domain_suffix theirs.example.com proxy}]" {
		t.Errorf("the newer rules were overwritten: %s", got)
	}
	// both stay in view while going on, and then mine can be applied knowingly
	one.press("add").want(t, 200, "Newer rules", "theirs.example.com", "mine.example.com")
	one.press("cancel")
	one.press("apply").want(t, 200, "Applied.", "mine.example.com")
	if got := r.rules(id); got != "2 [{domain_suffix mine.example.com proxy}]" {
		t.Error(got)
	}
	// undo in a window that is behind
	two.press("undo").want(t, 409, "Nothing was undone.", "mine.example.com")
	if got := r.rules(id); got != "2 [{domain_suffix mine.example.com proxy}]" {
		t.Error(got)
	}
	// the same change in both windows is no conflict
	two.get("/")
	one.press("remove-0")
	two.press("remove-0")
	one.press("apply").want(t, 200, "Applied.")
	two.press("apply").want(t, 200, "Applied.")
}

func TestApplyFails(t *testing.T) {
	r := newRig(t)
	id := r.add("alex", "Alex")
	b := r.browser()
	b.signIn("alex")
	b.press("add")
	r.failApply(1)
	b.press("apply", "value", "a.example.com").want(t, 502, "Not applied.", "Your previous rules are still working.", "a.example.com").not(t, "Applied.")
	if got := r.rules(id); got != "0 []" {
		t.Error(got)
	}
	b.press("apply").want(t, 200, "Applied.") // "Try again"

	r.failApply(1)
	b.press("undo").want(t, 502, "Not undone.", "a.example.com")
	b.get("/")
	b.press("remove-0")
	r.failApply(2) // the old rules do not come back either
	b.press("apply").want(t, 500, "Not applied.", "your network is blocked").not(t, "still working")
}

// The daemon goes away in the middle: nothing is claimed and nothing typed is lost.
func TestNoAnswer(t *testing.T) {
	r := newRig(t)
	r.add("alex", "Alex")
	b := r.browser()
	b.signIn("alex")
	b.press("add")
	b.press("done", "value", "a.example.com")
	kept := b.last
	r.router.Before = func(_ context.Context, call string, _ int) error {
		if call == "Rules.Apply" {
			go r.sock.Close()
			time.Sleep(100 * time.Millisecond)
		}
		return nil
	}
	b.press("apply").want(t, 502, "The router did not confirm this.", "a.example.com").not(t, "Applied.", "still working")
	b.press("apply").want(t, 503, "The router did not answer.", "Your changes are still on this page.")
	if got, want := b.last.form()["rule"], kept.form()["rule"]; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("kept %v of %v", got, want)
	}
	b.get("/").want(t, 503, "Office Network is not available")
	b.post("/signout", nil).want(t, 503, "You are still signed in")
	if b.cookie(sessionCookie) == "" {
		t.Error("signed out, but the session was not ended")
	}
}

func TestSessionEndsWhileEditing(t *testing.T) {
	r := newRig(t)
	id := r.add("alex", "Alex")
	b := r.browser()
	b.signIn("alex")
	b.press("add")
	b.press("done", "value", "a.example.com")
	b.press("add")
	r.engine.Sessions.EndAll(id)
	p := b.press("apply", "value", "half typed, wrong").want(t, 401, "You are signed out", "Your changes are still on this page.")
	tab := r.browser()
	tab.c = b.c // another tab of the same browser
	tab.signIn("alex").want(t, 200, "Alex")
	b.last = p
	p = b.press("continue").want(t, 422, "You signed in again after this page was opened.", "a.example.com", "“half typed, wrong” is not a domain")
	if p.form().Get("value") != "half typed, wrong" {
		t.Error("what was typed is gone")
	}
	if got := r.rules(id); got != "0 []" {
		t.Errorf("coming back applied something: %s", got)
	}
}

func TestStates(t *testing.T) {
	r := newRig(t)
	id := r.add("alex", "Alex")
	b := r.browser()
	b.signIn("alex")
	b.press("add")
	b.press("apply", "value", "a.example.com")
	b.press("add")
	typed := b.last
	r.do(id, "stop")
	p := b.get("/").want(t, 200, "Your internet is turned off.", "a.example.com")
	if strings.Contains(p.body, `name="do"`) {
		t.Error("the page offers changes that are not possible")
	}
	b.last = typed
	b.press("apply", "value", "b.example.com").want(t, 409, "Not applied. Your network is not running, so rules cannot be changed.", "b.example.com")
	r.do(id, "start")
	r.router.Before = func(_ context.Context, call string, _ int) error {
		if call == "Instances.Healthy" {
			return &backend.Error{Message: "no"}
		}
		return nil
	}
	b.get("/").want(t, 200, "Your network is not working right now.", "a.example.com")
}

func TestLimits(t *testing.T) {
	r := newRig(t)
	r.add("alex", "Alex")
	b := r.browser()
	b.signIn("alex")
	b.post("/rules", url.Values{"rev": {"0"}, "host": {strings.Repeat("x", maxForm)}}).want(t, 400, "Nothing was changed.")
	many := url.Values{"who": {whose(b.cookie(sessionCookie))}, "rev": {"0"}, "do": {"apply"}}
	for i := range rules.MaxPersonal + 1 {
		many.Add("rule", fmt.Sprintf("domain n%d.example.com direct", i))
	}
	b.post("/rules", many).want(t, 400)
	many["rule"] = many["rule"][1:]
	b.post("/rules", many).want(t, 200, "Applied.")
	b.press("add")
	b.press("done", "value", "one.more.example.com").want(t, 422, "You can have up to 200 rules.")

	// requests that hang fill only their own network's places
	release := make(chan struct{})
	r.router.Before = func(_ context.Context, call string, _ int) error {
		if call == "Instances.Healthy" {
			<-release
		}
		return nil
	}
	var wg sync.WaitGroup
	codes := make(chan int, 20)
	for range 20 {
		wg.Go(func() {
			req, _ := http.NewRequest("GET", origin+"/", nil)
			resp, err := b.c.Do(req)
			if err == nil {
				resp.Body.Close()
				codes <- resp.StatusCode
			}
		})
	}
	for range 20 - atOncePerNet {
		if c := <-codes; c != 429 {
			t.Errorf("got %d, want 429", c)
		}
	}
	full := url.Values{"rev": {"1"}, "edit": {"1"}, "value": {"half typed"}, "rule": {"domain kept.example.com direct"}, "do": {"apply"}}
	kept := b.post("/rules", full).want(t, 429, "Your changes are still on this page.").form()
	if kept.Get("value") != "half typed" || kept.Get("rule") != "domain kept.example.com direct" {
		t.Errorf("not kept: %v", kept)
	}
	close(release)
	wg.Wait()

	last := 0
	b.c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	for range signInsPerMinute + 1 {
		last = b.get("/signin", "Sec-Fetch-Site", "same-origin").status
	}
	if last != 429 {
		t.Errorf("sign-in attempts are not limited: %d", last)
	}
	b.get("/").want(t, 200, "Alex") // who is signed in goes on
}

func TestConnectionsAreLimited(t *testing.T) {
	r := newRig(t)
	r.add("alex", "Alex")
	var open []net.Conn
	for range connsPerNet {
		c, err := net.Dial("tcp", r.addr)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		open = append(open, c)
	}
	c, err := net.Dial("tcp", r.addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := c.Read(make([]byte, 1)); err != io.EOF && !strings.Contains(fmt.Sprint(err), "reset") {
		t.Errorf("one more is not closed: %v", err)
	}
	for _, c := range open {
		c.Close()
	}
	r.until(func() bool {
		req, _ := http.NewRequest("GET", origin+"/", nil)
		resp, err := r.browser().c.Do(req)
		if err == nil {
			resp.Body.Close()
		}
		return err == nil
	})
}

func TestPlainHTTPOnlyRedirects(t *testing.T) {
	r := newRig(t)
	for _, method := range []string{"GET", "POST"} {
		c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		req, _ := http.NewRequest(method, "http://"+r.plain+"/callback?code=secret", nil)
		req.Host = "evil.example.org"
		resp, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if method == "GET" && (resp.StatusCode != 301 || resp.Header.Get("Location") != origin+"/") || method == "POST" && resp.StatusCode != 403 {
			t.Errorf("%s: %d %s", method, resp.StatusCode, resp.Header.Get("Location"))
		}
	}
}

// Alex's page stays open while Blake signs in with the same browser.
func TestPageOfAnotherSignIn(t *testing.T) {
	r := newRig(t)
	r.add("alex", "Alex")
	blake := r.add("blake", "Blake")
	b := r.browser()
	b.signIn("alex")
	b.press("add")
	b.press("done", "value", "alex.example.com")
	old := b.last
	b.signIn("blake").want(t, 200, "Blake")
	b.last = old
	p := b.press("apply").want(t, 409, "Blake", "You signed in again after this page was opened.", "Newer rules", "alex.example.com").not(t, "Applied.")
	if got := r.rules(blake); got != "0 []" {
		t.Errorf("Alex's page changed Blake's rules: %s", got)
	}
	if strings.Contains(p.body, b.cookie(sessionCookie)) {
		t.Error("the page tells the session")
	}
	b.press("apply").want(t, 200, "Applied.", "alex.example.com") // seen, and wanted
	old.body = strings.ReplaceAll(old.body, `value="0"`, `value="1"`)
	b.post("/rules", old.form("do", "undo")).want(t, 409, "Nothing was undone.")
}

// A change that hangs keeps its place when the browser goes away, so nobody can use up the
// daemon's connections by asking and leaving.
func TestLeavingFreesNoPlace(t *testing.T) {
	r := newRig(t)
	r.add("alex", "Alex")
	b := r.browser()
	b.signIn("alex")
	release := make(chan struct{})
	r.router.Around = func(ctx context.Context, call string, _ int, land func(context.Context) error) error {
		if call == "Rules.Apply" {
			<-release
		}
		return land(ctx)
	}
	form := url.Values{"who": {whose(b.cookie(sessionCookie))}, "rev": {"0"}, "rule": {"domain a.example.com direct"}, "do": {"apply"}}
	for range changesPerNet {
		ctx, leave := context.WithTimeout(context.Background(), 300*time.Millisecond)
		req, _ := http.NewRequestWithContext(ctx, "POST", origin+"/rules", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Origin", origin)
		if resp, err := b.c.Do(req); err == nil {
			t.Errorf("it was answered: %d", resp.StatusCode)
		}
		leave()
	}
	began := time.Now()
	b.post("/rules", form).want(t, 409, "Another change is still running.", "a.example.com")
	if time.Since(began) > time.Second {
		t.Error("the third one waits in the daemon")
	}
	close(release)
	r.until(func() bool { return strings.HasPrefix(r.rules(r.idOf("Alex")), "1 ") }) // it was not cut off
}

func (r *rig) idOf(name string) string {
	for id, e := range r.st.Get().Engineers {
		if e.Name == name {
			return id
		}
	}
	return ""
}

func TestStoppedWhileApplying(t *testing.T) {
	r := newRig(t)
	r.add("alex", "Alex")
	b := r.browser()
	b.signIn("alex")
	b.press("add")
	r.failApply(1)
	before := r.router.Before
	failed := false
	r.router.Before = func(ctx context.Context, call string, n int) error {
		err := before(ctx, call, n)
		if failed && call == "Instances.Healthy" {
			return &backend.Error{Message: "no"}
		}
		failed = failed || err != nil
		return err
	}
	b.press("apply", "value", "a.example.com").want(t, 502, "Not applied. Your network is not working right now.", "a.example.com").not(t, "still working")
}

// Requests that another page makes this browser send, and that cannot become a sign-in, do not
// use up the sign-ins of this network.
func TestOthersCannotUseUpTheSignIns(t *testing.T) {
	r := newRig(t)
	r.add("alex", "Alex")
	b := r.browser()
	stay := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	b.c.CheckRedirect = stay
	hostile := [][]string{{"Sec-Fetch-Site", "cross-site"}, {"Sec-Fetch-Site", "same-site"},
		{"Referer", "https://evil.example.org/"}, {}} // and browsers too old for Sec-Fetch-Site
	for i := range signInsPerMinute + 1 {
		for _, h := range hostile[:min(len(hostile), 2+i/signInsPerMinute*2)] {
			if p := b.get("/signin", h...); p.status != 303 || p.header.Get("Location") != "/" || p.header.Get("Set-Cookie") != "" {
				t.Fatalf("/signin with %v: %d %v", h, p.status, p.header)
			}
		}
		for _, q := range []string{"", "?state=x&code=x", "?state=x&error=x"} {
			b.get("/callback"+q, "Sec-Fetch-Site", "cross-site").want(t, 400, "Sign-in did not finish")
		}
	}
	// a browser too old for Sec-Fetch-Site, from our own page
	to := b.get("/signin", "Referer", origin+"/").header.Get("Location")
	resp, err := b.c.Get(to)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	query := strings.TrimPrefix(resp.Header.Get("Location"), origin)
	secret := signInCookie + "=" + b.cookie(signInCookie)
	b.c.CheckRedirect = nil
	b.get(query, "Sec-Fetch-Site", "cross-site").want(t, 200, "Alex") // as it comes back from Keycloak

	// with a state of their own someone can ask the sign-in service, and that is counted
	c := r.browser()
	u, _ := url.Parse(query)
	last, before := 0, len(r.idp.posts)
	for range signInsPerMinute {
		last = c.get("/callback?code=wrong&state="+url.QueryEscape(u.Query().Get("state")), "Cookie", secret).status
	}
	if asked := len(r.idp.posts) - before; last != 429 || asked != signInsPerMinute-2 {
		t.Errorf("status %d after %d questions to the sign-in service", last, asked)
	}
}

// A slow daemon uses up the time of a request, never the time to send the page.
func TestThePageIsSentInTime(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "s")
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	failed := false
	daemon := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hang := failed
		failed = failed || r.Method == "PUT"
		mu.Unlock()
		switch {
		case r.Method == "PUT":
			w.WriteHeader(502)
			fmt.Fprint(w, `{"error":{"code":"apply_failed_restored","message":"no"}}`)
		case hang: // the second look
			<-r.Context().Done()
		case r.URL.Path == "/v1/me":
			fmt.Fprint(w, `{"name":"Alex","state":"online"}`)
		default:
			fmt.Fprint(w, `{"rev":0}`)
		}
	})}
	go func() { _ = daemon.Serve(l) }()
	defer daemon.Close()

	s := newServer(Settings{Origin: origin}, socket, slog.New(slog.DiscardHandler), time.Now)
	if web := s.web(nil, nil); web.WriteTimeout < s.answerIn+10*time.Second {
		t.Errorf("a request may take %v and its answer must be out after %v", s.answerIn, web.WriteTimeout)
	}
	s.answerIn = 500 * time.Millisecond
	form := url.Values{"who": {whose("s")}, "rev": {"0"}, "rule": {"domain kept.example.com direct"}, "do": {"apply"}}
	req := httptest.NewRequest("POST", origin+"/rules", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", origin)
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: "s"})
	w := httptest.NewRecorder()
	done := make(chan struct{})
	go func() { s.handler().ServeHTTP(w, req); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("no page after 5 s, and the time for it was 0.5 s")
	}
	p := &page{status: w.Code, body: w.Body.String()}
	p.want(t, 503, "Your changes are still on this page.")
	if got := p.form().Get("rule"); got != "domain kept.example.com direct" {
		t.Errorf("kept %q", got)
	}
}
