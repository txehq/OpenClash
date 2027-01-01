//go:build linux

package router

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"syscall"
	"time"
)

// The ways out of this router, for what the cores send: every default route of every route table.
// With several WANs each has one, whichever is in use. A VPN that takes all traffic has one too. On
// a router with only one interface, which has its gateway in the LAN itself, only that gateway is a
// way out and the rest of the LAN is not.
//
// A default route without a gateway, as of a point-to-point link, makes the whole interface a way out.

type hop struct {
	Gateway string `json:"gateway"`
	Via     struct {
		Host string `json:"host"`
	} `json:"via"`
	Dev string `json:"dev"`
}

// uplinks lists the elements of the sets ways, gates and gates6.
func (n *Network) uplinks(ctx context.Context) (map[string][]string, error) {
	out := map[string][]string{"ways": {}, "gates": {}, "gates6": {}}
	for _, family := range []string{"-4", "-6"} {
		b, err := n.run(ctx, "", "ip", family, "-j", "route", "show", "table", "all")
		if err != nil {
			return nil, err
		}
		var routes []struct {
			Type     string `json:"type"`
			Dst      string `json:"dst"`
			Protocol string `json:"protocol"`
			Hops     []hop  `json:"nexthops"`
			hop
		}
		if len(bytes.TrimSpace(b)) > 0 {
			if err := json.Unmarshal(b, &routes); err != nil {
				return nil, fmt.Errorf("read the routes: %w", err)
			}
		}
		for _, r := range routes {
			if r.Type != "" && r.Type != "unicast" || !everything(r.Dst) || r.Protocol == madeProtocol {
				continue
			}
			for _, h := range append(r.Hops, r.hop) {
				if h.Dev == "" || h.Dev == "lo" || ours(h.Dev) {
					continue
				}
				set, e := "ways", fmt.Sprintf("%q", h.Dev)
				if gw := h.Gateway + h.Via.Host; gw != "" {
					a, err := netip.ParseAddr(gw)
					if err != nil {
						continue
					}
					if set = "gates"; a.Is6() {
						set = "gates6"
					}
					e += " . " + a.String()
				}
				if !slices.Contains(out[set], e) {
					out[set] = append(out[set], e)
				}
			}
		}
	}
	for _, l := range out {
		slices.Sort(l)
	}
	return out, nil
}

// everything: a default route, or a half of one as VPN programs make them, or all public IPv6.
func everything(dst string) bool {
	if dst == "default" {
		return true
	}
	p, err := netip.ParsePrefix(dst)
	return err == nil && (p.Addr().Is4() && p.Bits() <= 1 || p.Addr().Is6() && p.Bits() <= 3 && !p.Addr().IsMulticast())
}

// ensureUplinks puts the ways out into the table, all in one step. Without a table it does nothing.
func (n *Network) ensureUplinks(ctx context.Context) error {
	n.ways.Lock()
	defer n.ways.Unlock()
	want, err := n.uplinks(ctx)
	if err != nil {
		return err
	}
	var s strings.Builder
	for _, set := range sortedKeys(want) {
		b, err := n.run(ctx, "", "nft", "-j", "list", "set", "inet", table, set)
		if isAbsent(err) {
			return nil
		}
		if err != nil {
			return err
		}
		have, err := parseSets(b)
		if err != nil {
			return err
		}
		plain := make([]string, len(want[set]))
		for i, e := range want[set] {
			plain[i] = strings.ReplaceAll(e, `"`, "")
		}
		if slices.Equal(have[set], plain) {
			continue
		}
		fmt.Fprintf(&s, "flush set inet %s %s\n", table, set)
		if len(want[set]) > 0 {
			fmt.Fprintf(&s, "add element inet %s %s { %s }\n", table, set, strings.Join(want[set], ", "))
		}
	}
	if s.Len() == 0 {
		return nil
	}
	if _, err := n.run(ctx, s.String(), "nft", "-f", "-"); !isAbsent(err) {
		return err
	}
	return nil
}

// Watch keeps the ways out right until ctx ends: at once when the kernel tells of a changed route,
// and every minute in any case. While no daemon runs, a new gateway is not known, and the cores
// have no way out until one does.
func (n *Network) Watch(ctx context.Context, failed func(error)) {
	changed := make(chan struct{}, 1)
	go func() {
		for ctx.Err() == nil {
			if err := routeChanges(ctx, changed); err != nil && ctx.Err() == nil {
				failed(fmt.Errorf("listen for changed routes: %w", err))
			}
			pause(ctx, 10*time.Second)
		}
	}()
	for ctx.Err() == nil {
		one, cancel := context.WithTimeout(ctx, 10*time.Second)
		err := n.ensureUplinks(one)
		cancel()
		if err != nil && ctx.Err() == nil {
			failed(fmt.Errorf("find the router's ways out: %w", err))
			pause(ctx, time.Second)
		}
		select {
		case <-ctx.Done():
		case <-changed:
			pause(ctx, 100*time.Millisecond) // changes come in groups
		case <-time.After(time.Minute):
		}
	}
}

func pause(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

// routeChanges signals every change of a route or a link.
func routeChanges(ctx context.Context, changed chan<- struct{}) error {
	fd, err := syscall.Socket(syscall.AF_NETLINK, syscall.SOCK_RAW|syscall.SOCK_CLOEXEC, syscall.NETLINK_ROUTE)
	if err != nil {
		return err
	}
	defer syscall.Close(fd)
	wait := syscall.NsecToTimeval(int64(time.Second))
	if err := syscall.SetsockoptTimeval(fd, syscall.SOL_SOCKET, syscall.SO_RCVTIMEO, &wait); err != nil {
		return err
	}
	const groups = 0x1 | 0x40 | 0x400 // RTMGRP_LINK, _IPV4_ROUTE, _IPV6_ROUTE
	if err := syscall.Bind(fd, &syscall.SockaddrNetlink{Family: syscall.AF_NETLINK, Groups: groups}); err != nil {
		return err
	}
	buf := make([]byte, 1<<16)
	for ctx.Err() == nil {
		_, _, err := syscall.Recvfrom(fd, buf, 0)
		switch {
		case errors.Is(err, syscall.EAGAIN) || errors.Is(err, syscall.EINTR):
			continue
		case err != nil && !errors.Is(err, syscall.ENOBUFS): // ENOBUFS: some were lost, so there were some
			return err
		}
		select {
		case changed <- struct{}{}:
		default:
		}
	}
	return nil
}
