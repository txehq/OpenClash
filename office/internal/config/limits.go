package config

import "fmt"

// Limits is how much of the kernel's table of connections the engineers may use. A connection
// through a core takes two entries: the engineer's, and the one the core opens.
type Limits struct {
	Each int // open connections of one engineer
	All  int // entries of all engineers and their cores together
}

// Limits works the numbers out for a table of this size, as far as they are not set.
//
// All is half of the table: the other half is always free of engineers. Each is a sixteenth of that:
// one engineer who takes all they can leaves more than half of what may be open to the others, also when the
// core opens two connections for each of theirs.
func (c Config) Limits(table int) Limits {
	l := Limits{c.MaxConnections, c.MaxConnectionsAll}
	if l.All == 0 {
		l.All = table / 2
	}
	l.All = max(min(l.All, table*3/4), 1024)
	if l.Each == 0 {
		l.Each = l.All / 16
	}
	return l
}

// Core is the same as Each for what the engineer's core opens: more, so that it is the engineer's
// new connection that is refused, and not one the core needs to serve it. Through a SOCKS5 server
// each UDP flow takes two, and a core has some of its own, such as DNS.
func (l Limits) Core() int { return l.Each * 9 / 4 }

// burst is how many of a limit may be new TCP connections at the same moment, before their number a minute
// counts. Nobody's work needs more, and letting in thousands from many engineers at once would keep the
// processor busy that receives everybody's packets.
func burst(limit int) int { return min(limit/2, 1024) }

// Burst and CoreBurst go with Each and Core.
func (l Limits) Burst() int     { return burst(l.Each) }
func (l Limits) CoreBurst() int { return 9 * burst(l.Each) / 4 }

// Open, Short and Spare are the parts of All: open connections, TCP connections that are new or were
// closed in the last two minutes, and what is kept for DNS and the portal.
func (l Limits) Open() int  { return l.All / 2 }
func (l Limits) Short() int { return l.All * 7 / 16 }
func (l Limits) Spare() int { return l.All / 16 }

// What decides how many engineers a table carries is not what is open, but how fast new TCP connections
// come: each stays in Short for shortFor seconds, and takes two entries when it goes through a core.
// perEngineer is how many an engineer at work opens in a second, averaged over two minutes, when all work at once:
// with 4 each, 1 of 22,052 failed for 31 engineers on a table of 262,144, and half of them on one of 65,536.
const (
	shortFor    = 125
	perEngineer = 4
)

// PerSecond is how many new TCP connections all engineers together can open through their cores, for long.
func (l Limits) PerSecond() int { return l.Short() / (2 * shortFor) }

// Notes says what is good to know about a table of connections of this size. 0: not known.
func (c Config) Notes(table int) []Problem {
	if table == 0 {
		return nil
	}
	var out []Problem
	note := func(field, format string, a ...any) {
		out = append(out, Problem{Code: "connections", Field: field, Message: fmt.Sprintf(format, a...), Note: true})
	}
	l := c.Limits(table)
	if c.MaxConnectionsAll > l.All {
		note("max_connections_all", "max_connections_all is %d and the router's table has %d entries: %d are used, so that a quarter stays free of engineers", c.MaxConnectionsAll, table, l.All)
	}
	if good := l.PerSecond() / perEngineer; good < c.MaxEngineers {
		// the smallest power of two that would do with the limits as they are worked out from the table
		size := 1 << 14
		for (Config{}).Limits(size).PerSecond() < c.MaxEngineers*perEngineer {
			size *= 2
		}
		do := fmt.Sprintf("raise net.netfilter.nf_conntrack_max to %d, which takes up to %d MiB of memory", size, size*400/(1<<20)+1)
		if size <= table {
			do = "leave max_connections_all at 0"
		} else if c.MaxConnectionsAll != 0 {
			do += ", and leave max_connections_all at 0"
		}
		note("max_engineers", "the router's table of connections has %d entries: that is good for about %d engineers who work at the same time, and max_engineers is %d. All engineers together can open about %d new TCP connections a second for long, and this counts on %d for each. With more, new connections of engineers fail; nobody else is affected. For %d engineers an administrator can %s",
			table, good, c.MaxEngineers, l.PerSecond(), perEngineer, c.MaxEngineers, do)
	}
	return out
}
