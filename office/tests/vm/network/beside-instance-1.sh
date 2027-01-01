#!/bin/bash
# beside-instance-1: next to instance 1 as a catch-all and a router proxy, strict source checks, offloading, the gate
. /lab/lib.sh
cores_up 60; install; r "$P open 1; $P open 2"; clients
T=$(date +%s)
echo "== instance 1 stopped: are the fw4 rules of ours needed?"
r '/etc/init.d/openclash stop >/dev/null 2>&1; nft list chain inet fw4 input | grep -c "ct status dnat"'
want "e1 with our fw4 rules" 'exit=127.0.1.11' "$(ns e1 $E get whoami.test)"
r 'rm -rf /usr/share/nftables.d/chain-pre; fw4 -q reload; sleep 1'
r "$P inspect 1"
want "e1 without them" 'no-dns' "$(ns e1 $E get whoami.test)"
r "$P ensure 1; $P inspect 1; /etc/init.d/openclash start >/dev/null 2>&1; sleep 14"
echo "== instance 1 serves every source, its exclusion of ours removed, and proxies the router itself"
r 'uci set openclash.config.router_self_proxy=1; uci set openclash.config.enable_redirect_dns=2; uci commit openclash; /etc/init.d/openclash restart >/dev/null 2>&1; i=0; while [ $i -lt 60 ] && ! tail -n 3 /tmp/openclash.log | grep -q "Start Successful"; do sleep 1; i=$((i + 1)); done; nft flush set inet fw4 openclash_excl; nft list set inet fw4 openclash_excl; nft list ruleset | grep -cE "chain openclash_output|openclash_dns_redirect"'
want "e1 DNS is dropped, not stolen" no-dns "$(ns e1 $E get whoami.test)"
r 'nft list table inet oc_office | grep "marked by"'
want "e1 UDP" open "$(ns e1 $E try udp 192.0.2.97 8097)"
want "e1 direct rule" 'exit=192.0.2.250' "$(ns e1 curl -s -m 5 http://192.0.2.250:8099/d)"
r 'for n in "" _11 _12; do echo "openclash$n CPU ticks $(for p in $(pidof clash); do tr "\0" " " < /proc/$p/cmdline | grep -q "openclash$n -f" && cut -d" " -f14,15 /proc/$p/stat; done)"; done'
r 'nft add element inet fw4 openclash_excl "{ 10.40.1.0/24, 10.40.2.0/24 }"'
echo "-- instance 1's exclusion back"
want "e1 exit, DNS of its own pool" 'dns=198\.19\.[0-7]\.[0-9]+ exit=127.0.1.11' "$(ns e1 $E get whoami.test)"
want "e2 exit, DNS of its own pool" 'dns=198\.19\.(8|9|1[0-5])\.[0-9]+ exit=127.0.1.12' "$(ns e2 $E get whoami.test)"
echo "== strict source checks (src_valid_mark, rp_filter)"
r 'sysctl -qw net.ipv4.conf.all.src_valid_mark=1 net.ipv4.conf.all.rp_filter=1'
want "e1 TCP" 'exit=127.0.1.11' "$(ns e1 $E get whoami.test)"
want "e1 UDP" open "$(ns e1 $E try udp 192.0.2.97 8097)"
r 'sysctl -qw net.ipv4.conf.all.src_valid_mark=0 net.ipv4.conf.all.rp_filter=0'
wan "beside-instance-1" "$T"
inst1 end
echo "DONE fails=$FAILS"
