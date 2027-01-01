//go:build linux

// Package daemon puts oc-officed together: configuration, state, sockets and signals.
package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/txehq/OpenClash/office/internal/api"
	"github.com/txehq/OpenClash/office/internal/backend"
	"github.com/txehq/OpenClash/office/internal/config"
	"github.com/txehq/OpenClash/office/internal/engine"
	"github.com/txehq/OpenClash/office/internal/idtoken"
	"github.com/txehq/OpenClash/office/internal/live"
	"github.com/txehq/OpenClash/office/internal/officelog"
	"github.com/txehq/OpenClash/office/internal/secret"
	"github.com/txehq/OpenClash/office/internal/store"
)

// PortalUser is the user and group of oc-portal.
const PortalUser = "ocportal"

// maxPortalConns bounds what a hostile portal can hold open.
const maxPortalConns = 64

type paths struct{ config, state, run string }

// Main runs the daemon with the given parts and returns the exit code.
func Main(parts backend.Set, reader live.Reader) int {
	var p paths
	flag.StringVar(&p.config, "config", "/etc/config/oc-office", "configuration file")
	flag.StringVar(&p.state, "state", "/etc/oc-office", "state directory")
	flag.StringVar(&p.run, "run", "/var/run/oc-office", "directory of the sockets")
	teardown := flag.Bool("teardown", false, "remove every engineer's network, instance and Wi-Fi password, then exit (package removal)")
	preflight := flag.Bool("preflight", false, "print what keeps the office network from being used, as JSON, then exit; changes nothing")
	flag.Parse()
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{
		ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
			if a.Key == slog.TimeKey { // the system log has its own
				return slog.Attr{}
			}
			return a
		}}))
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	var err error
	switch {
	case *teardown:
		err = tearDown(ctx, p, parts)
	case *preflight:
		err = check(ctx, os.Stdout, p, parts, reader)
	default:
		err = run(ctx, p, parts, reader, log)
	}
	if err != nil {
		log.Error("stopped", "error", secret.Scrub(err.Error()))
		return 1
	}
	return 0
}

// check is the preflight without a daemon, for before the office network is turned on. It opens no
// socket and writes nothing.
func check(ctx context.Context, out io.Writer, p paths, parts backend.Set, reader live.Reader) error {
	cfg, problems, err := config.Load(p.config)
	if err != nil {
		return err
	}
	s, err := store.Read(p.state)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(api.Preflight(engine.PreflightOffline(ctx,
		engine.Options{Config: cfg, Problems: problems, Backends: parts, Live: reader}, s)))
}

func run(ctx context.Context, p paths, parts backend.Set, reader live.Reader, log *slog.Logger) error {
	cfg, problems, err := config.Load(p.config)
	if err != nil {
		return err
	}
	if !cfg.Enabled {
		log.Info("the office network is turned off")
		return nil
	}
	for _, q := range problems {
		log.Warn("configuration", "field", q.Field, "problem", q.Message)
	}
	st, err := store.Open(p.state)
	if err != nil {
		return err
	}
	defer st.Close()
	officeLog := officelog.Open(filepath.Join(p.state, "log.jsonl"), time.Now)
	boot, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		log.Warn("the boot id cannot be read: everyone is blocked until they are checked", "error", err.Error())
	}
	e := engine.New(engine.Options{BootID: strings.TrimSpace(string(boot)), Store: st, Log: officeLog, Config: cfg, Problems: problems,
		Backends: parts, Live: reader, Now: time.Now, Logger: log})

	// before the sockets: whatever fails after this, who must be blocked is
	if err := e.Start(); err != nil {
		return err
	}
	defer e.Close()
	admin, portal, err := listen(p.run)
	if err != nil {
		return err
	}
	servers := []*http.Server{
		server(onlyOwner(api.Admin(e)), log),
		server(api.Portal(e, idtoken.New(cfg.Issuer, cfg.ClientID, filepath.Join(p.state, "used-tokens.json"), time.Now)), log),
	}
	failed := make(chan error, len(servers))
	go func() { failed <- servers[0].Serve(admin) }()
	go func() {
		failed <- servers[1].Serve(&limited{Listener: portal, slots: make(chan struct{}, maxPortalConns)})
	}()
	log.Info("ready", "engineers", len(st.Get().Engineers), "missing_parts", len(parts.Missing()))

	prune := time.NewTicker(24 * time.Hour)
	defer prune.Stop()
	for {
		if err := officeLog.Prune(); err != nil {
			log.Error("the 90-day log could not be pruned", "error", err.Error())
		}
		select {
		case <-prune.C:
			continue
		case err := <-failed:
			return err
		case <-ctx.Done():
		}
		end, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		for _, s := range servers {
			_ = s.Shutdown(end)
		}
		return nil
	}
}

func server(h http.Handler, log *slog.Logger) *http.Server {
	return &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second,
		IdleTimeout: 30 * time.Second, MaxHeaderBytes: 64 << 10, ConnContext: withPeer,
		ErrorLog: slog.NewLogLogger(log.Handler(), slog.LevelWarn)}
}

