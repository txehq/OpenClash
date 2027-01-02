//go:build linux

// netctl drives the real network part without the daemon, for tests/vm/network.sh only. It is
// not in the package.
//
//	netctl ensure|inspect|remove <slot> ; netctl open|portal|block|state <slot> ; netctl off
//	netctl clashes           the numbering check, with slots 1 and 2 given out
//	netctl watch             as the daemon does all the time; until it is killed
//	netctl beside <slot> <other>   inspect slot while Ensure of the other hangs, with an ip in /tmp/hangs
//	netctl minute <n> <seconds> [<service>]...   ask for n engineers again and again
//	netctl hung <slot>        with an nft in /tmp/hangs that never returns
//	netctl hear <seconds> <port>...   a program that listens on every address, TCP and UDP: what it got
//	netctl office [<ip> <tcp|udp> <port>]...
//	netctl daemon <flags of oc-officed>   the daemon with the real gate and network. The rest is package fake,
//	                         so engineers 1 and 2 get the cores that the test router has
package main

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"os"
	"strconv"
	"time"

	"github.com/txehq/OpenClash/office/internal/backend"
	"github.com/txehq/OpenClash/office/internal/backend/fake"
	"github.com/txehq/OpenClash/office/internal/backend/router"
	"github.com/txehq/OpenClash/office/internal/config"
	"github.com/txehq/OpenClash/office/internal/daemon"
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
	if len(os.Args) > 1 && os.Args[1] == "daemon" {
		os.Args = append(os.Args[:1], os.Args[2:]...)
		pretend := fake.New(os.Getenv("OC_FAKE_WORLD"))
		pretend.AddControl()
		parts := pretend.Backends()
		parts.Network, parts.Gate = n, g
		os.Exit(daemon.Main(parts, &live.Static{}))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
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
	case "hear":
		got := make(chan string, 1000)
		for _, port := range args[2:] {
			u, e := net.ListenPacket("udp4", "0.0.0.0:"+port)
			l, e2 := net.Listen("tcp4", "0.0.0.0:"+port)
			if e != nil || e2 != nil {
				fmt.Println("error:", e, e2)
				os.Exit(1)
			}
			go func() {
				b := make([]byte, 500)
				for {
					if _, from, e := u.ReadFrom(b); e == nil {
						got <- fmt.Sprint("udp ", port, " from ", from)
						_, _ = u.WriteTo(b[:1], from)
					}
				}
			}()
			go func() {
				for {
					if c, e := l.Accept(); e == nil {
						got <- fmt.Sprint("tcp ", port, " from ", c.RemoteAddr(), " to ", c.LocalAddr())
						_ = c.Close()
					}
				}
			}()
		}
		fmt.Println("listening")
		for end := time.After(time.Duration(slot) * time.Second); ; {
			select {
			case l := <-got:
				fmt.Println(l)
				continue
			case <-end:
			}
			break
		}
	case "watch":
		n.Watch(context.Background(), func(err error) { fmt.Println("error:", err) })
	case "beside":
		if err = os.Setenv("PATH", "/tmp/hangs:"+os.Getenv("PATH")); err != nil {
			break
		}
		other, _ := strconv.Atoi(args[2])
		end, stop := context.WithCancel(ctx)
		left := make(chan error)
		go func() { left <- n.Ensure(end, alloc(other)) }()
		time.Sleep(time.Second)
		soon, done := context.WithTimeout(ctx, 5*time.Second)
		t := time.Now()
		ok, e := n.Inspect(soon, alloc(slot))
		done()
		fmt.Printf("complete: %v %v after %d ms while another hangs\n", ok, e, time.Since(t).Milliseconds())
		stop()
		err = fmt.Errorf("the other: %w", <-left)
	case "minute": // as the engine asks again and again, for <seconds>: the slowest answer
		var list []backend.AccessRule
		for a := args[3:]; len(a) >= 3; a = a[3:] {
			port, _ := strconv.Atoi(a[2])
			list = append(list, backend.AccessRule{Address: a[0], Protocol: a[1], Port: port})
		}
		secs, _ := strconv.Atoi(args[2])
		if err = n.SetOfficeAccess(ctx, list); err != nil {
			break
		}
		var worst [3]time.Duration
		bad, asked := 0, 0
		for end := time.Now().Add(time.Duration(secs) * time.Second); time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
			s := 1 + asked%slot
			asked += 7
			one, done := context.WithTimeout(context.Background(), 10*time.Second)
			t := time.Now()
			ok, e := n.Inspect(one, alloc(s))
			worst[0] = max(worst[0], time.Since(t))
			t = time.Now()
			_, e2 := g.State(one, alloc(s))
			worst[1] = max(worst[1], time.Since(t))
			t = time.Now()
			e3 := n.SetOfficeAccess(one, list)
			worst[2] = max(worst[2], time.Since(t))
			done()
			if !ok || e != nil || e2 != nil || e3 != nil {
				bad++
				fmt.Println("slot", s, ok, e, e2, e3)
			}
		}
		fmt.Printf("bad=%d inspect=%dms state=%dms access=%dms\n", bad, worst[0].Milliseconds(), worst[1].Milliseconds(), worst[2].Milliseconds())
	case "inspect-all": // as the engine asks for everybody
		for s := 1; s <= slot; s++ {
			if ok, e := n.Inspect(ctx, alloc(s)); !ok || e != nil {
				err = fmt.Errorf("slot %d: %v %v", s, ok, e)
			}
			if _, e := g.State(ctx, alloc(s)); e != nil {
				err = e
			}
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
