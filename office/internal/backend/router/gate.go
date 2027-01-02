//go:build linux

package router

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"syscall"

	"github.com/txehq/OpenClash/office/internal/backend"
	"github.com/txehq/OpenClash/office/internal/numbering"
)

// Gate is backend.Gate: an engineer's interface is in the sets "open" and "portal", in "portal"
// only, or in neither.
//
// It talks to the kernel itself instead of running nft. The lock is held only for the question
// whether the decision still counts and for the one message that carries it out, so an attempt to
// open cannot make one to close wait.
type Gate struct {
	mu sync.Mutex
	// the kernel; tests replace them
	write func(add, del []element) error
	read  func(set string) (map[string]bool, error)
	end   func(ctx context.Context, how func(flow) ending) error
	ports func() Portal
	// the interface is there and someone else made it
	theirs func(iface string) bool
}

// NewGate is the gate of this router. portal says how the portal is set up now.
func NewGate(portal func() Portal) *Gate {
	return &Gate{write: writeElements, read: readElements, end: endFlows, ports: portal}
}

// Set implements backend.Gate.
func (g *Gate) Set(ctx context.Context, a numbering.Alloc, to backend.Access, current func() bool) error {
	if a.Iface == "" {
		return errors.New("this allocation has no network")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := g.change(a, to, current); err != nil {
		return err
	}
	if to == backend.Open {
		return nil
	}
	if g.theirs != nil && g.theirs(a.Iface) {
		return nil // this network was never made, and its addresses are someone else's
	}
	// From here on nothing new gets through. What was open is known to the kernel by its
	// connection entry; without it, neither side's packets belong to anything.
	p := g.ports()
	return g.end(ctx, func(f flow) ending {
		page := f.proto == syscall.IPPROTO_TCP && (f.port == p.Port || f.port == p.HTTPPort)
		name := f.dstPort == 53 && f.port == p.DNS
		switch {
		case !a.CIDR.Contains(f.src) || to == backend.PortalOnly && p.Enabled && (page || name) && f.to == a.Gateway:
			return keep
		case f.proto == syscall.IPPROTO_UDP && f.dstPort == 67:
			return once // a device may renew its address at a closed gate too
		}
		return gone
	})
}

func (g *Gate) change(a numbering.Alloc, to backend.Access, current func() bool) error {
	open, portal := element{"open", a.Iface}, element{"portal", a.Iface}
	// to delete what is not there is an error, so it is added first, in the same transaction
	add, del := []element{open, portal}, []element(nil)
	switch to {
	case backend.Open:
	case backend.PortalOnly:
		del = []element{open}
	case backend.Blocked:
		del = []element{open, portal}
	default:
		return fmt.Errorf("unknown access %d", to)
	}
	nets, err := g.read("gateways")
	switch {
	case errors.Is(err, syscall.ENOENT): // no table: no network has a way out (policy rules, fw4)
		if !current() {
			return backend.ErrStale
		}
		if to != backend.Open {
			return nil
		}
		return errors.New("the gate cannot be opened: the firewall table is missing")
	case err != nil && to != backend.Blocked:
		return fmt.Errorf("read the networks: %w", err)
	case err == nil && !nets[a.Iface]:
		if to == backend.Open {
			return errors.New("the gate cannot be opened: the network does not exist")
		}
		to, del = backend.Blocked, []element{open, portal}
	}
	if err := g.commit(add, del, current); err != nil {
		return err
	}
	now, err := g.state(a)
	if err == nil && now != to {
		if !current() {
			return backend.ErrStale
		}
		err = fmt.Errorf("the gate is %q after it was set to %q", now, to)
	}
	return err
}

func (g *Gate) commit(add, del []element, current func() bool) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !current() {
		return backend.ErrStale
	}
	if err := g.write(add, del); err != nil {
		return fmt.Errorf("change the gate: %w", err)
	}
	return nil
}

// State implements backend.Gate.
func (g *Gate) State(ctx context.Context, a numbering.Alloc) (backend.Access, error) {
	if err := ctx.Err(); err != nil {
		return backend.Blocked, err
	}
	return g.state(a)
}

func (g *Gate) state(a numbering.Alloc) (backend.Access, error) {
	open, err := g.read("open")
	if errors.Is(err, syscall.ENOENT) {
		return backend.Blocked, nil
	}
	if err != nil {
		return backend.Blocked, fmt.Errorf("read the gate: %w", err)
	}
	portal, err := g.read("portal")
	if err != nil {
		return backend.Blocked, fmt.Errorf("read the gate: %w", err)
	}
	switch {
	case open[a.Iface] && portal[a.Iface]:
		return backend.Open, nil
	case open[a.Iface]:
		return backend.Blocked, errors.New("the gate is in a state this program does not make")
	case portal[a.Iface]:
		return backend.PortalOnly, nil
	}
	return backend.Blocked, nil
}
