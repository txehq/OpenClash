package portal

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/txehq/OpenClash/office/internal/config"
	"github.com/txehq/OpenClash/office/internal/rules"
	"github.com/txehq/OpenClash/office/internal/uci"
)

// Settings is what the portal needs of /etc/config/oc-office. Root reads the file and hands
// them over; the portal's own user cannot. There is no secret in them.
type Settings struct {
	Origin     string   // https://<portal_host>, as the browser sees it
	Listen     []string // address:port for HTTPS
	ListenHTTP []string // address:port that only redirect to Origin
	Cert, Key  string   // files, which the user ocportal must be able to read
	Issuer     string
	ClientID   string
}

// Ports of the portal. Not 443 and 80: LuCI has these on every address of the router, and then
// nobody else can have them on one. The engineers' network leads 443 and 80 here.
const (
	defaultPort     = 19443
	defaultHTTPPort = 19080
)

// Load reads the settings. on is false when the office network or the portal is turned off.
func Load(path string) (s Settings, on bool, err error) {
	cfg, _, err := config.Load(path)
	if err != nil {
		return s, false, err
	}
	sections, err := uci.Load(path)
	if err != nil {
		return s, false, err
	}
	s.Issuer, s.ClientID = cfg.Issuer, cfg.ClientID // empty when unusable: the page then says that sign-in is unavailable
	host := ""
	ports := map[string]string{}
	for _, c := range sections {
		switch c.Type {
		case "office":
			host = strings.ToLower(c.Get("portal_host", ""))
		case "portal":
			on = cfg.Enabled && c.Get("enabled", "0") == "1"
			ports["port"], ports["http_port"] = c.Get("port", ""), c.Get("http_port", "")
			s.Listen, s.ListenHTTP = c.Values("listen"), c.Values("listen_http")
			s.Cert, s.Key = c.Get("certificate", ""), c.Get("key", "")
		}
	}
	if !on {
		return s, false, nil
	}
	if !rules.ValidDomain(host) {
		return s, true, errors.New("portal_host must be the portal's name, such as network.example.com")
	}
	s.Origin = "https://" + host
	for _, l := range append(append([]string{}, s.Listen...), s.ListenHTTP...) {
		a, err := netip.ParseAddrPort(l)
		if err != nil || a.Port() == 0 {
			return s, true, fmt.Errorf("%q is not an address and port such as 192.0.2.1:8443", l)
		}
		if a.Addr().Unmap().IsUnspecified() {
			return s, true, fmt.Errorf("%s would listen on every address, the internet side too; give the address", l)
		}
	}
	gateways := gateways(cfg)
	for _, p := range []struct {
		name string
		def  uint16
		list *[]string
	}{{"port", defaultPort, &s.Listen}, {"http_port", defaultHTTPPort, &s.ListenHTTP}} {
		port := p.def
		if v := ports[p.name]; v != "" {
			n, err := strconv.ParseUint(v, 10, 16)
			if err != nil || n == 0 {
				return s, true, fmt.Errorf("%s must be a port number", p.name)
			}
			port = uint16(n)
		}
		for _, g := range gateways {
			*p.list = append(*p.list, netip.AddrPortFrom(g, port).String())
		}
	}
	for name, f := range map[string]string{"certificate": s.Cert, "key": s.Key} {
		if !filepath.IsAbs(f) {
			return s, true, fmt.Errorf("%s must be the full path of a file", name)
		}
		if err := ownDir(filepath.Dir(f)); err != nil {
			return s, true, fmt.Errorf("%s: %w", name, err)
		}
	}
	return s, true, nil
}

// gateways are the router's addresses in every engineer network there can be, whether the slot
// is taken or not. The portal listens on them from its start, so nothing happens to it when an
// engineer comes or goes.
func gateways(cfg config.Config) (out []netip.Addr) {
	base := cfg.CIDRBase.Addr().As4()
	for slot := 1; slot <= cfg.MaxEngineers; slot++ {
		var b [4]byte
		binary.BigEndian.PutUint32(b[:], binary.BigEndian.Uint32(base[:])+uint32(slot)<<8+1)
		if a := netip.AddrFrom4(b); cfg.CIDRBase.Contains(a) {
			out = append(out, a)
		}
	}
	return out
}

// ownDir refuses a directory that holds more than certificates. The portal sees the whole
// directory, so that it notices a file that was replaced.
func ownDir(dir string) error {
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return errors.New("its directory cannot be read: " + errors.Unwrap(err).Error())
	}
	if strings.Count(real, "/") < 2 {
		return fmt.Errorf("put it in a directory of its own, not in %s: the portal can see the whole directory", real)
	}
	for _, d := range []string{"/etc/config", "/etc/openclash", "/etc/oc-office", "/tmp/run", "/var/run", "/usr/share/openclash"} {
		if real == d || strings.HasPrefix(real, d+"/") {
			return fmt.Errorf("put it in a directory of its own, not in %s: the portal can see the whole directory", real)
		}
	}
	if fi, err := os.Stat(real); err != nil || !fi.IsDir() {
		return errors.New("its directory cannot be read")
	}
	return nil
}
