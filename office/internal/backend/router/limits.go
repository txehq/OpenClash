//go:build linux

package router

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/txehq/OpenClash/office/internal/config"
)

// The kernel has one table of connections for the whole router. When it is full, the packets of
// everybody are dropped. So the engineers together, with what their cores open, get a part of it
// (config.Limits), and nobody of them can take all of that.
//
// This is a table of its own because its sets hold an entry a connection: whoever lists the other
// table, as Inspect does, would have to read them.
const limitsTable = "oc_office_limits"

// A connection needs room in two counts:
//
//   - "ct count" counts what is open. The kernel looks each one up when a new one comes, so what
//     ended, in whatever way, is not counted any more. It does not know TCP connections that were
//     closed, and those stay in the kernel's table for two more minutes.
//   - The set "short" has every TCP connection that is new or closing, for two minutes from its
//     last packet; it is full at its size. An entry goes by itself.
//
// The set "counted" says which connections are in the counts. One that is not, because the table was
// made anew while it was open, is counted with its next packet, and is never refused. An entry
// lasts for two minutes without a packet; after that the connection is looked up once more, and the
// kernel does not count the same one twice.
//
// The sets keep their elements when the rules are loaded again. The kernel walks
// the whole list of a count for a new connection, so each count is cut into parts by the number of the
// connection (parts). It spreads them evenly, but not exactly: the first is refused a little below a limit.
const limitRules = `table inet oc_office_limits {
	set each { typeof iifname . ct id; size 16384; flags dynamic; }
	set each_new { type ifname; size 255; flags dynamic; }
	set each_core { typeof meta mark . ct id; size 16384; flags dynamic; }
	set each_core_new { type mark; size 255; flags dynamic; }
	set each_spare { type ifname; size 255; flags dynamic; }
	set each_spare_new { type ifname; size 255; flags dynamic; }
	set together { typeof ct id; size 256; flags dynamic; }
	set short { typeof ct id; size SHORT; flags dynamic,timeout; }
	set spare { typeof ct id; size SPARE; flags dynamic,timeout; }
	set counted { typeof ct id; size COUNTED; flags dynamic,timeout; }

	chain engineers {
		type filter hook prerouting priority mangle - 14; policy accept;
		iifgroup != GROUP accept
		ct status confirmed goto known
		meta l4proto tcp add @each_new { iifname limit rate over EACH_RATE/minute burst EACH_BURST packets } goto full
		add @each { iifname . ct id & EACH_MASK ct count over EACH_PART } goto full
		goto room
	}
	chain cores {
		type filter hook output priority filter - 9; policy accept;
		meta mark != CORES accept
		ct direction reply accept
		ct status confirmed goto known_core
		meta l4proto tcp add @each_core_new { meta mark limit rate over CORE_RATE/minute burst CORE_BURST packets } goto full
		add @each_core { meta mark . ct id & CORE_MASK ct count over CORE_PART } goto full
		goto room
	}
	chain known {
		meta l4proto tcp ct expiration <= 2m update @short { ct id timeout 125s }
		ct id @counted update @counted { ct id timeout 125s } accept
		add @each { iifname . ct id & EACH_MASK ct count over EACH_PART }
		goto again
	}
	chain known_core {
		meta l4proto tcp ct expiration <= 2m update @short { ct id timeout 125s }
		ct id @counted update @counted { ct id timeout 125s } accept
		add @each_core { meta mark . ct id & CORE_MASK ct count over CORE_PART }
		goto again
	}
	chain again {
		add @together { ct id & ALL_MASK ct count over ALL_PART }
		update @counted { ct id timeout 125s }
		accept
	}
	chain room {
		add @together { ct id & ALL_MASK ct count over ALL_PART } goto full
		add @counted { ct id timeout 125s }
		meta l4proto != tcp accept
		add @short { ct id timeout 125s } accept
		goto full
	}
	chain full {
		iifgroup GROUP th dport { 53, 67 } jump last
		iifgroup GROUP tcp dport { 80, 443 } fib daddr type local jump last
		iifgroup GROUP meta l4proto tcp counter reject with tcp reset comment "over the limit"
		iifgroup GROUP counter drop comment "over the limit"
		counter reject comment "a core over the limit"
	}
	chain last {
		add @each_spare_new { iifname limit rate over 240/minute burst 120 packets } return
		add @each_spare { iifname ct count over 120 } return
		add @counted { ct id timeout 125s }
		add @spare { ct id timeout 185s } counter accept comment "DNS and the portal over the limit"
	}
}
`

// parts says into how many parts a count is cut, a power of two: so many that one has less than twice
// size connections, but from least to 64 times least.
func parts(count, size, least int) int {
	n := least
	for n < 64*least && count/n >= 2*size {
		n *= 2
	}
	return n
}

