//go:build linux

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"syscall"

	"github.com/txehq/OpenClash/office/internal/portal"
)

const (
	prSetNoNewPrivs = 38 // linux/prctl.h
	ipFreebind      = 15 // linux/in.h

	portalUser = "ocportal" // and the group; the package makes them

	jail    = "/var/run/oc-portal" // the portal's root directory; on the router it stays empty
	program = "/oc-portal"         // this program, in there
)

// listen opens ports. An address may be one that the router does not have yet, as at boot.
func listen(addrs []string) (out []net.Listener, err error) {
	conf := net.ListenConfig{Control: func(_, _ string, c syscall.RawConn) (err error) {
		e := c.Control(func(fd uintptr) {
			err = syscall.SetsockoptInt(int(fd), syscall.IPPROTO_IP, ipFreebind, 1)
		})
		return errors.Join(e, err)
	}}
	for _, a := range addrs {
		l, err := conf.Listen(context.Background(), "tcp", a)
		if errors.Is(err, syscall.EADDRINUSE) {
			return nil, fmt.Errorf("%s is taken, here or on every address (0.0.0.0): set another port in the section portal of /etc/config/oc-office", a)
		}
		if err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, nil
}

// launch becomes the portal: same process id, no longer root, and with a view of the disk that
// holds nothing but the sockets' directory, the certificate's and the key's, all read-only.
func launch(set portal.Settings, run string) error {
	u, err := user.Lookup(portalUser)
	if err != nil {
		return err
	}
	uid, err1 := strconv.Atoi(u.Uid)
	gid, err2 := strconv.Atoi(u.Gid)
	if err := errors.Join(err1, err2); err != nil {
		return err
	}
	if uid == 0 || gid == 0 {
		return fmt.Errorf("the user %s is root", portalUser)
	}
	h := handover{Settings: set}
	if h.Secure, err = handed(set.Listen, uid, gid); err != nil {
		return err
	}
	if h.Plain, err = handed(set.ListenHTTP, uid, gid); err != nil {
		return err
	}
	env, err := json.Marshal(h)
	if err != nil {
		return err
	}
	// the view of the disk belongs to this thread, and exec keeps it
	runtime.LockOSThread()
	if err := shutIn([]string{run, filepath.Dir(set.Cert), filepath.Dir(set.Key)}); err != nil {
		return fmt.Errorf("it could not be shut in: %w", err)
	}
	if err := errors.Join(syscall.Setgroups(nil), syscall.Setgid(gid), syscall.Setuid(uid)); err != nil {
		return err
	}
	if _, _, e := syscall.AllThreadsSyscall(syscall.SYS_PRCTL, prSetNoNewPrivs, 1, 0); e != 0 {
		return fmt.Errorf("no_new_privs: %w", e)
	}
	return syscall.Exec(program, os.Args, []string{handedOver + "=" + string(env)})
}

// handed opens ports that stay open in the program started next. They are given to the portal's
// user: by that the daemon tells them from another program's.
func handed(addrs []string, uid, gid int) (fds []int, err error) {
	open, err := listen(addrs)
	if err != nil {
		return nil, err
	}
	for _, l := range open {
		f, err := l.(*net.TCPListener).File()
		if err != nil {
			return nil, err
		}
		fd, err := syscall.Dup(int(f.Fd())) // without close-on-exec, and not closed by the collector
		if err != nil {
			return nil, err
		}
		if err := syscall.Fchown(fd, uid, gid); err != nil {
			return nil, err
		}
		fds = append(fds, fd)
	}
	return fds, nil
}

// shutIn gives this thread a root directory of its own with these directories in it. Nothing
// of it is seen outside, and it goes when the process ends.
func shutIn(dirs []string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(jail, 0o755); err != nil {
		return err
	}
	if err := syscall.Unshare(syscall.CLONE_NEWNS); err != nil {
		return err
	}
	if err := syscall.Mount("", "/", "", syscall.MS_REC|syscall.MS_PRIVATE, ""); err != nil {
		return err
	}
	const plain = syscall.MS_NOSUID | syscall.MS_NODEV
	if err := syscall.Mount("tmpfs", jail, "tmpfs", plain, "size=4m,mode=755"); err != nil {
		return err
	}
	bind := func(from, to string, flags uintptr) error {
		if err := syscall.Mount(from, to, "", syscall.MS_BIND, ""); err != nil {
			return fmt.Errorf("%s: %w", from, err)
		}
		return syscall.Mount("", to, "", syscall.MS_BIND|syscall.MS_REMOUNT|syscall.MS_RDONLY|plain|flags, "")
	}
	done := map[string]bool{}
	for _, d := range dirs {
		if d = filepath.Clean(d); done[d] {
			continue
		}
		done[d] = true
		if err := os.MkdirAll(filepath.Join(jail, d), 0o755); err != nil {
			return err
		}
		if err := bind(d, filepath.Join(jail, d), syscall.MS_NOEXEC); err != nil {
			return err
		}
	}
	// for finding the sign-in service and checking its certificate
	for _, f := range []string{"/etc/resolv.conf", "/etc/hosts", "/etc/ssl/certs/ca-certificates.crt"} {
		b, err := os.ReadFile(f)
		if errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(filepath.Join(jail, f)), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(jail, f), b, 0o644); err != nil {
			return err
		}
	}
	if err := os.WriteFile(jail+program, nil, 0o755); err != nil {
		return err
	}
	if err := bind(self, jail+program, 0); err != nil {
		return err
	}
	if err := syscall.Mount("", jail, "", syscall.MS_REMOUNT|syscall.MS_RDONLY|plain, ""); err != nil {
		return err
	}
	if err := syscall.Chroot(jail); err != nil {
		return err
	}
	return syscall.Chdir("/")
}
