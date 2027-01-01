//go:build linux

package router

import (
	"bytes"
	"cmp"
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

// Where a core may go: only where nothing but a default route leads, and only by a default route.
//
// The sets inside and inside6 have every destination that any other route of any route table names:
// the router's own networks, and those behind another router. The chain of the cores refuses them
// first, so an office network with public addresses is out of reach also when it is behind the same
// gateway as the internet. A throw route leads nowhere and does not count.
//
// The sets ways, gates and gates6 have every default route of every route table. With several WANs each
// has one, whichever is in use. A VPN that takes all traffic has one too, also as two halves. On a router
// with only one interface, which has its gateway in the LAN itself, only that gateway is a way out.
// A default route without a gateway, as of a point-to-point link, makes the whole interface one.
//
// When the routes cannot be read, or not be put into the sets, no core gets out.

// maxInside is how many destinations the sets may have, after those within others are left out.
const maxInside = 1 << 16

type hop struct {
	Gateway string `json:"gateway"`
	Via     struct {
		Host string `json:"host"`
	} `json:"via"`
	Dev string `json:"dev"`
}

// uplinks lists the elements of the five sets.
func (n *Network) uplinks(ctx context.Context) (map[string][]string, error) {
	out := map[string][]string{"ways": {}, "gates": {}, "gates6": {}}
	for family, set := range map[string]string{"-4": "inside", "-6": "inside6"} {
		var inside []netip.Prefix
		b, err := n.run(ctx, "", "ip", family, "-j", "route", "show", "table", "all")
		if err != nil {
			return nil, err
		}
		var routes []struct {
			Type string `json:"type"`
			Dst  string `json:"dst"`
			Hops []hop  `json:"nexthops"`
			hop
		}
		if len(bytes.TrimSpace(b)) > 0 {
			if err := json.Unmarshal(b, &routes); err != nil {
				return nil, fmt.Errorf("read the routes: %w", err)
			}
		}
		for _, r := range routes {
			if !everything(r.Dst) {
				p, err := netip.ParsePrefix(r.Dst)
				if a, err2 := netip.ParseAddr(r.Dst); err2 == nil {
					p, err = netip.PrefixFrom(a, a.BitLen()), nil
				}
				if err != nil {
					return nil, fmt.Errorf("read the route to %q: %w", r.Dst, err)
				}
				if r.Type != "throw" {
					inside = append(inside, p.Masked())
				}
				continue
			}
			if r.Type != "" && r.Type != "unicast" {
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
		if inside = merge(inside); len(inside) > maxInside {
			return nil, fmt.Errorf("the router has routes to %d networks, more than %d: the engineers' instances cannot connect to anything", len(inside), maxInside)
		}
		out[set] = make([]string, len(inside))
		for i, p := range inside {
			if out[set][i] = p.String(); p.IsSingleIP() {
				out[set][i] = p.Addr().String() // as nft lists it
			}
		}
	}
	for _, l := range out {
		slices.Sort(l)
	}
	return out, nil
}

// merge leaves out what is within another one, and makes one of two halves.
func merge(list []netip.Prefix) []netip.Prefix {
	slices.SortFunc(list, func(a, b netip.Prefix) int { return cmp.Or(a.Addr().Compare(b.Addr()), a.Bits()-b.Bits()) })
	var out []netip.Prefix
	for _, p := range list {
		if len(out) > 0 && out[len(out)-1].Overlaps(p) {
			continue
		}
		for out = append(out, p); len(out) > 1; {
			a, b := out[len(out)-2], out[len(out)-1]
			whole := netip.PrefixFrom(a.Addr(), a.Bits()-1).Masked()
			if a.Bits() != b.Bits() || a.Bits() == 0 || !whole.Contains(b.Addr()) {
				break
			}
			out = append(out[:len(out)-2], whole)
		}
	}
	return out
}

// everything: a default route, or a half of one as VPN programs make them, or all public IPv6.
func everything(dst string) bool {
	if dst == "default" {
		return true
	}
	p, err := netip.ParsePrefix(dst)
	return err == nil && (p.Addr().Is4() && p.Bits() <= 1 || p.Addr().Is6() && p.Bits() <= 3 && !p.Addr().IsMulticast())
}

// ensureUplinks puts the routes into the table, all in one step. Without a table of ours it does
// nothing. When it fails there is no way out, until Watch has looked again.
func (n *Network) ensureUplinks(ctx context.Context) error {
	n.ways.Lock()
	defer n.ways.Unlock()
	want, err := n.uplinks(ctx)
	if err == nil {
		err = n.putUplinks(ctx, want)
	}
	if err == nil || errors.Is(ctx.Err(), context.Canceled) { // canceled: nobody wants to know any more
		return err
	}
	select {
	case n.look <- struct{}{}:
	default:
	}
	own, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	return errors.Join(err, n.putUplinks(own, map[string][]string{"ways": nil, "gates": nil, "gates6": nil}))
}

func (n *Network) putUplinks(ctx context.Context, want map[string][]string) error {
	have, err := n.sets(ctx)
	if err != nil || have == nil {
		return err
	}
	var s strings.Builder
	for _, set := range sortedKeys(want) {
		plain := make([]string, len(want[set]))
		for i, e := range want[set] {
			plain[i] = strings.ReplaceAll(e, `"`, "")
		}
		slices.Sort(plain)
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
// have no way out until one does; and a new network behind a gateway that is known is not refused.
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
		begin := time.Now()
		one, cancel := context.WithTimeout(ctx, 10*time.Second)
		err := n.ensureUplinks(one)
		cancel()
		if err != nil && ctx.Err() == nil {
			failed(fmt.Errorf("find the router's ways out: %w", err))
			pause(ctx, time.Second)
		}
		took := time.Since(begin)
		select {
		case <-ctx.Done():
		case <-n.look:
		case <-changed:
			// changes come in groups; and with very many routes that change all the time, this
			// must not keep the router busy
			pause(ctx, max(100*time.Millisecond, 3*took))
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
