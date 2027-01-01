//go:build linux

package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/txehq/OpenClash/office/internal/backend"
	"github.com/txehq/OpenClash/office/internal/backend/fake"
	"github.com/txehq/OpenClash/office/internal/live"
	"github.com/txehq/OpenClash/office/internal/numbering"
	"github.com/txehq/OpenClash/office/internal/store"
)

func get(t *testing.T, sock, path string) (int, string) {
	t.Helper()
	c := http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", sock)
		}}}
	resp, err := c.Get("http://x" + path)
	if err != nil {
		return 0, err.Error()
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func start(t *testing.T, enabled string, parts backend.Set) (paths, func() error) {
	t.Helper()
	return startWith(t, enabled, "automatic", parts)
}

func startWith(t *testing.T, enabled, wifi string, parts backend.Set) (paths, func() error) {
	t.Helper()
	if os.Getuid() == 0 {
		t.Skip("as root the daemon needs the group ocportal; tests/vm covers that")
	}
	dir := t.TempDir()
	p := paths{filepath.Join(dir, "config"), filepath.Join(dir, "state"), filepath.Join(dir, "run")}
	if err := os.WriteFile(p.config, []byte("config office 'office'\n\toption enabled '"+enabled+"'\n\toption wifi_name 'Office-Eng'\n\toption wifi_passwords '"+wifi+"'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return p, again(t, p, enabled == "1", parts)
}

// again runs the daemon on what is there already.
func again(t *testing.T, p paths, answers bool, parts backend.Set) func() error {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- run(ctx, p, parts, &live.Static{}, slog.New(slog.DiscardHandler)) }()
	stop := func() error {
		cancel()
		select {
		case err := <-done:
			done <- err
			return err
		case <-time.After(15 * time.Second):
			t.Fatal("the daemon does not stop")
			return nil
		}
	}
	t.Cleanup(func() { _ = stop() })
	if answers {
		for end := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
			if code, _ := get(t, filepath.Join(p.run, "admin.sock"), "/v1/engineers"); code == 200 {
				break
			}
			if time.Now().After(end) {
				t.Fatal("the daemon does not answer")
			}
		}
	}
	return stop
}

func TestTurnedOffDoesNothing(t *testing.T) {
	p, stop := start(t, "0", backend.Set{})
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{p.state, p.run} {
		if _, err := os.Stat(d); !os.IsNotExist(err) {
			t.Errorf("%s was made", d)
		}
	}
}

// Before it is turned on the check says what the daemon would say, and leaves nothing behind.
func TestPreflightWithoutTheDaemon(t *testing.T) {
	dir := t.TempDir()
	p := paths{filepath.Join(dir, "config"), filepath.Join(dir, "state"), filepath.Join(dir, "run")}
	if err := os.WriteFile(p.config, []byte("config office 'office'\n\toption enabled '0'\n\toption cidr_base '192.0.2.0/24'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	reader := &live.Static{Snap: live.Snapshot{VLANs: []live.VLAN{{ID: 403, Where: "interface eth0.403"}}}}
	ask := func() string {
		t.Helper()
		var out bytes.Buffer
		if err := check(context.Background(), &out, p, backend.Set{}, reader); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	got := ask()
	for _, want := range []string{`"ok":false`, `"field":"cidr_base"`, "interface eth0.403", "not_ready"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %s in %s", want, got)
		}
	}
	for _, d := range []string{p.state, p.run} {
		if _, err := os.Stat(d); !os.IsNotExist(err) {
			t.Errorf("%s was made", d)
		}
	}
	// with a state, also while a daemon holds the lock: a slot's own interface is no clash
	st, err := store.Open(p.state)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	reader.Snap.VLANs[0].Dev = "oceng3"
	err = st.Update(func(s *store.State) error {
		s.Engineers["eng_x"] = &store.Engineer{ID: "eng_x", Alloc: numbering.Alloc{Slot: 3, VLAN: 403, Iface: "oceng3"}}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := ask(); strings.Contains(got, "eth0.403") {
		t.Errorf("its own VLAN is a clash: %s", got)
	}
}

func TestSockets(t *testing.T) {
	p, stop := start(t, "1", backend.Set{})
	admin, portal := filepath.Join(p.run, "admin.sock"), filepath.Join(p.run, "portal.sock")
	for _, s := range []string{admin, portal} {
		if fi, err := os.Stat(s); err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v %v", s, fi.Mode(), err)
		}
	}
	if fi, _ := os.Stat(p.state); fi.Mode().Perm() != 0o700 {
		t.Errorf("state directory %v", fi.Mode())
	}
	if code, body := get(t, portal, "/v1/engineers"); code != 404 {
		t.Errorf("an admin route on the portal socket: %d %s", code, body)
	}
	if code, body := get(t, portal, "/v1/me"); code != 401 {
		t.Errorf("no session: %d %s", code, body)
	}

	// idle connections of a hostile portal: bounded, and no harm to the admin socket
	var held []net.Conn
	for range maxPortalConns + 5 {
		c, err := net.Dial("unix", portal)
		if err != nil {
			t.Fatal(err)
		}
		held = append(held, c)
	}
	if code, _ := get(t, admin, "/v1/engineers"); code != 200 {
		t.Errorf("the admin socket answers %d while the portal's is full", code)
	}
	for _, c := range held {
		c.Close()
	}
	ok := false
	for end := time.Now().Add(5 * time.Second); !ok && time.Now().Before(end); {
		code, _ := get(t, portal, "/v1/me")
		ok = code == 401
	}
	if !ok {
		t.Error("the portal socket does not recover")
	}
	if err := stop(); err != nil {
		t.Error(err)
	}
}

// The mode of admin.sock may be loosened by hand; the kernel still says who calls.
func TestOnlyOwner(t *testing.T) {
	h := onlyOwner(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	for uid, want := range map[any]int{0: 200, os.Getuid(): 200, 65533: 403, nil: 403} {
		r := httptest.NewRequest("GET", "/v1/engineers", nil)
		if uid != nil {
			r = r.WithContext(context.WithValue(r.Context(), peerKey{}, uid))
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Errorf("uid %v: %d, want %d", uid, w.Code, want)
		}
	}
}

func TestTeardown(t *testing.T) {
	router := fake.New("")
	p, stop := start(t, "1", router.Backends())
	c := http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", filepath.Join(p.run, "admin.sock"))
	}}}
	resp, err := c.Post("http://x/v1/engineers", "application/json", bytes.NewBufferString(
		`{"name":"Alex","email":"alex@example.com","subscription":"https://sub.example.net/tok3n-Alpha"}`))
	if err != nil || resp.StatusCode != 202 {
		t.Fatal(resp, err)
	}
	resp.Body.Close()
	c.CloseIdleConnections()
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, b := get(t, filepath.Join(p.run, "admin.sock"), "/v1/engineers"); strings.Contains(b, `"online"`) {
			break
		}
		if time.Now().After(end) {
			t.Fatal("not online")
		}
	}
	if err := tearDown(context.Background(), p, router.Backends()); err == nil {
		t.Error("it ran beside the daemon")
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	if err := tearDown(context.Background(), p, backend.Set{}); err == nil {
		t.Error("a version without parts said it removed an engineer")
	}
	router.Edit(func(w *fake.World) { w.Instances[numbering.ControlInstance] = &fake.Instance{Running: true} })
	router.Edit(func(w *fake.World) { w.Fail["Network.Remove"] = "no https://sub.example.net/tok3n-Alpha" })
	if err := tearDown(context.Background(), p, router.Backends()); err == nil || strings.Contains(err.Error(), "tok3n") {
		t.Errorf("a failure: %v", err)
	}
	router.Edit(func(w *fake.World) { delete(w.Fail, "Network.Remove") })
	if err := tearDown(context.Background(), p, router.Backends()); err != nil {
		t.Error(err)
	}
	router.Edit(func(w *fake.World) {
		// the control instance was never made, so an instance 10 is somebody else's
		if w.Instances[numbering.ControlInstance] == nil {
			t.Error("another's instance was removed")
		}
		delete(w.Instances, numbering.ControlInstance)
		if len(w.Instances)+len(w.Nets)+len(w.WiFi) != 0 {
			t.Errorf("left: %+v", w)
		}
	})
	st, err := store.Open(p.state)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if len(st.Get().Engineers) != 0 {
		t.Error("engineers are left in the state")
	}
}

// A password that was entered by hand is not forgotten with the package: after another installation its
// VLAN could be somebody else's. The router is taken down all the same.
func TestTeardownByHand(t *testing.T) {
	router := fake.New("")
	p, stop := startWith(t, "1", "manual", router.Backends())
	sock := filepath.Join(p.run, "admin.sock")
	post := func(path, body string) (int, string) {
		t.Helper()
		c := http.Client{Transport: &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", sock)
		}}}
		resp, err := c.Post("http://x/v1/engineers"+path, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	until := func(what string, ok func(list string) bool) {
		t.Helper()
		for end := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			if _, b := get(t, sock, "/v1/engineers"); ok(b) {
				return
			}
			if time.Now().After(end) {
				t.Fatal("not " + what)
			}
		}
	}
	var ids []string
	for _, name := range []string{"alex", "blake"} {
		code, b := post("", `{"name":"`+name+`","email":"`+name+`@example.com","subscription":"https://sub.example.net/tok3n-Alpha"}`)
		var in struct{ ID string }
		if code != 202 || json.Unmarshal([]byte(b), &in) != nil {
			t.Fatal(code, b)
		}
		ids = append(ids, in.ID)
	}
	until("online", func(b string) bool { return strings.Count(b, `"online"`) == 2 })
	if code, b := post("/"+ids[0]+"/wifi-password/show", ""); code != 200 {
		t.Fatal(b)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		err := tearDown(context.Background(), p, router.Backends())
		if err == nil || strings.Count(err.Error(), "VLAN 40") != 1 || !strings.Contains(err.Error(), "still work on the Wi-Fi") {
			t.Fatalf("the password is not named: %v", err)
		}
	}
	router.Edit(func(w *fake.World) {
		if len(w.Nets) != 0 || len(w.Instances) != 0 {
			t.Errorf("left on the router: %+v", w)
		}
	})
	b, err := os.ReadFile(filepath.Join(p.state, "state.json"))
	if err != nil || strings.Contains(string(b), "tok3n") || strings.Contains(string(b), "alex@") {
		t.Errorf("more than the entry is kept: %v", err)
	}

	stop = again(t, p, true, router.Backends())
	until("there", func(b string) bool { return strings.Contains(b, `"remove"`) && strings.Count(b, `"id":"eng_`) == 1 })
	if code, b := post("/"+ids[0]+"/wifi-step/confirm", `{"step":"0-remove"}`); code != 202 {
		t.Fatal(code, b)
	}
	until("gone", func(b string) bool { return strings.Contains(b, `"engineers":[]`) })
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	if err := tearDown(context.Background(), p, router.Backends()); err != nil {
		t.Error(err)
	}
}
