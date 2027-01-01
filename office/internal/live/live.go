// Package live reads what the router uses now, so that the numbering can refuse a clash.
// It only reads.
package live

import (
	"context"
	"net/netip"
)

// Where says, in words an administrator understands, what uses a value. Dev is the network
// interface, when there is one.
type VLAN struct {
	ID         int
	Where, Dev string
}
type Net struct {
	Prefix     netip.Prefix
	Where, Dev string
	Instance   int // the OpenClash instance whose source list holds it, or 0
}
type Port struct {
	Number int
	Where  string
	Portal bool       // the socket belongs to the user of oc-portal, which nothing else runs as
	Addr   netip.Addr // where it listens; the zero value when that is not known
	UDP    bool
}

// On says whether the port is in use at this address. "::" often takes the IPv4 ones too.
func (p Port) On(a netip.Addr) bool {
	a = a.Unmap()
	return !p.Addr.IsValid() || p.Addr == a || p.Addr.IsUnspecified() && (p.Addr.Is6() || a.Is4())
}

// Mark is a firewall mark in use. A packet mark m hits it when m&Mask == Value.
type Mark struct {
	Value, Mask uint32
	Where       string
}
type Table struct {
	ID    uint32
	Where string
}

// Instance is a configured OpenClash instance, running or not.
type Instance struct {
	Number int
	FakeIP netip.Prefix // zero when it has none
}

type Snapshot struct {
	VLANs     []VLAN
	Nets      []Net
	Ports     []Port
	Marks     []Mark
	Tables    []Table
	Instances []Instance
	// Names are the interfaces called like an engineer's that the office network did not make.
	Names []string
	// Foreign says what else of another owner is where the office network puts something.
	Foreign []string
	// Notes are things of another owner that look like the office network's and disturb nothing.
	Notes []string
	// Connections is the size of the kernel's table of connections, or 0.
	Connections int
}

// Reader is the router's live state. Snapshot must return an error rather than a partial
// answer: the caller refuses to continue when it cannot check.
type Reader interface {
	Snapshot(ctx context.Context) (Snapshot, error)
	// RouterAddrs are the IPv4 addresses of the router itself.
	RouterAddrs() ([]netip.Addr, error)
}

// Static is a Reader with a fixed answer, for tests and the fake daemon.
type Static struct {
	Snap  Snapshot
	Addrs []netip.Addr
	Err   error
}

func (s *Static) Snapshot(context.Context) (Snapshot, error) { return s.Snap, s.Err }
func (s *Static) RouterAddrs() ([]netip.Addr, error)         { return s.Addrs, s.Err }
