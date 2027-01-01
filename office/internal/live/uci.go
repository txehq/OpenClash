package live

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/txehq/OpenClash/office/internal/uci"
)

// readUCI adds what is configured but may not be up: VLANs, networks and routes of
// /etc/config/network, and ports, marks, source ranges and fake-IP ranges of every
// OpenClash instance.
func readUCI(dir string, snap *Snapshot) error {
	sections, err := uci.Load(filepath.Join(dir, "network"))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	for _, s := range sections {
		name := s.Name
		if name == "" {
			name = s.Type
		}
		where := "network configuration " + name
		dev := s.Get("name", s.Get("device", s.Get("ifname", "")))
		switch s.Type {
		case "device":
			if t := s.Get("type", ""); t == "8021q" || t == "8021ad" {
				addVLAN(snap, s.Get("vid", ""), where, dev)
			}
		case "bridge-vlan", "switch_vlan":
			addVLAN(snap, s.Get("vlan", ""), where, "")
			addVLAN(snap, s.Get("vid", ""), where, "")
		case "interface":
			for _, d := range strings.Fields(dev) {
				if i := strings.LastIndexByte(d, '.'); i > 0 {
					addVLAN(snap, d[i+1:], where, d)
				}
			}
			for _, a := range s.Values("ipaddr") {
				addNet(snap, a, s.Get("netmask", ""), where, dev)
			}
			addTable(snap, s.Get("ip4table", ""), where)
		case "route":
			addNet(snap, s.Get("target", ""), s.Get("netmask", ""), where, "")
			addTable(snap, s.Get("table", ""), where)
		case "rule":
			addTable(snap, s.Get("lookup", ""), where)
			if v := s.Get("mark", ""); v != "" {
				value, mask, _ := strings.Cut(v, "/")
				m, err1 := strconv.ParseUint(value, 0, 32)
				k, err2 := strconv.ParseUint(mask, 0, 32)
				if err2 != nil {
					k = 0xffffffff
				}
				if err1 == nil {
					snap.Marks = append(snap.Marks, Mark{uint32(m), uint32(k), where})
				}
			}
		}
	}
	return readInstances(dir, snap)
}

func addVLAN(snap *Snapshot, v, where, dev string) {
	if n, err := strconv.Atoi(v); err == nil && n > 0 && n < 4095 {
		snap.VLANs = append(snap.VLANs, VLAN{n, where, dev})
	}
}

func addTable(snap *Snapshot, v, where string) {
	if n, err := strconv.ParseUint(v, 0, 32); err == nil {
		snap.Tables = append(snap.Tables, Table{uint32(n), where})
	}
}

func addNet(snap *Snapshot, addr, mask, where, dev string) {
	p, err := netip.ParsePrefix(addr)
	if err != nil {
		a, err := netip.ParseAddr(addr)
		if err != nil || !a.Is4() {
			return
		}
		bits := 32
		if m := net.ParseIP(mask).To4(); m != nil {
			bits, _ = net.IPMask(m).Size()
		}
		p = netip.PrefixFrom(a, bits)
	}
	if p.Addr().Is4() && p.Bits() > 0 {
		snap.Nets = append(snap.Nets, Net{Prefix: p.Masked(), Where: where, Dev: dev})
	}
}

var instanceFile = regexp.MustCompile(`^openclash(?:_([1-9][0-9]*))?$`)

// instanceMark is luci-app-openclash's mark and route table of instances 1 to 9.
func instanceMark(n int) uint32 { return uint32(0x162 + n - 1) }

// fakeIPLine finds the key outside comments; the value may be missing or an alias.
var fakeIPLine = regexp.MustCompile(`(?m)^[^#\n]*?\bfake-ip-range['"]?[ \t]*:[ \t]*['"]?([^\s'"#,}]*)`)

var (
	escapedKey = regexp.MustCompile(`"([^"\\\n]*\\(?:[^"\\\n]|\\.)*)"[ \t]*:`)
	fakeIPKey  = regexp.MustCompile(`fake-ip-range(?:[^6]|$)`)
)

