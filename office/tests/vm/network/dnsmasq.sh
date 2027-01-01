#!/bin/bash
# dnsmasq: whatever an office instance does, the router's own dnsmasq keeps its process and its
# configuration, also when it resolves nothing and the WAN is down. Instance 2, where OpenClash
# repairs dnsmasq by a restart, shows that the check can fail.
. /lab/lib.sh
cores_up 60
r 'sh /usr/share/openclash/openclash_instance.sh add 2 >/dev/null 2>&1
   uci -q delete dhcp.@dnsmasq[0].server; uci add_list dhcp.@dnsmasq[0].server=192.0.2.1; uci set dhcp.@dnsmasq[0].noresolv=1; uci commit dhcp
   /etc/init.d/openclash stop >/dev/null 2>&1; uci set openclash.config.enable=0; uci commit openclash
   uci -q delete dhcp.@dnsmasq[0].server; uci add_list dhcp.@dnsmasq[0].server=192.0.2.1; uci set dhcp.@dnsmasq[0].noresolv=1; uci commit dhcp
   /etc/init.d/dnsmasq restart; ifdown wan; sleep 6'
want "dnsmasq answers nothing" 'no answer' "$(r 'timeout 8 nslookup www.apple.com 127.0.0.1 2>/dev/null | grep -q "^Name" && echo answers || echo "no answer"')"
masq() { r 'for p in $(pidof dnsmasq); do echo "$p $(cut -d" " -f22 /proc/$p/stat)"; done | sort | tr "\n" " "; cat /etc/config/dhcp /var/etc/dnsmasq.conf* /tmp/resolv.conf.d/* 2>/dev/null | md5sum | cut -c1-12; uci changes dhcp; ls -d /tmp/dnsmasq*.d/* 2>/dev/null'; }
B=$(masq); echo "before: $B"
step() { # step <label> <command on the router>
   r "$2" >/dev/null 2>&1; local a; a=$(masq)
   [ "$a" = "$B" ] && ok "$1: dnsmasq is the same process with the same configuration" || bad "$1: $a, was $B"
}
up='i=0; while [ $i -lt 60 ] && ! tail -n 3 /tmp/openclash_12.log | grep -q "Start Successful"; do sleep 1; i=$((i + 1)); done'
step "stop" '/etc/init.d/openclash_12 stop'
step "start" ": > /tmp/openclash_12.log; /etc/init.d/openclash_12 start; $up"
want "and it did start" 200 "$(r 'curl -s -m 2 -o /dev/null -w "%{http_code}" http://127.0.0.1:20026/version')"
step "restart" ": > /tmp/openclash_12.log; /etc/init.d/openclash_12 restart; $up"
step "firewall reload of the instance" '/etc/init.d/openclash_12 reload firewall; sleep 5'
step "core killed" 'for p in $(pidof clash); do tr "\0" " " < /proc/$p/cmdline | grep -q "openclash_12 " && kill -9 $p; done; sleep 12'
step "removal" 'sh /usr/share/openclash/openclash_instance.sh remove 12'
want "and it is gone" gone "$(r '[ -e /etc/openclash_12 ] || echo gone')"
step "add" 'sh /usr/share/openclash/openclash_instance.sh add 12'
r '/etc/init.d/openclash_2 stop >/dev/null 2>&1'
[ "$(masq)" != "$B" ] && ok "control: a stop of instance 2 restarts dnsmasq here" || bad "control: nothing seen for instance 2"
echo "DONE fails=$FAILS"
