package portal

import (
	"net"
	"net/netip"
	"sync"
	"time"
)

const (
	signInsPerMinute = 30 // from one network, sign-in and callback together, without those refused at sight
	atOncePerNet     = 8  // requests from one network that are being answered
	changesPerNet    = 2  // changes of rules, which the daemon finishes even when the browser has gone
	connsPerNet      = 32
	connsInAll       = 256
)

// network is what is counted: the /24 of an IPv4 client, which is one engineer's whole
// network, and the /64 of an IPv6 client.
func network(remote string) netip.Prefix {
	a, err := netip.ParseAddrPort(remote)
	if err != nil {
		return netip.Prefix{}
	}
	ip, bits := a.Addr().Unmap().WithZone(""), 64
	if ip.Is4() {
		bits = 24
	}
	p, _ := ip.Prefix(bits)
	return p
}

// attempts counts sign-in attempts in windows of a minute.
type attempts struct {
	now func() time.Time

	mu    sync.Mutex
	since time.Time
	n     map[netip.Prefix]int
}

func (a *attempts) allow(k netip.Prefix) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if now := a.now(); a.n == nil || now.Sub(a.since) >= time.Minute || now.Before(a.since) {
		a.since, a.n = now, map[netip.Prefix]int{}
	}
	a.n[k]++
	return a.n[k] <= signInsPerMinute
}

// places counts what one network has open at the moment.
type places struct {
	perNet, inAll int

	mu  sync.Mutex
	n   map[netip.Prefix]int
	all int
}

// take returns nil when there is no place left, and otherwise the function that gives it back.
func (p *places) take(k netip.Prefix) (free func()) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.n[k] >= p.perNet || p.inAll > 0 && p.all >= p.inAll {
		return nil
	}
	if p.n == nil {
		p.n = map[netip.Prefix]int{}
	}
	p.n[k]++
	p.all++
	return sync.OnceFunc(func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		p.all--
		if p.n[k]--; p.n[k] == 0 {
			delete(p.n, k)
		}
	})
}

// limited closes a connection at once when its network, or everyone, has too many.
type limited struct {
	net.Listener
	places *places
}

type limitedConn struct {
	net.Conn
	free func()
}

func (l limited) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		if free := l.places.take(network(c.RemoteAddr().String())); free != nil {
			return limitedConn{c, free}, nil
		}
		c.Close()
	}
}

func (c limitedConn) Close() error {
	defer c.free()
	return c.Conn.Close()
}