// limitsScript makes the table. fresh throws the counts away, which changed numbers need.
func limitsScript(mark uint32, l config.Limits, fresh bool) string {
	// each engineer's in parts of 512 and more, everybody's together in 64 to 256 parts
	each, core, all := parts(l.Each, 512, 1), parts(l.Core(), 512, 1), min(parts(l.Open(), 256, 64), 256)
	r := strings.NewReplacer(
		"CORES", fmt.Sprintf("%#x-%#x", mark|coreBit|1, mark|coreBit+maxSlot),
		"GROUP", fmt.Sprint(linkGroup), "COUNTED", fmt.Sprint(l.All),
		"SHORT", fmt.Sprint(l.Short()), "SPARE", fmt.Sprint(l.Spare()), "ALL_PART", fmt.Sprint(l.Open()/all), "ALL_MASK", fmt.Sprintf("%#x", all-1),
		"EACH_PART", fmt.Sprint(l.Each/each), "EACH_MASK", fmt.Sprintf("%#x", each-1), "EACH_BURST", fmt.Sprint(l.Burst()), "EACH_RATE", fmt.Sprint(l.Each/4),
		"CORE_PART", fmt.Sprint(l.Core()/core), "CORE_MASK", fmt.Sprintf("%#x", core-1), "CORE_BURST", fmt.Sprint(l.CoreBurst()), "CORE_RATE", fmt.Sprint(l.Core()/4),
	)
	head := "add table inet " + limitsTable + " { comment \"" + limitsComment(l) + "\"; }\n"
	if fresh {
		return head + "delete table inet " + limitsTable + "\n" + head + r.Replace(limitRules)
	}
	return head + "flush table inet " + limitsTable + "\n" + r.Replace(limitRules)
}

// limitsComment has the numbers the sets were made with. The sets, and each entry in them, keep those.
func limitsComment(l config.Limits) string {
	return fmt.Sprintf("%s: %d each, %d together", madeBy, l.Each, l.All)
}

// limits are the numbers for this router, now.
func (n *Network) limits() (config.Limits, error) {
	b, err := os.ReadFile(filepath.Join(n.ProcDir, "netfilter", "nf_conntrack_max"))
	if err != nil {
		return config.Limits{}, fmt.Errorf("read the size of the connection table: %w", err)
	}
	size, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		return config.Limits{}, fmt.Errorf("read the size of the connection table: %w", err)
	}
	c, _, err := config.Load(filepath.Join(n.ConfigDir, "oc-office"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return config.Limits{}, err
	}
	return c.Limits(size), nil
}

// ensureTables makes both tables, or gives those that exist their rules, in one step: there is no
// moment with one and without the other. What is right already is not touched.
func (n *Network) ensureTables(ctx context.Context, a alloc, p Portal) error {
	l, err := n.limits()
	if err != nil {
		return err
	}
	rules, caps := script(base(a), p), limitsScript(base(a), l, false)
	before, err := n.listed(ctx, table)
	if err != nil {
		return err
	}
	beforeCaps, err := n.listed(ctx, limitsTable)
	if err != nil {
		return err
	}
	asked, all := map[string]string{}, ""
	if !n.tableRight(table, rules, before) {
		asked[table], all = rules, rules
		// the rules name an object that the nft command cannot make
		if before == "" {
			if _, err := n.run(ctx, strings.SplitAfter(rules, "\n")[0], "nft", "-f", "-"); err != nil {
				return err
			}
		}
		if err := n.noOffload(); err != nil {
			return fmt.Errorf("prepare the firewall table: %w", err)
		}
		if before == "" && len(n.office) > 0 {
			all += "add element inet " + table + " office { " + strings.Join(n.office, ", ") + " }\n"
		}
	}
	try := []string{all}
	if !n.tableRight(limitsTable, caps, beforeCaps) {
		asked[limitsTable] = caps
		// with the same numbers only the rules are loaded: everybody stays counted
		try = []string{all + caps, all + limitsScript(base(a), l, true)}
		if beforeCaps != "" && !strings.Contains(beforeCaps, `"`+limitsComment(l)+`"`) {
			try = try[1:]
		}
	}
	if len(asked) == 0 {
		return nil
	}
	for _, s := range try {
		var c *commandError
		if _, err = n.run(ctx, s, "nft", "-f", "-"); err == nil || ctx.Err() != nil || !errors.As(err, &c) {
			break
		}
	}
	if err != nil {
		return err
	}
	for _, name := range sortedKeys(asked) { // what was asked for, and how nft lists the result
		l, err := n.listed(ctx, name)
		if err != nil {
			return err
		}
		b, err := json.Marshal(fingerprint{sum(asked[name]), sum(l)})
		if err != nil {
			return err
		}
		if err := writeFile(filepath.Join(n.RunDir, name+".json"), string(b)); err != nil {
			return err
		}
	}
	return nil
}

// forgetCounts removes what counts the new connections of an engineer who is removed. The kernel itself
// removes a count of open ones when the last has ended.
func (n *Network) forgetCounts(ctx context.Context, a alloc) error {
	if l, err := n.listed(ctx, limitsTable); err != nil || !ourTable(l) {
		return err
	}
	for set, key := range map[string]string{"each_new": a.Iface, "each_spare_new": a.Iface,
		"each_core_new": fmt.Sprintf("%#x", a.Mark|coreBit)} {
		if _, err := n.run(ctx, "", "nft", "delete", "element", "inet", limitsTable, set, "{ "+key+" }"); err != nil && !isAbsent(err) {
			return err
		}
	}
	return nil
}
