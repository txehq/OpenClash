//go:build linux

package router

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Each network has a small dnsmasq of its own for DHCP, run by procd, so that it stays when the
// daemon goes. While an engineer has no instance to ask it also answers the portal's name.

const dhcpService = "oc-office-dhcp"

func (n *Network) dhcpFile(iface, kind string) string {
	return filepath.Join(n.RunDir, iface+"."+kind)
}

// dhcpConfig is one dnsmasq for one network. It is bound to the interface, by number: when the
// interface was made anew, the changed number in the file makes procd start it again. The
// router's own dnsmasq holds port 67 as well; it has no range for this interface and stays silent.
func (n *Network) dhcpConfig(a alloc, index int, p Portal) string {
	first, last := a.CIDR.Addr().As4(), a.CIDR.Addr().As4()
	first[3], last[3] = 10, 250
	dns := 0
	if p.Enabled {
		dns = p.DNS
	}
	t := fmt.Sprintf(`# written by oc-officed; interface number %d
interface=%s
except-interface=lo
bind-interfaces
port=%d
no-resolv
no-hosts
no-poll
no-ping
dhcp-authoritative
dhcp-range=%d.%d.%d.%d,%d.%d.%d.%d,255.255.255.0,1h
dhcp-option=option:router,%s
dhcp-option=option:dns-server,%s
dhcp-leasefile=%s
pid-file=%s
user=dnsmasq
group=dnsmasq
`, index, a.Iface, dns, first[0], first[1], first[2], first[3], last[0], last[1], last[2], last[3],
		a.Gateway, a.Gateway, n.dhcpFile(a.Iface, "leases"), n.dhcpFile(a.Iface, "pid"))
	if dns != 0 && p.Host != "" {
		// no server is named, so every other name is refused
		t += fmt.Sprintf("address=/%s/%s\nlocal-ttl=5\n", p.Host, a.Gateway)
	}
	return t
}

type procdInstance struct {
	Running bool     `json:"running"`
	PID     int      `json:"pid"`
	Command []string `json:"command"`
}

func (n *Network) dhcpInstances(ctx context.Context) (map[string]procdInstance, error) {
	out, err := n.run(ctx, "", "ubus", "-S", "call", "service", "list", `{"name":"`+dhcpService+`"}`)
	if err != nil {
		return nil, err
	}
	var s map[string]struct {
		Instances map[string]procdInstance `json:"instances"`
	}
	if len(strings.TrimSpace(string(out))) == 0 {
		return nil, nil
	}
	if err := json.Unmarshal(out, &s); err != nil {
		return nil, fmt.Errorf("read the services: %w", err)
	}
	return s[dhcpService].Instances, nil
}

func (n *Network) dhcpCommand(iface string) []string {
	return []string{"/usr/sbin/dnsmasq", "-k", "-C", n.dhcpFile(iface, "conf")}
}

// dhcpReady: procd runs it with this configuration, and it wrote its pid, which it does once
// it holds its sockets.
func (n *Network) dhcpReady(ctx context.Context, a alloc, config string) (bool, error) {
	all, err := n.dhcpInstances(ctx)
	return err == nil && n.dhcpRight(all, a, config), err
}

func (n *Network) dhcpRight(all map[string]procdInstance, a alloc, config string) bool {
	if b, err := os.ReadFile(n.dhcpFile(a.Iface, "conf")); err != nil || string(b) != config {
		return false
	}
	i := all[a.Iface]
	pid, err := os.ReadFile(n.dhcpFile(a.Iface, "pid"))
	return err == nil && i.Running && i.PID > 0 && strings.TrimSpace(string(pid)) == fmt.Sprint(i.PID) &&
		strings.Join(i.Command, " ") == strings.Join(n.dhcpCommand(a.Iface), " ")
}

func (n *Network) startDHCP(ctx context.Context, a alloc, config string) error {
	if ok, err := n.dhcpReady(ctx, a, config); ok || err != nil {
		return err
	}
	_ = os.Remove(n.dhcpFile(a.Iface, "pid"))
	if err := writeFile(n.dhcpFile(a.Iface, "conf"), config); err != nil {
		return err
	}
	call, err := json.Marshal(map[string]any{"name": dhcpService, "instances": map[string]any{
		a.Iface: map[string]any{
			"command": n.dhcpCommand(a.Iface),
			"file":    []string{n.dhcpFile(a.Iface, "conf")},
			"respawn": []string{"3600", "5", "0"},
			"stderr":  true,
		}}})
	if err != nil {
		return err
	}
	// "add" leaves the instances it does not name alone
	if _, err := n.run(ctx, "", "ubus", "call", "service", "add", string(call)); err != nil {
		return err
	}
	for range 100 {
		if ok, err := n.dhcpReady(ctx, a, config); ok || err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
	return errors.New("the DHCP server of the network did not start")
}

func (n *Network) stopDHCP(ctx context.Context, iface string) error {
	all, err := n.dhcpInstances(ctx)
	if err != nil {
		return err
	}
	if _, ok := all[iface]; ok {
		if _, err := n.run(ctx, "", "ubus", "call", "service", "delete", fmt.Sprintf(`{"name":"%s","instance":"%s"}`, dhcpService, iface)); err != nil {
			return err
		}
		if len(all) == 1 { // procd keeps a service without instances
			if _, err := n.run(ctx, "", "ubus", "call", "service", "delete", `{"name":"`+dhcpService+`"}`); err != nil && !strings.Contains(err.Error(), "Not found") {
				return err
			}
		}
	}
	for _, kind := range []string{"conf", "pid", "leases"} {
		if err := os.Remove(n.dhcpFile(iface, kind)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}
