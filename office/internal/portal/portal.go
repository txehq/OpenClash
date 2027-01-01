// Package portal is the website where an engineer sees their exit address and edits their own
// rules. It keeps nothing: the session is a handle of the daemon in a cookie, and unfinished
// work is in the page. Who the person is and what they may do, the daemon decides at each call.
//
// The pages need no JavaScript, and the Content-Security-Policy allows none.
package portal

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"html/template"
	stdlog "log"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/txehq/OpenClash/office/internal/rules"
)

//go:embed page.html style.css icon.svg
var files embed.FS

const (
	maxForm = 256 << 10 // 200 rules are at most 60 KB

	// The slowest request looks (two questions to the daemon), applies and looks again. All of it
	// ends by this, whatever the daemon does, and sending the page has its own time after it.
	answerIn = applyFor + 4*readFor
	sendFor  = 20 * time.Second

	// __Host-: only over HTTPS, only for this host, and no other name can set it
	sessionCookie = "__Host-office"
	signInCookie  = "__Host-office-signin"
	noteCookie    = "__Host-office-note"
)

type server struct {
	set      Settings
	host     string
	daemon   *daemon
	provider *provider
	log      *slog.Logger
	now      func() time.Time
	signIns  attempts
	busy     places
	changes  places
	pages    *template.Template
	answerIn time.Duration // what a request may take, without sending the page
	static   map[string][]byte
}

func newServer(set Settings, socket string, log *slog.Logger, now func() time.Time) *server {
	s := &server{set: set, host: strings.TrimPrefix(set.Origin, "https://"), daemon: newDaemon(socket),
		provider: newProvider(set), log: log, now: now, signIns: attempts{now: now}, busy: places{perNet: atOncePerNet}, changes: places{perNet: changesPerNet},
		static: map[string][]byte{}, answerIn: answerIn}
	version := sha256.New()
	for _, f := range []string{"style.css", "icon.svg"} {
		b, err := files.ReadFile(f)
		if err != nil {
			panic(err)
		}
		version.Write(b)
		s.static["/"+f] = b
	}
	v := hex.EncodeToString(version.Sum(nil)[:6])
	s.pages = template.Must(template.New("").Funcs(template.FuncMap{
		"version": func() string { return v }, "packed": packed, "ago": s.ago,
		"match": func(t string) string { return matches[t] }, "goes": func(t string) string { return targets[t] },
	}).ParseFS(files, "page.html"))
	return s
}

var (
	matches = map[string]string{rules.Domain: "Exact domain", rules.DomainSuffix: "Domain and subdomains", rules.IPCIDR: "IP range"}
	targets = map[string]string{rules.Proxy: "Proxy", rules.Direct: "Direct"}
)

func (s *server) ago(t time.Time) string {
	n, unit := int(s.now().Sub(t).Minutes()), "minute"
	switch {
	case n < 1:
		return "just now"
	case n >= 48*60:
		n, unit = n/(24*60), "day"
	case n >= 60:
		n, unit = n/60, "hour"
	}
	if n != 1 {
		unit += "s"
	}
	return fmt.Sprintf("%d %s ago", n, unit)
}

func (s *server) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.home)
	mux.HandleFunc("POST /rules", s.edit)
	mux.HandleFunc("GET /rules", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/", http.StatusSeeOther) })
	mux.HandleFunc("GET /signin", s.signIn)
	mux.HandleFunc("GET /callback", s.callback)
	mux.HandleFunc("POST /signout", s.signOut)
	for name := range s.static {
		mux.HandleFunc("GET "+name, s.file)
	}
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		s.message(w, http.StatusNotFound, message{Heading: "There is no such page", Links: []link{{"Office Network", "/"}}})
	})
	return s.guard(mux)
}

