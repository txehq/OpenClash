#!/bin/sh
# setup.sh: turns the stock test VM into the made-up office router of TXE-13741. Runs once, on the
# VM, from ../inside/build-office.sh. Every address is a documentation range (RFC 5737, RFC 3849),
# every name ends in .test; ../../README.md draws the network.
set -e
H=/tmp/office
install_sh() { cp "$1" "$2"; chmod 0755 "$2"; }

# --- network: LAN bridge, VLAN 20 on it, a static route, the bridge of a container engine
uci -q batch <<'E2'
delete network.lanb
set network.lan.device='br-lan'
set network.lan.ipaddr='192.0.2.1'
set network.lan.netmask='255.255.255.0'
set network.lan.ip6assign='0'
delete network.lan.ip6addr
add_list network.lan.ip6addr='2001:db8:10::1/64'
set network.labdev=device
set network.labdev.type='8021q'
set network.labdev.ifname='br-lan'
set network.labdev.vid='20'
set network.labdev.name='br-lan.20'
set network.lab=interface
set network.lab.proto='static'
set network.lab.device='br-lan.20'
set network.lab.ipaddr='198.51.100.1'
set network.lab.netmask='255.255.255.0'
set network.dockerdev=device
set network.dockerdev.type='bridge'
set network.dockerdev.name='docker0'
set network.dockerdev.bridge_empty='1'
set network.docker=interface
set network.docker.proto='static'
set network.docker.device='docker0'
set network.docker.ipaddr='203.0.113.1'
set network.docker.netmask='255.255.255.224'
set network.branch=route
set network.branch.interface='docker'
set network.branch.target='203.0.113.64/27'
set network.branch.gateway='203.0.113.2'
delete network.globals.ula_prefix
set network.wan.peerdns='0'
add_list network.wan.dns='203.0.113.210'
add_list network.wan.dns='203.0.113.211'
add_list network.wan.dns='203.0.113.212'
set network.dnsroute=route
set network.dnsroute.interface='wan'
set network.dnsroute.target='203.0.113.212/32'
set network.dnsroute.gateway='10.0.2.2'
E2
# ^ three DNS servers of the provider, one of them with a route of its own, as some providers set it

# --- DHCP: dnsmasq leases and local names (port 5453); clients get AdGuard Home as DNS
uci -q batch <<'E2'
set dhcp.@dnsmasq[0].port='5453'
set dhcp.@dnsmasq[0].domain='office.test'
set dhcp.@dnsmasq[0].local='/office.test/'
set dhcp.@dnsmasq[0].noresolv='1'
set dhcp.@dnsmasq[0].rebind_protection='0'
delete dhcp.lan.ignore
set dhcp.lan.start='100'
set dhcp.lan.limit='50'
set dhcp.lan.leasetime='12h'
set dhcp.lan.ra='server'
set dhcp.lan.ra_default='2'
set dhcp.lan.dhcpv6='disabled'
delete dhcp.lan.dhcp_option
add_list dhcp.lan.dhcp_option='6,192.0.2.1'
set dhcp.lab=dhcp
set dhcp.lab.interface='lab'
set dhcp.lab.start='100'
set dhcp.lab.limit='50'
set dhcp.lab.leasetime='12h'
add_list dhcp.lab.dhcp_option='6,203.0.113.210'
set dhcp.printer=host
set dhcp.printer.name='printer'
set dhcp.printer.mac='02:00:5e:00:53:20'
set dhcp.printer.ip='192.0.2.20'
set dhcp.annex=host
set dhcp.annex.name='annex'
set dhcp.annex.mac='02:00:5e:00:53:34'
set dhcp.annex.ip='192.0.2.70'
set dhcp.svc=domain
set dhcp.svc.name='svc.office.test'
set dhcp.svc.ip='192.0.2.1'
E2