// listen makes both sockets. They are created with no access for others and only then
// opened to the portal's group, so there is no moment in which anyone else can connect.
func listen(dir string) (admin, portal net.Listener, err error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, nil, err
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		return nil, nil, err
	}
	old := syscall.Umask(0o177)
	defer syscall.Umask(old)
	open := func(name string) (net.Listener, error) {
		path := filepath.Join(dir, name)
		// the state lock is held, so a socket that is there belongs to a dead daemon
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		return net.Listen("unix", path)
	}
	if admin, err = open("admin.sock"); err != nil {
		return nil, nil, err
	}
	if portal, err = open("portal.sock"); err != nil {
		return nil, nil, err
	}
	if os.Getuid() != 0 {
		return admin, portal, nil // a test run: both sockets stay private to this user
	}
	g, err := user.LookupGroup(PortalUser)
	if err != nil {
		return nil, nil, fmt.Errorf("the group %s is missing: %w", PortalUser, err)
	}
	gid, err := strconv.Atoi(g.Gid)
	if err != nil {
		return nil, nil, err
	}
	path := filepath.Join(dir, "portal.sock")
	if err := os.Chown(path, 0, gid); err != nil {
		return nil, nil, err
	}
	return admin, portal, os.Chmod(path, 0o660)
}

type peerKey struct{}

// withPeer stores the user id at the other end of the socket, as the kernel reports it.
func withPeer(ctx context.Context, c net.Conn) context.Context {
	if l, ok := c.(*limitedConn); ok {
		c = l.Conn
	}
	u, ok := c.(*net.UnixConn)
	if !ok {
		return ctx
	}
	raw, err := u.SyscallConn()
	if err != nil {
		return ctx
	}
	_ = raw.Control(func(fd uintptr) {
		if cred, err := syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED); err == nil {
			ctx = context.WithValue(ctx, peerKey{}, int(cred.Uid))
		}
	})
	return ctx
}

// onlyOwner admits root only (or the daemon's own user in a test run). The mode of the
// socket already does; this holds when someone loosens it by hand.
func onlyOwner(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if uid, ok := r.Context().Value(peerKey{}).(int); !ok || uid != 0 && uid != os.Getuid() {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":{"code":"forbidden","message":"only root may use this socket"}}` + "\n"))
			return
		}
		next.ServeHTTP(w, r)
	})
}

// limited accepts a bounded number of connections.
type limited struct {
	net.Listener
	slots chan struct{}
}

type limitedConn struct {
	net.Conn
	free func()
}

func (l *limited) Accept() (net.Conn, error) {
	l.slots <- struct{}{}
	c, err := l.Listener.Accept()
	if err != nil {
		<-l.slots
		return nil, err
	}
	done := make(chan struct{}, 1)
	done <- struct{}{}
	return &limitedConn{c, func() {
		select {
		case <-done:
			<-l.slots
		default:
		}
	}}, nil
}

func (c *limitedConn) Close() error {
	err := c.Conn.Close()
	c.free()
	return err
}

// tearDown removes what the feature made for every engineer. It stops at the first
// failure, so that the package is not removed while a network it made is still there. Nor is it while
// a Wi-Fi password that was entered by hand may still work: after another installation its VLAN could
// belong to somebody else.
func tearDown(ctx context.Context, p paths, parts backend.Set) error {
	dir := p.state
	if _, err := os.Stat(filepath.Join(dir, "state.json")); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	st, err := store.Open(dir)
	if err != nil {
		return err
	}
	defer st.Close()
	s := st.Get()
	if len(s.Engineers) == 0 && s.Control == nil {
		return nil
	}
	if m := parts.Missing(); len(m) > 0 {
		return fmt.Errorf("there are engineers, and this version cannot remove them: it has no %v", m)
	}
	cfg, _, err := config.Load(p.config)
	byHand := parts.WiFi == nil || err == nil && cfg.WiFiByHand
	var left []string
	for id, eng := range s.Engineers {
		a := eng.Alloc
		stays := *eng
		if byHand && !eng.WiFiByHand {
			engine.KeepByHand(&stays)
		}
		steps := []func() error{
			func() error { return parts.Gate.Set(ctx, a, backend.Blocked, func() bool { return true }) },
			func() error {
				if stays.WiFiByHand || eng.NoWiFi {
					return nil
				}
				return parts.WiFi.Delete(ctx, backend.WiFiUser{ID: id, Name: eng.Name, Entry: engine.EntryName(eng), VLAN: a.VLAN, Password: eng.WiFiPassword})
			},
			func() error {
				if a.Reserved { // nothing was made
					return nil
				}
				return parts.Instances.Remove(ctx, a)
			},
			func() error {
				if a.Reserved {
					return nil
				}
				return parts.Network.Remove(ctx, a)
			},
			func() error { return st.DeleteRules(id) },
			func() error {
				return st.Update(func(s *store.State) error {
					if stays.WiFiEntry == store.EntryNone {
						delete(s.Engineers, id)
						return nil
					}
					left = append(left, fmt.Sprintf("%s (VLAN %d)", engine.EntryName(eng), a.VLAN))
					stays.State, stays.Fault = store.Deleting, ""
					engine.Erase(&stays)
					s.Engineers[id] = &stays
					return nil
				})
			},
		}
		for _, step := range steps {
			if err := step(); err != nil {
				return fmt.Errorf("slot %d could not be removed: %s", a.Slot, secret.Scrub(err.Error(), eng.Subscription, eng.WiFiPassword))
			}
		}
	}
	if s.Control != nil {
		if !s.Control.Reserved {
			if err := parts.Instances.Remove(ctx, *s.Control); err != nil {
				return fmt.Errorf("the control instance could not be removed: %s", secret.Scrub(err.Error(), s.Profile.Subscription))
			}
		}
		if err := st.Update(func(s *store.State) error { s.Control, s.Profile = nil, store.ControlProfile{}; return nil }); err != nil {
			return err
		}
	}
	if len(left) > 0 {
		slices.Sort(left)
		return fmt.Errorf("everything on this router was taken down, but these passwords still work on the Wi-Fi until their entries are removed in Omada: %s. "+
			"Start the office network, remove and confirm each, then remove the package again", strings.Join(left, ", "))
	}
	return nil
}
