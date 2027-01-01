//go:build linux

package live

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/txehq/OpenClash/office/internal/config"
)

// Router reads the running system: links, addresses, routes and policy rules over netlink,
// listening ports from /proc, marks from "nft list ruleset", and the UCI files.
type Router struct {
	ConfigDir  string // /etc/config
	ProcDir    string // /proc
	PortalUser string // whose sockets are the portal's
	NFT        string // the nft command; empty skips it (no firewall4)
}

// NewRouter is the Reader of the daemon.
func NewRouter() *Router {
	r := &Router{ConfigDir: "/etc/config", ProcDir: "/proc", PortalUser: "ocportal"}
	if p, err := exec.LookPath("nft"); err == nil {
		r.NFT = p
	}
	return r
}

// RouterAddrs implements Reader.
func (r *Router) RouterAddrs() ([]netip.Addr, error) {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return nil, err
	}
	var out []netip.Addr
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok {
			if ip, ok := netip.AddrFromSlice(n.IP.To4()); ok {
				out = append(out, ip)
			}
		}
	}
	return out, nil
}

// Snapshot implements Reader.
func (r *Router) Snapshot(ctx context.Context) (Snapshot, error) {
	var snap Snapshot
	c, _, err := config.Load(filepath.Join(r.ConfigDir, "oc-office"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return snap, err
	}
	own := OfficeNumbers{Marks: []uint32{c.MarkBase}, Nets: []netip.Prefix{c.CIDRBase}}
	names, err := readLinks(&snap, &own)
	if err != nil {
		return snap, fmt.Errorf("read the network interfaces: %w", err)
	}
	if err := readRoutes(&snap, names, own); err != nil {
		return snap, fmt.Errorf("read the routes: %w", err)
	}
	if err := readPolicyRules(&snap, own); err != nil {
		return snap, fmt.Errorf("read the policy rules: %w", err)
	}
	portal := ""
	if u, err := user.Lookup(r.PortalUser); err == nil && u.Uid != "0" {
		portal = u.Uid
	}
	for _, f := range []string{"tcp", "tcp6", "udp", "udp6"} {
		if err := readPorts(&snap, filepath.Join(r.ProcDir, "net", f), f, portal); err != nil {
			return snap, fmt.Errorf("read the open ports: %w", err)
		}
	}
	if b, err := os.ReadFile(filepath.Join(r.ProcDir, "sys/net/netfilter/nf_conntrack_max")); err == nil {
		snap.Connections, _ = strconv.Atoi(strings.TrimSpace(string(b)))
	}
	if err := readUCI(r.ConfigDir, &snap); err != nil {
		return snap, err
	}
	if r.NFT != "" {
		out, err := exec.CommandContext(ctx, r.NFT, "-t", "list", "ruleset").Output()
		if err != nil {
			return snap, fmt.Errorf("read the firewall rules: %w", err)
		}
		if nftNeedsSets.Match(out) {
			if out, err = exec.CommandContext(ctx, r.NFT, "list", "ruleset").Output(); err != nil {
				return snap, fmt.Errorf("read the firewall sets: %w", err)
			}
		}
		if err := parseMarks(&snap, string(out)); err != nil {
			return snap, err
		}
	}
	return snap, nil
}

// readLinks also adds the networks of our own interfaces to own.
func readLinks(snap *Snapshot, own *OfficeNumbers) (map[int]string, error) {
	msgs, err := dump(syscall.RTM_GETLINK)
	if err != nil {
		return nil, err
	}
	names, made := map[int]string{}, map[string]bool{}
	for _, m := range msgs {
		if m.Header.Type != syscall.RTM_NEWLINK || len(m.Data) < syscall.SizeofIfInfomsg {
			continue
		}
		index := int(int32(binary.NativeEndian.Uint32(m.Data[4:8])))
		attrs := parseAttrs(m.Data[syscall.SizeofIfInfomsg:])
		name := strings.TrimRight(string(attrs[syscall.IFLA_IFNAME]), "\x00")
		names[index] = name
		if strings.HasPrefix(name, "oceng") {
			g := attrs[iflaGroup]
			if made[name] = len(g) == 4 && binary.NativeEndian.Uint32(g) == OfficeLinkGroup; !made[name] {
				snap.Names = append(snap.Names, name)
			}
		}
		info := parseAttrs(attrs[syscall.IFLA_LINKINFO])
		const kind, data, vlanID = 1, 2, 1 // IFLA_INFO_KIND, IFLA_INFO_DATA, IFLA_VLAN_ID
		if strings.TrimRight(string(info[kind]), "\x00") == "vlan" {
			if id := parseAttrs(info[data])[vlanID]; len(id) >= 2 {
				snap.VLANs = append(snap.VLANs, VLAN{int(binary.NativeEndian.Uint16(id)), "interface " + name, name})
			}
		}
	}
	ifs, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	for _, i := range ifs {
		addrs, err := i.Addrs()
		if err != nil {
			return nil, err
		}
		for _, a := range addrs {
			addNet(snap, a.String(), "", "interface "+i.Name, i.Name)
			if p, err := netip.ParsePrefix(a.String()); err == nil && made[i.Name] && p.Addr().Is4() {
				own.Nets = append(own.Nets, p.Masked())
			}
		}
	}
	return names, nil
}

func readRoutes(snap *Snapshot, names map[int]string, own OfficeNumbers) error {
	msgs, err := dump(syscall.RTM_GETROUTE)
	if err != nil {
		return err
	}
	for _, m := range msgs {
		if m.Header.Type != syscall.RTM_NEWROUTE || len(m.Data) < syscall.SizeofRtMsg {
			continue
		}
		family, bits, table, kind := m.Data[0], int(m.Data[1]), uint32(m.Data[4]), m.Data[7]
		if family != syscall.AF_INET {
			continue
		}
		attrs := parseAttrs(m.Data[syscall.SizeofRtMsg:])
		if t := attrs[syscall.RTA_TABLE]; len(t) == 4 {
			table = binary.NativeEndian.Uint32(t)
		}
		dev, dst := "", netip.Prefix{}
		if o := attrs[syscall.RTA_OIF]; len(o) == 4 {
			dev = names[int(binary.NativeEndian.Uint32(o))]
		}
		if a, ok := netip.AddrFromSlice(attrs[syscall.RTA_DST]); ok {
			dst = netip.PrefixFrom(a, bits).Masked()
		}
		if m.Data[5] == OfficeRuleProtocol && own.Route(table, map[byte]string{syscall.RTN_LOCAL: "local", syscall.RTN_THROW: "throw"}[kind], dev, dst, moreRoute(m.Data, attrs)) {
			continue // ours
		}
		if table != syscall.RT_TABLE_MAIN && table != syscall.RT_TABLE_LOCAL {
			snap.Tables = append(snap.Tables, Table{table, fmt.Sprintf("route table %d", table)})
		}
		// a throw or unreachable route sends no traffic anywhere, and the default route
		// covers everything: neither is a clash
		if kind != syscall.RTN_UNICAST || bits == 0 {
			continue
		}
		if dst.IsValid() {
			snap.Nets = append(snap.Nets, Net{Prefix: dst, Where: fmt.Sprintf("the route %s on %s", dst, dev), Dev: dev})
		}
	}
	return nil
}

// moreRoute says whether a route (struct rtmsg and RTA_*) has anything that the two of an engineer's table never have.
func moreRoute(data []byte, attrs map[int][]byte) bool {
	scope := byte(syscall.RT_SCOPE_UNIVERSE)
	if data[7] == syscall.RTN_LOCAL {
		scope = syscall.RT_SCOPE_HOST
	}
	more := data[2] != 0 || data[3] != 0 || data[6] != scope // a source, a TOS
	for k := range attrs {
		more = more || !slices.Contains([]int{syscall.RTA_TABLE, syscall.RTA_DST, syscall.RTA_OIF}, k)
	}
	return more
}

const iflaGroup = 27 // IFLA_GROUP

// officeRule reads a policy rule in the kernel's form (struct fib_rule_hdr and FRA_*).
func officeRule(data []byte, table uint32) OfficeRule {
	const dst, iif, prio, mark, noShort, tab, mask, proto, invert = 1, 3, 6, 10, 14, 15, 16, 21, 2
	attrs := parseAttrs(data[syscall.SizeofRtMsg:])
	num := func(k int) uint32 {
		if v := attrs[k]; len(v) == 4 {
			return binary.NativeEndian.Uint32(v)
		}
		return 0
	}
	r := OfficeRule{Priority: int(num(prio)), Iif: strings.TrimRight(string(attrs[iif]), "\x00"), Mark: num(mark), Table: table, Prohibit: data[7] == 8}
	if a, ok := netip.AddrFromSlice(attrs[dst]); ok {
		r.Dst = netip.PrefixFrom(a, int(data[1]))
	}
	r.More = data[0] != syscall.AF_INET || data[2] != 0 || data[3] != 0 || data[7] != 1 && data[7] != 8 || binary.NativeEndian.Uint32(data[8:12])&invert != 0 ||
		attrs[mask] != nil && num(mask) != 0xffffffff || attrs[noShort] != nil && num(noShort) != 0xffffffff
	for k := range attrs {
		r.More = r.More || !slices.Contains([]int{dst, iif, prio, mark, noShort, tab, mask, proto}, k)
	}
	return r
}

func readPolicyRules(snap *Snapshot, own OfficeNumbers) error {
	msgs, err := dump(syscall.RTM_GETRULE)
	if err != nil {
		return err
	}
	const tableAttr, markAttr, maskAttr, protoAttr = 15, 10, 16, 21 // FRA_TABLE, _FWMARK, _FWMASK, _PROTOCOL
	for _, m := range msgs {
		if m.Header.Type != syscall.RTM_NEWRULE || len(m.Data) < syscall.SizeofRtMsg {
			continue
		}
		attrs := parseAttrs(m.Data[syscall.SizeofRtMsg:])
		table := uint32(m.Data[4])
		if t := attrs[tableAttr]; len(t) == 4 {
			table = binary.NativeEndian.Uint32(t)
		}
		if p := attrs[protoAttr]; len(p) == 1 && p[0] == OfficeRuleProtocol {
			r := officeRule(m.Data, table)
			if own.Rule(r) {
				continue // ours
			}
			snap.Notes = append(snap.Notes, fmt.Sprintf("the policy rule with priority %d has the protocol number of the office network, %d, and is not one of its rules: it is left as it is", r.Priority, OfficeRuleProtocol))
		}
		if table != 0 && (table < syscall.RT_TABLE_DEFAULT || table > syscall.RT_TABLE_LOCAL) {
			snap.Tables = append(snap.Tables, Table{table, fmt.Sprintf("a policy rule for route table %d", table)})
		}
		if v := attrs[markAttr]; len(v) == 4 {
			mark, mask := binary.NativeEndian.Uint32(v), uint32(0xffffffff)
			if k := attrs[maskAttr]; len(k) == 4 {
				mask = binary.NativeEndian.Uint32(k)
			}
			if mask != 0 {
				snap.Marks = append(snap.Marks, Mark{mark, mask, fmt.Sprintf("a policy rule for mark %#x", mark)})
			}
		}
	}
	return nil
}

// dump asks the kernel for every object of one kind, IPv4 and IPv6 (AF_UNSPEC).
func dump(kind int) ([]syscall.NetlinkMessage, error) {
	rib, err := syscall.NetlinkRIB(kind, syscall.AF_UNSPEC)
	if err != nil {
		return nil, err
	}
	return syscall.ParseNetlinkMessage(rib)
}

// parseAttrs splits netlink attributes: length and type, 2 bytes each, then the value,
// padded to 4 bytes.
func parseAttrs(b []byte) map[int][]byte {
	out := map[int][]byte{}
	for len(b) >= 4 {
		n := int(binary.NativeEndian.Uint16(b))
		if n < 4 || n > len(b) {
			break
		}
		out[int(binary.NativeEndian.Uint16(b[2:])&0x3fff)] = b[4:n]
		if n = (n + 3) &^ 3; n > len(b) {
			break
		}
		b = b[n:]
	}
	return out
}

func readPorts(snap *Snapshot, path, proto, portal string) error {
	f, err := os.Open(path)
	if os.IsNotExist(err) {
		return nil // no IPv6
	}
	if err != nil {
		return err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		w := strings.Fields(sc.Text())
		// 0A is LISTEN; a UDP socket that only receives is 07
		if len(w) < 4 || !(strings.HasPrefix(proto, "tcp") && w[3] == "0A" || strings.HasPrefix(proto, "udp") && w[3] == "07") {
			continue
		}
		addr, hex, _ := strings.Cut(w[1], ":")
		if p, err := strconv.ParseUint(hex, 16, 16); err == nil {
			snap.Ports = append(snap.Ports, Port{Number: int(p), Where: "a running program (" + strings.TrimSuffix(proto, "6") + ")",
				Portal: portal != "" && len(w) > 7 && w[7] == portal, Addr: procAddr(addr), UDP: strings.HasPrefix(proto, "udp")})
		}
	}
	return sc.Err()
}

// procAddr reads an address of /proc/net: words of 4 bytes, each printed as a number of this machine.
func procAddr(s string) netip.Addr {
	var b []byte
	for ; len(s) >= 8; s = s[8:] {
		n, err := strconv.ParseUint(s[:8], 16, 32)
		if err != nil {
			return netip.Addr{}
		}
		b = binary.NativeEndian.AppendUint32(b, uint32(n))
	}
	a, _ := netip.AddrFromSlice(b)
	return a.Unmap()
}

// The terse listing leaves out what named sets and maps hold; when one holds marks, or a rule
// compares a mark with one, parseMarks needs the full listing.
var (
	nftNeedsSets = regexp.MustCompile(`(?m)^\s*type(?:of)? .*\bmark\b|\b(?:meta|ct) mark\b.*@`)
	nftQuoted    = regexp.MustCompile(`"[^"\n]*"`)
	nftWrapped   = regexp.MustCompile(`,[ \t]*\n\s*`)
	nftBlock     = regexp.MustCompile(`^(set|map|flowtable|meter) (\S+) \{$`)
	nftElements  = regexp.MustCompile(`^elements = \{(.*)\}$`)
	nftType      = regexp.MustCompile(`^type(?:of)? `)
	nftMarkWord  = regexp.MustCompile(`\bmark\b`)
	nftMark      = regexp.MustCompile(`\b(?:meta|ct) mark\b`)
	// what follows "meta mark": a mask, then a value, a range, a list or a named set
	nftMask   = regexp.MustCompile(`^ (?:&|and) (0x[0-9a-f]+)`)
	nftBits   = regexp.MustCompile(`^ (?:\||\^|or|xor) (0x[0-9a-f]+)`)
	nftValue  = regexp.MustCompile(`^ (?:(?:set|==|!=) )?(0x[0-9a-f]+)(?:-(0x[0-9a-f]+)|/([0-9]+))?`)
	nftDirect = regexp.MustCompile(`^ (?:(?:==|!=|vmap) )?\{`)
	nftList   = regexp.MustCompile(`\{([^}]*)\}`)
	nftRef    = regexp.MustCompile(`@([\w./\\-]+)(,?)`)
	nftHex    = regexp.MustCompile(`\b(0x[0-9a-f]+)(?:-(0x[0-9a-f]+)|/([0-9]+))?`)
)

// addMarks adds one mark, the range from-to, or from/bits, which is how nft prints a range
// that is one block. What is no number cannot come here.
func addMarks(snap *Snapshot, mask, from, to, bits string) {
	m := uint64(0xffffffff)
	if mask != "" {
		var err error
		if m, err = strconv.ParseUint(mask, 0, 32); err != nil || m == 0 {
			return
		}
	}
	a, err := strconv.ParseUint(from, 0, 32)
	if err != nil {
		return
	}
	if n, err := strconv.Atoi(bits); err == nil && n <= 32 {
		m &= 0xffffffff << (32 - n) & 0xffffffff
		snap.Marks = append(snap.Marks, Mark{uint32(a & m), uint32(m), fmt.Sprintf("a firewall rule with marks %#x/%d", a, n)})
		return
	}
	if to == "" {
		if a != 0 {
			snap.Marks = append(snap.Marks, Mark{uint32(a), uint32(m), fmt.Sprintf("a firewall rule with mark %#x", a)})
		}
		return
	}
	b, err := strconv.ParseUint(to, 0, 32)
	if err != nil {
		return
	}
	for v := a; v <= b; { // a range is a few blocks with a common start
		size := uint64(1)
		for v&size == 0 && size < 1<<32 && v+2*size-1 <= b {
			size *= 2
		}
		snap.Marks = append(snap.Marks, Mark{uint32(v), uint32(m &^ (size - 1)), fmt.Sprintf("a firewall rule with marks %#x-%#x", a, b)})
		v += size
	}
}

// nftSet is a declared set or map, or several of one name in different tables.
type nftSet struct {
	marks    bool // its keys or values are marks
	elements string
}

// readSets finds the declared sets and maps. What holds marks must be readable.
func readSets(lines []string) (map[string]*nftSet, error) {
	sets := map[string]*nftSet{}
	for i := 0; i < len(lines); i++ {
		m := nftBlock.FindStringSubmatch(strings.TrimSpace(lines[i]))
		if m == nil {
			continue
		}
		name, typed, marks, elements := m[2], m[1] == "flowtable", false, ""
		for i++; i < len(lines) && strings.TrimSpace(lines[i]) != "}"; i++ {
			l := strings.TrimSpace(lines[i])
			if nftType.MatchString(l) {
				typed, marks = true, nftMarkWord.MatchString(l)
			}
			if el := nftElements.FindStringSubmatch(l); el != nil {
				elements = el[1]
			} else if strings.HasPrefix(l, "elements") {
				return nil, fmt.Errorf("the elements of the firewall set %s cannot be read", name)
			}
		}
		if !typed {
			return nil, fmt.Errorf("the firewall set %s has no type that can be read", name)
		}
		if marks && !allMarks(elements) {
			return nil, fmt.Errorf("the firewall set %s holds a mark that cannot be read", name)
		}
		if sets[name] == nil {
			sets[name] = &nftSet{}
		}
		if marks {
			sets[name].marks = true
			sets[name].elements += "," + elements
		}
	}
	return sets, nil
}

// allMarks says that each element has a number. A mark can also be shown as a name.
func allMarks(elements string) bool {
	for _, el := range strings.Split(elements, ",") {
		el = strings.TrimSpace(el)
		if el != "" && !strings.HasPrefix(el, "*") && !nftHex.MatchString(el) {
			return false
		}
	}
	return true
}

// withoutOurs drops what this feature has put into the firewall: its own table, and its rules in
// that of firewall4. They compare marks with masks that cover every free slot.
// Without our comment a table of that name is someone else's, and foreign names it.
func withoutOurs(ruleset string) (rest string, foreign []string) {
	var out []string
	ours := false
	lines := strings.Split(ruleset, "\n")
	for i, line := range lines {
		name := strings.TrimSuffix(strings.TrimPrefix(line, "table "), " {")
		switch {
		case line == "table inet oc_office {" || line == "table inet oc_office_limits {":
			if ours = i+1 < len(lines) && strings.HasPrefix(lines[i+1], "\tcomment \"made by openclash-office"); !ours {
				foreign = append(foreign, "the firewall table "+name)
				out = append(out, line)
			}
		case ours:
			ours = line != "}"
		case !strings.Contains(line, ` comment "oc-office`):
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n"), foreign
}

// parseMarks adds every mark that a firewall rule or set names. It is an error when one
// cannot be told: a mark in use must not be given to an engineer.
func parseMarks(snap *Snapshot, ruleset string) error {
	ruleset, snap.Foreign = withoutOurs(ruleset)
	ruleset = nftWrapped.ReplaceAllString(nftQuoted.ReplaceAllString(ruleset, `""`), ", ")
	lines := strings.Split(ruleset, "\n")
	sets, err := readSets(lines)
	if err != nil {
		return err
	}
	addAll := func(mask, values string) {
		for _, v := range nftHex.FindAllStringSubmatch(values, -1) {
			addMarks(snap, mask, v[1], v[2], v[3])
		}
	}
	for _, s := range sets {
		addAll("", s.elements)
	}
	for _, line := range lines {
		at := nftMark.FindAllStringIndex(line, -1)
		for i, m := range at {
			end := len(line)
			if i+1 < len(at) {
				end = at[i+1][0]
			}
			rest, mask := strings.NewReplacer("(", "", ")", "").Replace(line[m[1]:end]), ""
			if k := nftMask.FindStringSubmatch(rest); k != nil {
				mask, rest = k[1], rest[len(k[0]):]
			}
			if b := nftBits.FindStringSubmatch(rest); b != nil {
				addMarks(snap, b[1], b[1], "", "") // every packet gets these bits
			}
			if v := nftValue.FindStringSubmatch(rest); v != nil {
				addMarks(snap, mask, v[1], v[2], v[3])
			}
			direct := nftDirect.MatchString(rest)
			for _, l := range nftList.FindAllStringSubmatch(rest, -1) {
				if direct && !allMarks(l[1]) {
					return errors.New("a firewall rule names a mark that cannot be read")
				}
				direct = false
				addAll(mask, l[1])
			}
			for _, r := range nftRef.FindAllStringSubmatch(rest, -1) {
				if r[2] != "" {
					continue // a piece of the packet, such as @nh,96,32
				}
				s := sets[r[1]]
				if s == nil {
					return fmt.Errorf("a firewall rule compares a mark with the set %s, which cannot be found", r[1])
				}
				if mask != "" {
					addAll(mask, s.elements)
				}
			}
		}
	}
	return nil
}
