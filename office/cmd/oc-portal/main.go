//go:build linux

// oc-portal will be the HTTPS portal. This is a stub: it listens nowhere. It proves, as the
// user ocportal, what the portal may and may not reach, and then waits to be stopped.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
)

const prSetNoNewPrivs = 38 // linux/prctl.h

func main() {
	run := flag.String("run", "/var/run/oc-office", "directory of the sockets")
	state := flag.String("state", "/etc/oc-office", "state directory, which must be out of reach")
	once := flag.Bool("check", false, "check the boundary and exit")
	flag.Parse()
	// procd sets this only for services in a jail. The process can set it for itself, for good.
	if _, _, e := syscall.AllThreadsSyscall(syscall.SYS_PRCTL, prSetNoNewPrivs, 1, 0); e != 0 {
		fmt.Fprintln(os.Stderr, "oc-portal: no_new_privs:", e)
		os.Exit(1)
	}
	err := check(*run, *state)
	for i := 0; err != nil && !*once && i < 20; i++ { // the daemon may still be starting
		time.Sleep(500 * time.Millisecond)
		err = check(*run, *state)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "oc-portal:", err)
		os.Exit(1)
	}
	fmt.Fprintln(os.Stderr, "oc-portal: the boundary is right; the portal is not built yet")
	if *once {
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	<-ctx.Done()
}

func check(run, state string) error {
	if os.Geteuid() == 0 {
		return fmt.Errorf("it must not run as root")
	}
	if c, err := net.Dial("unix", filepath.Join(run, "admin.sock")); err == nil {
		c.Close()
		return fmt.Errorf("it can open the admin socket")
	}
	if _, err := os.ReadDir(state); err == nil {
		return fmt.Errorf("it can read the state directory")
	}
	client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", filepath.Join(run, "portal.sock"))
		}}}
	resp, err := client.Get("http://oc-office/v1/me")
	if err != nil {
		return fmt.Errorf("the portal socket does not answer: %w", err)
	}
	defer resp.Body.Close()
	var body struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil || body.Error.Code != "session_expired" {
		return fmt.Errorf("the portal socket gave an unexpected answer (status %d)", resp.StatusCode)
	}
	return nil
}
