//go:build linux

package daemon

import (
	"bytes"
	"context"
	"errors"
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
	if os.Getuid() == 0 {
		t.Skip("as root the daemon needs the group ocportal; tests/vm covers that")
	}
	dir := t.TempDir()
	p := paths{filepath.Join(dir, "config"), filepath.Join(dir, "state"), filepath.Join(dir, "run")}
	if err := os.WriteFile(p.config, []byte("config office 'office'\n\toption enabled '"+enabled+"'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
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
	if enabled == "1" {
		for end := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
			if code, _ := get(t, filepath.Join(p.run, "admin.sock"), "/v1/engineers"); code == 200 {
				break
			}
			if time.Now().After(end) {
				t.Fatal("the daemon does not answer")
			}
		}
	}
	return p, stop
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

// offNetwork is a network part that can be turned off as a whole.
type offNetwork struct {
	backend.Network
	off int
	err error
}

func (n *offNetwork) Off(context.Context) error { n.off++; return n.err }

func TestTurnedOffRemovesTheNetworks(t *testing.T) {
	n := &offNetwork{}
	_, stop := start(t, "0", backend.Set{Network: n})
	if err := stop(); err != nil || n.off != 1 {
		t.Errorf("%v, called %d times", err, n.off)
	}
	n = &offNetwork{err: errors.New("busy")}
	_, stop = start(t, "0", backend.Set{Network: n})
	if err := stop(); err == nil {
		t.Error("a failure was not reported")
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
	if err := tearDown(context.Background(), p.state, router.Backends()); err == nil {
		t.Error("it ran beside the daemon")
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	if err := tearDown(context.Background(), p.state, backend.Set{}); err == nil {
		t.Error("a version without parts said it removed an engineer")
	}
	router.Edit(func(w *fake.World) { w.Fail["Network.Remove"] = "no https://sub.example.net/tok3n-Alpha" })
	if err := tearDown(context.Background(), p.state, router.Backends()); err == nil || strings.Contains(err.Error(), "tok3n") {
		t.Errorf("a failure: %v", err)
	}
	router.Edit(func(w *fake.World) { delete(w.Fail, "Network.Remove") })
	if err := tearDown(context.Background(), p.state, router.Backends()); err != nil {
		t.Error(err)
	}
	router.Edit(func(w *fake.World) {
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