# --- firewall: lab to the WAN only, docker and the VPN as zones of their own
fwd() { uci add firewall forwarding >/dev/null; uci set firewall.@forwarding[-1].src="$1"; uci set firewall.@forwarding[-1].dest="$2"; }
uci -q del_list firewall.@zone[0].network='lanb' || true
zone() { # zone <name> <input> <masq> <network|device> <value>
   uci add firewall zone >/dev/null
   uci set firewall.@zone[-1].name="$1"; uci set firewall.@zone[-1].input="$2"
   uci set firewall.@zone[-1].output='ACCEPT'; uci set firewall.@zone[-1].forward='REJECT'
   uci set firewall.@zone[-1].masq="$3"; uci add_list firewall.@zone[-1].$4="$5"
}
zone lab REJECT 0 network lab
zone docker ACCEPT 0 network docker; uci add_list firewall.@zone[-1].device='br-dev0'
zone vpn REJECT 1 device vpn0
zone tailnet REJECT 1 device tailscale0
fwd lab wan; fwd lab docker; fwd lan docker; fwd docker wan; fwd lan vpn; fwd lan tailnet
uci set firewall.@defaults[0].flow_offloading='1'
uci add firewall rule >/dev/null
uci set firewall.@rule[-1].name='lab-dhcp'; uci set firewall.@rule[-1].src='lab'
uci set firewall.@rule[-1].proto='udp'; uci set firewall.@rule[-1].dest_port='67'; uci set firewall.@rule[-1].target='ACCEPT'
uci add firewall rule >/dev/null
uci set firewall.@rule[-1].name='lan-printer-no-wan'; uci set firewall.@rule[-1].src='lan'
uci set firewall.@rule[-1].src_ip='192.0.2.20'; uci set firewall.@rule[-1].dest='wan'
uci set firewall.@rule[-1].proto='tcp'; uci set firewall.@rule[-1].dest_port='25'; uci set firewall.@rule[-1].target='REJECT'
uci add firewall redirect >/dev/null   # a port forward from the internet to the printer
uci set firewall.@redirect[-1].name='to-printer'; uci set firewall.@redirect[-1].target='DNAT'
uci set firewall.@redirect[-1].src='wan'; uci set firewall.@redirect[-1].proto='tcp'; uci set firewall.@redirect[-1].src_dport='7087'
uci set firewall.@redirect[-1].dest='lan'; uci set firewall.@redirect[-1].dest_ip='192.0.2.20'; uci set firewall.@redirect[-1].dest_port='7007'
uci set system.@system[0].hostname='office-router'
uci commit

# --- AdGuard Home :53, then mosdns :5335, then Clash :7874; no cache on the way, so that each
# query of the long-lived DNS probe passes the whole chain
install -d /etc/mosdns 2>/dev/null || mkdir -p /etc/mosdns
cp $H/adguardhome.yaml /etc/adguardhome.yaml
cp $H/mosdns.yaml /etc/mosdns/config.yaml
unzip -o -q $H/mosdns.zip mosdns -d /usr/bin; chmod 0755 /usr/bin/mosdns
install_sh $H/mosdns.init /etc/init.d/mosdns

# --- nginx :8088 next to uhttpd :80
uci -q delete nginx._lan || true
uci -q delete nginx._redirect2ssl || true
uci -q batch <<'E2'
set nginx.office=server
set nginx.office.server_name='svc.office.test'
set nginx.office.root='/www/office'
set nginx.office.keepalive_requests='1000000'
add_list nginx.office.listen='8088'
add_list nginx.office.listen='[::]:8088'
commit nginx
E2
mkdir -p /www/office; echo 'service=nginx' > /www/office/index.html; echo 'service=uhttpd' > /www/office.txt

# --- what a container engine and a VPN client add behind netifd's and fw4's back
install_sh $H/office-docker.init /etc/init.d/office-docker
install_sh $H/office-vpn.init /etc/init.d/office-vpn
install_sh $H/office-tailnet.init /etc/init.d/office-tailnet
install_sh $H/peer.sh /usr/bin/office-peer

# --- OpenClash: stock 0.48.002, fake-IP, the catch-all of every source but VLAN 20
cp $H/clash.yaml /etc/openclash/config/office.yaml
cat >> /etc/openclash/custom/openclash_custom_localnetwork_ipv4.list <<'E2'
192.0.2.0/24     # office LAN
198.51.100.0/24  # office lab VLAN
203.0.113.0/25   # office containers
203.0.113.128/26 # office VPN
203.0.113.224/28 # the other office
E2
i=0
while uci -q get openclash.@dns_servers[$i] >/dev/null; do uci set openclash.@dns_servers[$i].enabled='0'; i=$((i + 1)); done
uci -q batch <<'E2'
add openclash dns_servers
set openclash.@dns_servers[-1].enabled='1'
set openclash.@dns_servers[-1].group='nameserver'
set openclash.@dns_servers[-1].type='udp'
set openclash.@dns_servers[-1].ip='203.0.113.210'
set openclash.config.enable='1'
set openclash.config.config_path='/etc/openclash/config/office.yaml'
set openclash.config.enable_custom_dns='1'
set openclash.config.enable_redirect_dns='0'
set openclash.config.ipv6_enable='0'
set openclash.config.lan_ac_mode='0'
add_list openclash.config.lan_ac_black_ips='198.51.100.0/24'
commit openclash
E2
rm -f /etc/openclash/config/a.yaml /etc/openclash/a.yaml

for s in adguardhome mosdns nginx office-docker office-vpn office-tailnet openclash; do /etc/init.d/$s enable; done
rm -rf $H
echo "office setup done"