// guard is in front of everything.
func (s *server) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; style-src 'self'; img-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
		h.Set("X-Frame-Options", "DENY")
		h.Set("X-Content-Type-Options", "nosniff")
		// not no-referrer: with that browsers send "Origin: null" with our own forms
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		h.Set("Strict-Transport-Security", "max-age=31536000")
		h.Set("Cache-Control", "no-store")
		// another name for this address is not us (DNS rebinding)
		if strings.TrimSuffix(strings.ToLower(r.Host), ":443") != s.host {
			http.Error(w, "Open "+s.set.Origin, http.StatusMisdirectedRequest)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			// every browser of today sends Origin with a form; without it the answer is no
			if site := r.Header.Get("Sec-Fetch-Site"); r.Header.Get("Origin") != s.set.Origin || site != "" && site != "same-origin" {
				s.message(w, http.StatusForbidden, message{Heading: "This did not come from our own page",
					Text: "Nothing was changed.", Links: []link{{"Open Office Network", "/"}}})
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, maxForm)
		}
		ctx, cancel := context.WithTimeout(r.Context(), s.answerIn)
		defer cancel()
		r = r.WithContext(ctx)
		free := s.busy.take(network(r.RemoteAddr))
		if free == nil {
			if r.Method == http.MethodPost && r.URL.Path == "/rules" && r.ParseForm() == nil {
				if d, err := read(r.PostForm); err == nil { // their work goes back to them
					w.Header().Set("Retry-After", "60")
					s.message(w, http.StatusTooManyRequests, message{Heading: "Too many requests at once",
						Text: "Nothing was changed. Your changes are still on this page. Wait a minute, then try again.", Keep: &d, GoOn: "Try again"})
					return
				}
			}
			s.tooMany(w, "Too many requests at once")
			return
		}
		defer free()
		next.ServeHTTP(w, r)
	})
}

func (s *server) tooMany(w http.ResponseWriter, heading string) {
	w.Header().Set("Retry-After", "60")
	s.message(w, http.StatusTooManyRequests, message{Heading: heading, Text: "Wait a minute, then try again.", Links: []link{{"Office Network", "/"}}})
}

func (s *server) file(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable") // the address has the version
	http.ServeContent(w, r, r.URL.Path, time.Time{}, bytes.NewReader(s.static[r.URL.Path]))
}

// --- pages

type link struct{ Text, Href string }

// message is a page with one thing to say. With Keep it also carries the person's unfinished
// work, and a button to go on with it.
type message struct {
	Heading, Text string
	Links         []link
	More          string // below the links
	NewTab        bool   // the links open beside this page, which holds the work
	Keep          *draft
	GoOn          string // the button's text
}

