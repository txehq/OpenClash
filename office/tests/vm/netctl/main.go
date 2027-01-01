//go:build linux

// netctl drives the real network part without the daemon, for tests/vm/network.sh only. It is
// not in the package.
//
//	netctl ensure|inspect|remove <slot> ; netctl open|portal|block|state <slot> ; netctl off
//	netctl clashes           the numbering check, with slots 1 and 2 given out
//	netctl hung <slot>        with an nft in /tmp/hangs that never returns
//	netctl office [<ip> <tcp|udp> <port>]...
package main

import (
	"context"
	"fmt"
	"net/netip"
	"os"
	"strconv"
	"time"

	"github.com/txehq/OpenClash/office/internal/backend"
	"github.com/txehq/OpenClash/office/internal/backend/router"
	"github.com/txehq/OpenClash/office/internal/config"
	"github.com/txehq/OpenClash/office/internal/live"
	"github.com/txehq/OpenClash/office/internal/numbering"
)

func alloc(slot int) numbering.Alloc {
	p, s := 20000+10*slot, byte(slot)
	return numbering.Alloc{Slot: slot, Instance: 10 + slot, VLAN: 400 + slot,
		CIDR: netip.PrefixFrom(netip.AddrFrom4([4]byte{10, 40, s, 0}), 24), Gateway: netip.AddrFrom4([4]byte{10, 40, s, 1}),
		Iface: fmt.Sprint("oceng", slot), Mark: 0x4000 + uint32(slot), Table: 0x4000 + uint32(slot),
		Ports:  numbering.Ports{HTTP: p, Socks: p + 1, Redir: p + 2, Mixed: p + 3, DNS: p + 4, TProxy: p + 5, API: p + 6},
		FakeIP: netip.PrefixFrom(netip.AddrFrom4([4]byte{198, 19, 8 * (s - 1), 0}), 21)}
}

func main() {
	n, g := router.New()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	args := os.Args[1:]
	slot := 0
	if len(args) > 1 {
		slot, _ = strconv.Atoi(args[1])
	}
	always := func() bool { return true }
	var err error
	begin := time.Now()
	switch args[0] {
	case "ensure":
		err = n.Ensure(ctx, alloc(slot))
	case "inspect":
		var ok bool
		ok, err = n.Inspect(ctx, alloc(slot))
		fmt.Println("complete:", ok)
	case "remove":
		err = n.Remove(ctx, alloc(slot))
	case "off":
		err = n.Off(ctx)
	case "open":
		err = g.Set(ctx, alloc(slot), backend.Open, always)
	case "portal":
		err = g.Set(ctx, alloc(slot), backend.PortalOnly, always)
	case "block":
		err = g.Set(ctx, alloc(slot), backend.Blocked, always)
	case "state":
		var s backend.Access
		s, err = g.State(ctx, alloc(slot))
		fmt.Println("access:", s)
	case "devices":
		var c int
		if c, err = n.Devices(ctx, alloc(slot)); err == nil {
			fmt.Println("devices:", c)
		}
	case "hung": // every nft that Ensure runs hangs; opening and blocking must not wait for it
		if err = os.Setenv("PATH", "/tmp/hangs:"+os.Getenv("PATH")); err != nil {
			break
		}
		end, stop := context.WithCancel(ctx)
		left := make(chan error)
		go func() { left <- n.Ensure(end, alloc(slot)) }()
		time.Sleep(2 * time.Second)
		select {
		case e := <-left:
			err = fmt.Errorf("Ensure does not hang: %v", e)
			stop()
		default:
			t := time.Now()
			if err = g.Set(ctx, alloc(slot), backend.Open, always); err == nil {
				err = g.Set(ctx, alloc(slot), backend.Blocked, always)
			}
			s, _ := g.State(ctx, alloc(slot))
			fmt.Printf("access: %v, opened and blocked in %d ms while nft hangs\n", s, time.Since(t).Milliseconds())
			stop()
			<-left
		}
	case "clashes": // what the check before the first change says while slots 1 and 2 are set up
		var snap live.Snapshot
		if snap, err = live.NewRouter().Snapshot(ctx); err == nil {
			c := config.Default()
			for _, p := range numbering.Check(c, snap, []numbering.Alloc{alloc(1), alloc(2)}) {
				fmt.Println("clash:", p.Message)
			}
		}
	case "office":
		var list []backend.AccessRule
		for a := args[1:]; len(a) >= 3; a = a[3:] {
			port, _ := strconv.Atoi(a[2])
			list = append(list, backend.AccessRule{Address: a[0], Protocol: a[1], Port: port})
		}
		err = n.SetOfficeAccess(ctx, list)
	default:
		err = fmt.Errorf("unknown command %s", args[0])
	}
	if err != nil {
		fmt.Println("error:", err)
		os.Exit(1)
	}
	fmt.Fprintf(os.Stderr, "%s %d ms\n", args[0], time.Since(begin).Milliseconds())
}