// withoutComments removes YAML comments. A # starts one at the beginning of a line or after
// a space, outside quotes. A quote counts where a text can begin, not inside a word.
func withoutComments(b []byte) []byte {
	var out []byte
	for _, line := range bytes.SplitAfter(b, []byte("\n")) {
		quote, begins := byte(0), true // begins: a text can begin here
	scan:
		for i := 0; i < len(line); i++ {
			c := line[i]
			switch {
			case quote != 0:
				if c == '\\' && quote == '"' || c == '\'' && quote == c && i+1 < len(line) && line[i+1] == c {
					i++ // the next one is part of the text: \" or ''
				} else if c == quote {
					quote, begins = 0, false
				}
			case c == '#' && (i == 0 || line[i-1] == ' ' || line[i-1] == '\t'):
				line = append(bytes.Clone(line[:i]), '\n')
				break scan
			case (c == '"' || c == '\'') && begins:
				quote = c
			case c != ' ' && c != '\t':
				begins = strings.IndexByte(":,[{-?", c) >= 0
			}
		}
		out = append(out, line...)
	}
	return out
}

// profileFakeIP is the range a profile names, or luci-app-openclash's default. It is an error
// when there is more than one answer or none that can be read.
func profileFakeIP(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	b = withoutComments(b)
	// the key anywhere the pattern did not read it, such as twice in a line: do not guess
	if len(fakeIPKey.FindAll(b, -1)) != len(fakeIPLine.FindAll(b, -1)) {
		return "", errors.New("fake-ip-range is written in a way that is not understood")
	}
	for _, m := range escapedKey.FindAllSubmatch(b, -1) {
		// YAML's \x, \u and \U are Go's; a key with any other escape is not this one
		if k, err := strconv.Unquote(string(m[0][:len(m[1])+2])); err == nil && k == "fake-ip-range" {
			return "", errors.New("fake-ip-range is written in a way that is not understood")
		}
	}
	out := ""
	for _, m := range fakeIPLine.FindAllSubmatch(b, -1) {
		v := string(m[1])
		if _, err := netip.ParsePrefix(v); err != nil || out != "" && out != v {
			return "", errors.New("fake-ip-range is not one plain range")
		}
		out = v
	}
	if out == "" {
		out = "198.18.0.1/16"
	}
	return out, nil
}

func readInstances(dir string, snap *Snapshot) error {
	files, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	for _, f := range files {
		m := instanceFile.FindStringSubmatch(f.Name())
		if m == nil {
			continue
		}
		n := 1
		if m[1] != "" {
			if n, err = strconv.Atoi(m[1]); err != nil {
				continue
			}
		}
		sections, err := uci.Load(filepath.Join(dir, f.Name()))
		if err != nil {
			return err
		}
		inst := Instance{Number: n}
		where := fmt.Sprintf("OpenClash instance %d", n)
		for _, s := range sections {
			if s.Name != "config" {
				continue
			}
			for _, key := range []string{"proxy_port", "tproxy_port", "mixed_port", "socks_port", "http_port", "dns_port", "cn_port"} {
				if p, err := strconv.Atoi(s.Get(key, "")); err == nil {
					snap.Ports = append(snap.Ports, Port{Number: p, Where: where})
				}
			}
			def := ""
			switch {
			case n == 1:
				def = "198.18.0.1/16"
			case n <= 9:
				def = fmt.Sprintf("198.19.%d.1/19", (n-2)*32)
			}
			switch v := s.Get("fakeip_range", ""); v {
			case "":
			case "0":
				if def, err = profileFakeIP(s.Get("config_path", "")); err != nil {
					return fmt.Errorf("%s takes its fake-IP range from its profile, where it cannot be read: %w", where, err)
				}
			default:
				def = v
			}
			if p, err := netip.ParsePrefix(def); err == nil {
				inst.FakeIP = p.Masked()
			}
			for _, c := range s.Values("instance_src_cidr") {
				before := len(snap.Nets)
				addNet(snap, c, "", "the source list of "+where, "")
				for i := before; i < len(snap.Nets); i++ {
					snap.Nets[i].Instance = n
				}
			}
		}
		if n <= 9 {
			snap.Marks = append(snap.Marks, Mark{instanceMark(n), 0xffffffff, where})
			snap.Tables = append(snap.Tables, Table{instanceMark(n), where})
		}
		snap.Instances = append(snap.Instances, inst)
	}
	return nil
}