func (s *server) render(w http.ResponseWriter, status int, name string, data any) {
	var b bytes.Buffer
	if err := s.pages.ExecuteTemplate(&b, name, data); err != nil {
		s.log.Error("a page could not be made", "page", name, "error", err.Error())
		http.Error(w, "Something went wrong.", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(b.Bytes())
}

func (s *server) message(w http.ResponseWriter, status int, m message) {
	s.render(w, status, "message", m)
}

// welcome leads to the sign-in. Someone whose internet is stopped gets their browser's error page
// there, where nothing of ours can appear, so this page says it beforehand.
func (s *server) welcome(w http.ResponseWriter, text string) {
	s.message(w, http.StatusOK, message{Heading: "Office Network", Text: text, Links: []link{{"Sign in", "/signin"}},
		More: "Sign-in page does not open? Your office internet may be stopped. Ask an office network administrator."})
}

// stop answers an error that leaves no rules page to show. keep is the person's unfinished work.
func (s *server) stop(w http.ResponseWriter, err error, keep *draft) {
	const ask = "Ask an office network administrator"
	switch code(err) {
	case "session_expired":
		clearCookie(w, sessionCookie)
		if keep != nil {
			s.message(w, http.StatusUnauthorized, message{Heading: "You are signed out", Keep: keep, GoOn: "Continue", NewTab: true,
				Text: "Your changes are still on this page. Sign in in a new tab, then come back here and continue.", Links: []link{{"Sign in", "/signin"}}})
			return
		}
		s.welcome(w, "You are signed out. Sign in again to change your rules.")
	case "no_profile":
		clearCookie(w, sessionCookie)
		s.message(w, http.StatusForbidden, message{Heading: "You don’t have an office network profile", Text: ask + " to add you.",
			Links: []link{{"Use another account", "/signin?account=other"}}})
	case "suspended":
		clearCookie(w, sessionCookie)
		s.message(w, http.StatusForbidden, message{Heading: "Your office network access is suspended", Text: ask + "."})
	default:
		s.log.Error("the daemon gave no answer to use", "error", err.Error())
		m := message{Heading: "Office Network is not available", Text: "The router did not answer. Try again in a moment.", Links: []link{{"Try again", "/"}}}
		if keep != nil {
			m.Text, m.Links, m.Keep, m.GoOn = "The router did not answer. Your changes are still on this page. Try again in a moment.", nil, keep, "Try again"
		}
		s.message(w, http.StatusServiceUnavailable, m)
	}
}

// notice is a message above the rules.
type notice struct {
	Kind         string // ok, warn or bad
	Strong, Text string
	Retry        string // value of a "Try again" button
}

type view struct {
	Me     me
	Book   ruleBook
	Draft  draft
	Online bool
	Edits  bool // the page shows the editor
	Notice *notice
	Wrong  string // what is wrong with the open rule
	Check  *checkView
	Focus  string // what the keyboard is on when the page opens
}

type checkView struct{ Wrong, Goes, Why string }

// Changed says that the page holds rules that are not in use.
func (v *view) Changed() bool { return !same(v.Draft.Rules, v.Book.Personal) }

// NoEffect says why rule i is never used.
func (v *view) NoEffect(i int) string { return noEffect(v.Book.Company, v.Draft.Rules, i) }

// At puts the keyboard on one element, so that someone without a mouse goes on where they were.
func (v *view) At(what ...any) template.HTMLAttr {
	if fmt.Sprint(what...) == v.Focus {
		return "autofocus"
	}
	return ""
}

// History is the newest version first.
func (v *view) History() []version {
	out := make([]version, 0, len(v.Book.History))
	for i := len(v.Book.History) - 1; i >= 0; i-- {
		out = append(out, v.Book.History[i])
	}
	return out
}

// Down says that rule i can move down.
func (v *view) Down(i int) bool { return i < len(v.Draft.Rules)-1 }

// Adding says that a new rule is open.
func (v *view) Adding() bool { return v.Draft.Edit == len(v.Draft.Rules) }

func (v *view) state() *notice {
	switch v.Me.State {
	case "online":
		return nil
	case "stopped":
		return &notice{Kind: "warn", Strong: "Your internet is turned off.", Text: "An office network administrator can turn it on again. You can change rules after that."}
	case "setup_incomplete":
		return &notice{Kind: "warn", Strong: "Your network is still being set up.", Text: "You can change rules when it is ready."}
	}
	return &notice{Kind: "bad", Strong: "Your network is not working right now.", Text: "The router keeps trying to bring it back. You can change rules after that."}
}

func (s *server) show(w http.ResponseWriter, status int, v *view) {
	v.Online = v.Me.State == "online"
	if v.Notice == nil {
		v.Notice = v.state()
	}
	if v.Notice != nil && v.Focus == "" {
		v.Focus = "notice"
	}
	s.render(w, status, "rules", v)
}

// --- cookies

func setCookie(w http.ResponseWriter, name, value string, until time.Duration) {
	// Lax, not Strict: the browser comes back from the sign-in service and from links on other
	// pages. Every change is a POST, which Lax keeps back from other sites, and guard checks it.
	http.SetCookie(w, &http.Cookie{Name: name, Value: value, Path: "/", MaxAge: max(1, int(until.Seconds())),
		Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode})
}

func clearCookie(w http.ResponseWriter, name string) {
	http.SetCookie(w, &http.Cookie{Name: name, Path: "/", MaxAge: -1, Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode})
}

// cookie returns "" when it is missing, sent twice or longer than any of ours.
func cookie(r *http.Request, name string) string {
	c := r.CookiesNamed(name)
	if len(c) != 1 || len(c[0].Value) > 128 {
		return ""
	}
	return c[0].Value
}

// --- sign-in

// maySignIn counts an attempt. It comes after every check that costs nothing, so that a page of
// someone else cannot make a browser use up the attempts of its network.
func (s *server) maySignIn(w http.ResponseWriter, r *http.Request) bool {
	if s.signIns.allow(network(r.RemoteAddr)) {
		return true
	}
	s.tooMany(w, "Too many sign-in attempts")
	return false
}

// ours says that our own page or the person leads here, not another site. Browsers before 2023 may
// not send Sec-Fetch-Site; with them it must be a link of ours, which sends the Referer.
func (s *server) ours(r *http.Request) bool {
	switch r.Header.Get("Sec-Fetch-Site") {
	case "same-origin", "none":
		return true
	case "":
		return strings.HasPrefix(r.Referer(), s.set.Origin+"/")
	}
	return false
}

func (s *server) signInDown(w http.ResponseWriter, err error) {
	s.log.Error("the sign-in service cannot be used", "error", err.Error())
	s.message(w, http.StatusServiceUnavailable, message{Heading: "Sign-in is unavailable",
		Text: "Your rules stay as they are. You can change them when sign-in is back.",
		More: "No internet either? It may be stopped. Ask an office network administrator.", Links: []link{{"Try again", "/signin"}}})
}

func (s *server) signInFailed(w http.ResponseWriter) {
	s.message(w, http.StatusBadRequest, message{Heading: "Sign-in did not finish", Text: "It took too long, or it was started in another window.",
		Links: []link{{"Sign in", "/signin"}}})
}

func (s *server) signIn(w http.ResponseWriter, r *http.Request) {
	// another site cannot start a sign-in, only open the first page
	if !s.ours(r) {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	if !s.maySignIn(w, r) {
		return
	}
	e, err := s.provider.find(r.Context())
	if err != nil {
		s.signInDown(w, err)
		return
	}
	a := newAttempt()
	setCookie(w, signInCookie, string(a), signInFor)
	http.Redirect(w, r, s.provider.authURL(e, a, r.URL.Query().Get("account") == "other"), http.StatusSeeOther)
}

func (s *server) callback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	a := attempt(cookie(r, signInCookie))
	if !a.owns(q.Get("state")) || q.Has("iss") && q.Get("iss") != s.set.Issuer {
		s.signInFailed(w)
		return
	}
	if q.Get("error") != "" || q.Get("code") == "" {
		clearCookie(w, signInCookie)
		s.signInFailed(w)
		return
	}
	if !s.maySignIn(w, r) { // the cookie stays: reloading the page in a minute goes on
		return
	}
	clearCookie(w, signInCookie) // one try
	token, err := s.provider.exchange(r.Context(), q.Get("code"), a)
	if errors.Is(err, errRefused) {
		s.signInFailed(w)
		return
	} else if err != nil {
		s.signInDown(w, err)
		return
	}
	session, expires, err := s.daemon.signIn(r.Context(), token, a.nonce())
	switch code(err) {
	case "invalid_token":
		s.signInFailed(w)
		return
	case "too_many_sign_ins":
		s.message(w, http.StatusTooManyRequests, message{Heading: "Too many sign-ins with this account", Text: "Your rules stay as they are. Try again in an hour."})
		return
	case "sign_in_unavailable":
		s.signInDown(w, err)
		return
	}
	if err != nil {
		s.stop(w, err, nil)
		return
	}
	if old := cookie(r, sessionCookie); old != "" {
		_ = s.daemon.signOut(r.Context(), old)
	}
	setCookie(w, sessionCookie, session, expires.Sub(s.now()))
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *server) signOut(w http.ResponseWriter, r *http.Request) {
	if session := cookie(r, sessionCookie); session != "" {
		if err := s.daemon.signOut(r.Context(), session); err != nil {
			// the cookie stays: the session is not ended, and the person can try again
			s.log.Error("a session could not be ended", "error", err.Error())
			s.message(w, http.StatusServiceUnavailable, message{Heading: "You are still signed in", Text: "The router did not answer. Go back and try again in a moment.",
				Links: []link{{"Back", "/"}}})
			return
		}
	}
	clearCookie(w, sessionCookie)
	setCookie(w, noteCookie, "signed-out", time.Minute)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// --- rules

func (s *server) home(w http.ResponseWriter, r *http.Request) {
	note := cookie(r, noteCookie)
	if note != "" {
		clearCookie(w, noteCookie)
	}
	session := cookie(r, sessionCookie)
	if session == "" {
		if note == "signed-out" {
			s.welcome(w, "You are signed out here. This browser may still be signed in to your company account.")
		} else {
			s.welcome(w, "Change how sites are routed on your office connection.")
		}
		return
	}
	v := &view{}
	var err error
	if v.Me, v.Book, err = s.daemon.look(r.Context(), session); err != nil {
		s.stop(w, err, nil)
		return
	}
	v.Draft = fresh(session, v.Book)
	v.Edits = v.Me.State == "online"
	// the note names a version, and counts only while the daemon says that it is the one in use
	if what, rev, _ := strings.Cut(note, "-"); v.Edits && rev == strconv.Itoa(v.Book.Rev) {
		const fresh = "New connections use these rules. A page that is already open may need a refresh."
		switch what {
		case "applied":
			v.Notice = &notice{Kind: "ok", Strong: "Applied.", Text: fresh}
		case "undone":
			v.Notice = &notice{Kind: "ok", Strong: "Last change undone.", Text: fresh}
		}
	}
	s.show(w, http.StatusOK, v)
}

// edit is every button of the rules page. Each answer is the page again with the person's
// work in it; only "apply" and "undo" change anything.
func (s *server) edit(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.badForm(w)
		return
	}
	d, err := read(r.PostForm)
	if err != nil {
		s.badForm(w)
		return
	}
	do, at, _ := strings.Cut(r.PostForm.Get("do"), "-")
	if do == "discard" {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	session := cookie(r, sessionCookie)
	v := &view{Draft: d, Edits: true}
	if v.Me, v.Book, err = s.daemon.look(r.Context(), session); err != nil {
		s.stop(w, err, &d)
		return
	}
	dr := &v.Draft
	stale := dr.Rev != v.Book.Rev
	if who := whose(session); dr.Who != who {
		// a page from an earlier sign-in, perhaps another person's: they must see it first
		stale, dr.Who = true, who
		dr.Other = true
		v.Notice = &notice{Kind: "warn", Strong: "You signed in again after this page was opened.", Text: "Your edit is not saved. Check that it is yours, and compare the two versions below."}
	}
	v.changedElsewhere()

	if do == "undo" {
		if stale { // the button is there only when the page holds no work
			v.Draft = fresh(session, v.Book)
			v.Notice = &notice{Kind: "warn", Strong: "Nothing was undone.", Text: "This page was out of date. These are your rules now."}
			s.show(w, http.StatusConflict, v)
			return
		}
		b, err := s.change(r, func(ctx context.Context) (ruleBook, error) { return s.daemon.undo(ctx, session, dr.Rev) })
		s.finish(w, r, session, v, "undone", b, err)
		return
	}
	if do == "cancel" {
		v.Focus = fmt.Sprint("edit ", dr.Edit)
		if dr.Edit == len(dr.Rules) {
			v.Focus = "add"
		}
		dr.Edit = -1
		s.show(w, http.StatusOK, v)
		return
	}

	n, err := strconv.Atoi(at)
	if inList := err == nil && n >= 0 && n < len(dr.Rules); !inList && (do == "edit" || do == "remove" || do == "up" || do == "down") {
		s.badForm(w)
		return
	}
	if do == "check" || do == "enter" && strings.TrimSpace(dr.Host) != "" {
		if err := s.check(r, session, v); err != nil {
			s.stop(w, err, dr)
			return
		}
		v.Focus = "host"
	}
	was := dr.Edit
	if do != "check" {
		v.Wrong = dr.fold(do != "done" && do != "enter")
	}
	if v.Wrong != "" {
		v.Focus = "value"
		s.show(w, http.StatusUnprocessableEntity, v)
		return
	}
	switch do {
	case "done", "enter":
		if was >= 0 {
			v.Focus = fmt.Sprint("edit ", was)
		}
	case "add":
		dr.Edit, dr.Typed = len(dr.Rules), rules.Rule{Type: rules.DomainSuffix, Target: rules.Proxy}
		v.Focus = "value"
	case "edit":
		dr.open(n)
		v.Focus = "value"
	case "remove":
		dr.Rules = append(dr.Rules[:n:n], dr.Rules[n+1:]...)
		v.Focus = "add"
		if n < len(dr.Rules) {
			v.Focus = fmt.Sprint("remove ", n)
		}
	case "up", "down":
		to := n - 1
		if do == "down" {
			to = n + 1
		}
		if to >= 0 && to < len(dr.Rules) {
			dr.Rules[n], dr.Rules[to] = dr.Rules[to], dr.Rules[n]
			n = to
		}
		v.Focus = fmt.Sprint(do, " ", n)
		if do == "up" && n == 0 { // that button is not there any more
			v.Focus = "down 0"
		} else if do == "down" && n == len(dr.Rules)-1 {
			v.Focus = fmt.Sprint("up ", n)
		}
	case "apply":
		if stale && dr.Other { // they have not seen the newer version yet
			s.show(w, http.StatusConflict, v)
			return
		}
		if !v.Changed() {
			s.done(w, r, "applied", v.Book.Rev)
			return
		}
		b, err := s.change(r, func(ctx context.Context) (ruleBook, error) { return s.daemon.apply(ctx, session, dr.Rev, dr.Rules) })
		s.finish(w, r, session, v, "applied", b, err)
		return
	}
	s.show(w, http.StatusOK, v)
}

// change asks the daemon for a change and waits for the answer even when the browser does not:
// the daemon goes on as well, and who leaves must not get a new place while it works.
func (s *server) change(r *http.Request, ask func(context.Context) (ruleBook, error)) (ruleBook, error) {
	free := s.changes.take(network(r.RemoteAddr))
	if free == nil {
		return ruleBook{}, &refusal{Status: http.StatusConflict, Code: "busy"}
	}
	defer free()
	ctx := context.WithoutCancel(r.Context())
	if end, ok := r.Context().Deadline(); ok { // that one stays
		var cancel func()
		ctx, cancel = context.WithDeadline(ctx, end)
		defer cancel()
	}
	return ask(ctx)
}

func fresh(session string, b ruleBook) draft {
	return draft{Who: whose(session), Rev: b.Rev, Rules: b.Personal, Edit: -1}
}

func (s *server) badForm(w http.ResponseWriter) {
	s.message(w, http.StatusBadRequest, message{Heading: "The page sent something we cannot read", Text: "Nothing was changed.", Links: []link{{"Open your rules", "/"}}})
}

// changedElsewhere compares the draft with the version in use. When another window or an
// administrator has changed the rules meanwhile, both are shown from then on, until the
// person applies one of them.
func (v *view) changedElsewhere() {
	d := &v.Draft
	if d.Rev != v.Book.Rev {
		d.Rev = v.Book.Rev
		d.Other = true
		v.Notice = &notice{Kind: "warn", Strong: "Your rules changed in another window.", Text: "Your edit is not saved. Compare the two versions below."}
	}
	if d.Edit < 0 && !v.Changed() { // both say the same
		d.Other, v.Notice = false, nil
	}
}

func (s *server) done(w http.ResponseWriter, r *http.Request, what string, rev int) {
	setCookie(w, noteCookie, fmt.Sprintf("%s-%d", what, rev), time.Minute)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// finish answers after the daemon was asked to apply or undo. Only its yes counts as done.
func (s *server) finish(w http.ResponseWriter, r *http.Request, session string, v *view, what string, b ruleBook, err error) {
	if err == nil {
		s.done(w, r, what, b.Rev)
		return
	}
	not := "Not applied."
	if what == "undone" {
		not = "Not undone."
	}
	status := http.StatusBadGateway
	n := &notice{Kind: "bad", Strong: not}
	var no *refusal
	if errors.As(err, &no) {
		status = no.Status
	} else {
		no = &refusal{}
		s.log.Error("the daemon did not confirm a change", "error", err.Error())
	}
	switch no.Code {
	case "session_expired", "suspended", "no_profile":
		s.stop(w, err, &v.Draft)
		return
	case "stale_rev", "instance_down", "apply_failed_restored":
		// what the page says about the person must be true after this, too
		m, book, err := s.daemon.look(r.Context(), session)
		if err != nil {
			s.stop(w, err, &v.Draft)
			return
		}
		v.Me, v.Book = m, book
		v.changedElsewhere()
		if no.Code == "stale_rev" {
			if v.Notice == nil {
				s.done(w, r, "applied", v.Book.Rev)
				return
			}
			s.show(w, status, v)
			return
		}
		if now := v.state(); now != nil && no.Code == "apply_failed_restored" {
			n.Text = now.Strong + " " + now.Text // something happened to their network since
		} else if v.Draft.Other && no.Code == "apply_failed_restored" {
			n.Text = "Your rules changed in another window meanwhile. Compare the two versions below."
		} else if no.Code == "apply_failed_restored" {
			n.Text, n.Retry = "Your previous rules are still working.", "apply"
			if what == "undone" {
				n.Text, n.Retry = "Your rules are as they were and still working.", "undo"
			}
		} else {
			n.Text = sentence(no.Message)
		}
	case "invalid_rule", "target_not_allowed":
		// "rules[3].value": open that rule, with the reason beside it
		var i int
		if _, e := fmt.Sscanf(no.Field, "rules[%d]", &i); e == nil && i >= 0 && i < len(v.Draft.Rules) && what == "applied" {
			v.Draft.open(i)
			v.Wrong, v.Focus = sentence(no.Message), "value"
			s.show(w, status, v)
			return
		}
		n.Text = sentence(no.Message)
	case "busy":
		n.Text, n.Retry = "Another change is still running. Try again in a moment.", map[string]string{"applied": "apply", "undone": "undo"}[what]
	case "nothing_to_undo":
		n.Text = "There is no earlier version."
	case "live_read_failed", "not_ready", "restarting", "bad_request":
		n.Text = "The router cannot change rules at the moment. Try again later."
	default:
		// no answer, or one that does not say how far it came
		n.Strong, n.Text = "The router did not confirm this.", "We don’t know if your rules changed. Wait a moment, then try again."
		n.Retry = "continue"
	}
	v.Notice = n
	s.show(w, status, v)
}

func sentence(s string) string {
	if s == "" {
		return ""
	}
	return strings.ToUpper(s[:1]) + strings.TrimSuffix(s[1:], ".") + "."
}

// check fills v.Check. An error is one that ends the page.
func (s *server) check(r *http.Request, session string, v *view) error {
	v.Check = &checkView{}
	host := siteOf(v.Draft.Host)
	if host == "" || len(host) > 253 {
		v.Check.Wrong = "Enter a site, such as example.com."
		return nil
	}
	c, err := s.daemon.check(r.Context(), session, host)
	switch code(err) {
	case "bad_request":
		v.Check.Wrong = fmt.Sprintf("“%s” is not a site. Enter one such as example.com.", short(v.Draft.Host))
		return nil
	case "session_expired", "suspended", "no_profile":
		return err
	}
	if err != nil {
		v.Check.Wrong = "The router could not check this. Try again in a moment."
		return nil
	}
	v.Check.Goes = targets[c.Target] // "" is blocked
	switch {
	case c.Layer == "company" && c.Rule != nil:
		v.Check.Why = "because of the company rule for " + c.Rule.Value
	case c.Layer == "personal" && c.Rule != nil:
		v.Check.Why = "because of your rule for " + c.Rule.Value
	default:
		v.Check.Why = "because of your profile. No rule on this page matches"
	}
	return nil
}

// --- serving

// Redirect answers plain HTTP: it leads to the first page and does nothing else.
func redirect(origin string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "Open "+origin, http.StatusForbidden)
			return
		}
		// not the path: nothing that was sent in the clear goes further
		http.Redirect(w, r, origin+"/", http.StatusMovedPermanently)
	})
}

