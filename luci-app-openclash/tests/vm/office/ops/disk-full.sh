# the router's disk is full when our package is installed over stock; the space is freed
# after 70 s, so that OpenClash's watchdog (every 60 s) has met the full disk too
proves disk-full installed disk-freed
allow_package_files
known_all "TXE-13744 an install on a full disk resets the settings, and the watchdog then empties /etc/config/dhcp" <<'E2'
clash openclash API: new: disabled
40x clash openclash *: gone (was: *
56x config dhcp.*: gone (was: *
4x config openclash.@authentication[0]*: gone (was: *
9x config openclash.@dns_servers[*].enabled: '0' -> '1'
5x config openclash.@dns_servers[37]*: gone (was: *
config openclash.config.config_path: gone (was: '/etc/openclash/config/office.yaml')
config openclash.config.core_type: gone (was: 'Meta')
config openclash.config.core_version: 'linux-amd64-v1' -> '0'
1x config openclash.config.dashboard_password: gone (was: *
config openclash.config.default_resolvfile: gone (was: '/tmp/resolv.conf.d/resolv.conf.auto')
config openclash.config.disable_quic_go_gso: gone (was: '1')
config openclash.config.enable: '1' -> '0'
config openclash.config.enable_custom_dns: '1' -> '0'
config openclash.config.enable_redirect_dns: '0' -> '1'
config openclash.config.lan_ac_black_ips: gone (was: '198.51.100.0/24')
dns laptop printer.office.test A (dnsmasq): NOERROR A 192.0.2.20 -> SERVFAIL
dns laptop svc.office.test A (dnsmasq): NOERROR A 192.0.2.1 -> SERVFAIL
1x file /etc/openclash/Country.mmdb: * -> *
1x file /etc/openclash/GeoSite.dat: * -> *
1x file /etc/openclash/china_ip6_route.ipset: * -> *
1x file /etc/openclash/china_ip_route.ipset: * -> *
1x file /etc/openclash/custom/openclash_custom_localnetwork_ipv4.list: * -> *
1x file /etc/uci-defaults/luci-openclash: new: *
1x lease client lab: * -> no lease
1x lease client laptop: * -> no lease
1x lease client printer: * -> no lease
33x listener *: gone (was: dnsmasq)
process dnsmasq/cfg01411c: gone (was: pid <n> started <n>)
process dnsmasq/cfg01411c workers: gone (was: pid <n> started <n>)
E2
op() { fill_disk / /fill 0; hot_install "$PACKAGE"; sleep 70; free_disk / /fill; }
