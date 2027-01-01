# the same upgrade, killed while opkg replaces the files, and not repaired
proves install-cut
allow_package_files
why="TXE-13744 an upgrade cut off half-way leaves no settings and no files of OpenClash until it is repeated"
known_all "$why" <<'E2'
40x clash openclash *: gone (was: *
304x config openclash.*: gone (was: *
1x file /etc/init.d/openclash: gone (was: *
E2
sometimes "package luci-app-openclash: gone (was: 0.48.002_p1)" "$why"
# which of its files are gone depends on where opkg was killed
for f in china_ip6_route.ipset china_ip_route.ipset Country.mmdb GeoSite.dat custom/openclash_custom_chnroute6_pass.list custom/openclash_custom_chnroute_pass.list custom/openclash_custom_domain_dns.list custom/openclash_custom_domain_dns_policy.list \
   custom/openclash_custom_fake_filter.list custom/openclash_custom_fallback_filter.yaml custom/openclash_custom_firewall_rules.sh custom/openclash_custom_hosts.list custom/openclash_custom_localnetwork_ipv4.list custom/openclash_custom_localnetwork_ipv6.list custom/openclash_custom_overwrite.sh custom/openclash_custom_proxy_server_dns_policy.list \
   custom/openclash_custom_rules_2.list custom/openclash_custom_rules.list custom/openclash_custom_sniffer.yaml overwrite/default overwrite/Google_Play overwrite/Tailscale overwrite/WiFi_Calling rule_provider/oc-cn-domain.mrs; do
   known "file /etc/openclash/$f: gone (was: *" "$why" 0-1
done
prepare() { hot_install "$RELEASE" && instance2_add && next_version "$PACKAGE" /work/next.ipk; }
op() { install_killed /work/next.ipk; }