func (s *server) web(cert func(*tls.ClientHelloInfo) (*tls.Certificate, error), quiet *stdlog.Logger) *http.Server {
	one := &http.Protocols{}
	one.SetHTTP1(true)
	return &http.Server{Handler: s.handler(), Protocols: one, ErrorLog: quiet, MaxHeaderBytes: 32 << 10,
		ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second, IdleTimeout: 60 * time.Second,
		WriteTimeout: s.answerIn + sendFor,
		TLSConfig:    &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: cert}}
}

// Serve runs the portal on listeners that are open already, until ctx ends.
func Serve(ctx context.Context, set Settings, socket string, secure, plain []net.Listener, log *slog.Logger) error {
	s := newServer(set, socket, log, time.Now)
	cert := &certificate{cert: set.Cert, key: set.Key, log: log, now: time.Now}
	_, _ = cert.get(nil) // so that the log says at the start what is wrong
	quiet := slog.NewLogLogger(log.Handler(), slog.LevelDebug)
	conns := &places{perNet: connsPerNet, inAll: connsInAll}
	web := s.web(cert.get, quiet)
	http80 := &http.Server{Handler: redirect(set.Origin), Protocols: web.Protocols, ErrorLog: quiet, MaxHeaderBytes: 8 << 10,
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 5 * time.Second, WriteTimeout: 5 * time.Second, IdleTimeout: 5 * time.Second}
	failed := make(chan error, len(secure)+len(plain))
	for _, l := range secure {
		go func() { failed <- web.ServeTLS(limited{l, conns}, "", "") }()
	}
	for _, l := range plain {
		go func() { failed <- http80.Serve(limited{l, conns}) }()
	}
	log.Info("ready", "url", set.Origin)
	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}
	end, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = http80.Shutdown(end)
	_ = web.Shutdown(end)
	return nil
}
