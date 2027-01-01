//go:build linux

// oc-portal is the engineers' website (package portal). procd starts it as root. It then reads
// its settings, opens its ports, shuts itself into a directory with the few files it needs,
// becomes the user ocportal and starts itself again in there. From then on no part of it is root.
//
// Started by another user it skips all that, for work on the pages.
package main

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
	"path/filepath"
	"syscall"
	"time"

	"github.com/txehq/OpenClash/office/internal/portal"
)

const handedOver = "OC_PORTAL_HANDED_OVER"

// handover is what the root part gives the part that serves.
type handover struct {
	Settings      portal.Settings
	Secure, Plain []int // open ports, as file descriptors
}

func main() {
	config := flag.String("config", "/etc/config/oc-office", "configuration file")
	run := flag.String("run", "/var/run/oc-office", "directory of the sockets")
	state := flag.String("state", "/etc/oc-office", "state directory, which must be out of reach")
	once := flag.Bool("check", false, "check what this user can reach, and exit")
	origin := flag.String("origin", "", "for tests, when not started by root: https://<name>:<port> in place of portal_host")
	flag.Parse()
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{
		ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
			if a.Key == slog.TimeKey { // the system log has its own
				return slog.Attr{}
			}
			return a
		}}))
	var err error
	handed := os.Getenv(handedOver)
	switch {
	case *once:
		if err = boundary(*run, *state); err == nil {
			err = answers(*run)
		}
	case handed != "":
		if err = boundary(*run, *state); err == nil {
			err = serveHanded(handed, *run, log)
		}
	default:
		var set portal.Settings
		var on bool
		if set, on, err = portal.Load(*config); err != nil {
			break
		} else if !on {
			log.Info("the portal is turned off")
		} else if os.Geteuid() == 0 {
			err = launch(set, *run) // does not return when it works
		} else {
			log.Warn("not started by root, so not shut in: for tests only")
			if *origin != "" {
				set.Origin = *origin
			}
			err = serveHere(set, *run, log)
		}
	}
	if err != nil {
		log.Error("stopped", "error", err.Error())
		os.Exit(1)
	}
}

func serve(set portal.Settings, run string, secure, plain []net.Listener, log *slog.Logger) error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	return portal.Serve(ctx, set, filepath.Join(run, "portal.sock"), secure, plain, log)
}

func serveHere(set portal.Settings, run string, log *slog.Logger) error {
	secure, err := listen(set.Listen)
	if err != nil {
		return err
	}
	plain, err := listen(set.ListenHTTP)
	if err != nil {
		return err
	}
	return serve(set, run, secure, plain, log)
}

func serveHanded(handed, run string, log *slog.Logger) error {
	os.Clearenv()
	var h handover
	if err := json.Unmarshal([]byte(handed), &h); err != nil {
		return err
	}
	open := func(fds []int) (out []net.Listener, err error) {
		for _, fd := range fds {
			f := os.NewFile(uintptr(fd), "port")
			l, err := net.FileListener(f) // a copy, closed on exec
			f.Close()
			if err != nil {
				return nil, err
			}
			out = append(out, l)
		}
		return out, nil
	}
	secure, err := open(h.Secure)
	if err != nil {
		return err
	}
	plain, err := open(h.Plain)
	if err != nil {
		return err
	}
	return serve(h.Settings, run, secure, plain, log)
}

// boundary refuses to go on when this user can reach what the portal must not.
func boundary(run, state string) error {
	if os.Geteuid() == 0 || os.Getegid() == 0 {
		return errors.New("it must not run as root")
	}
	if c, err := net.Dial("unix", filepath.Join(run, "admin.sock")); err == nil {
		c.Close()
		return errors.New("it can open the admin socket")
	}
	if _, err := os.ReadDir(state); err == nil {
		return errors.New("it can read the state directory")
	}
	return nil
}

// answers checks that the portal socket is there and knows nobody without a session.
func answers(run string) error {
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
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&body); err != nil || body.Error.Code != "session_expired" {
		return fmt.Errorf("the portal socket gave an unexpected answer (status %d)", resp.StatusCode)
	}
	return nil
}
