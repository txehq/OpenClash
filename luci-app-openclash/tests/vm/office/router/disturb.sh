# disturb.sh: what anybody does to a router's network now and then (TXE-13765), each run on stock too, because
# what stock also does is no fault of ours

# a rule set made anew has not the rule that was put in by hand. A reload leaves its chain, empty
fw_marker() { on_router 20 "nft add chain inet fw4 office_marker && nft add rule inet fw4 office_marker counter && nft list chain inet fw4 office_marker | grep -q counter"; }
fw_anew() {
   vm "! nft list chain inet fw4 office_marker 2>/dev/null | grep counter || exit 1
      nft delete chain inet fw4 office_marker 2>/dev/null; nft list chain inet fw4 input | grep -q jump && echo 'the rules of firewall4 are new'"
}
# OpenClash notices that its rules are gone and makes them again; until then its clients leave directly
# known_fw [<latest second>]: when it happens
known_fw() {
   local b=${1:-2}
   allow_fw4_made "that is what this does"
   local w="TXE-13765 a new rule set of firewall4 has none of OpenClash's rules for some seconds, with stock too"
   known_past_clash 1 $((b + 2)) 2 14
   known_annex $((b + 2))
   known "gap new connections through Clash: <2-16> s without an answer, from <0-$b> s" "$w"
   known "broken new connections through Clash: <20-250>x from <0-$((b + 2))> s to <3-$((b + 14))> s: [Errno 101] Network is unreachable" "$w"
   known "broken new connections through Clash: 1x from <2-$((b + 1))> s to <2-$((b + 1))> s: timed out" "$w" 0-1
   known "gap udp through Clash: <2-16> s without an answer, from <0-$b> s" "$w" 0-1
   known "broken new connections of the port forward: 1x from <0-$b> s to <0-$b> s: closed by the other side" "$w" 0-1
}
# known_annex <latest second it begins> [<times>]: the clients of instance 2, where there is one. Its rules come last
known_annex() {
   [ -n "${INSTANCE2:-}" ] || return 0
   local w="TXE-13765 the rules of instance 2 come back after those of instance 1" n=${2:-1}
   known "past new connections of the annex: exit=203.0.113.193, from <0-$1> s to <2-$(($1 + 20))> s" "$w" "1-$n"
   known "gap udp of the annex: <2-21> s without an answer, from <0-$1> s" "$w" "0-$n"
   known "gap new connections of the annex: <0.5-4> s without an answer, from <0-$1> s" "$w" "0-$n"
   known "policy-rule IPv4 priority <n>: new: {\"fwmark\": \"0x163\", \"src\": \"all\", \"table\": \"355\"}" "$w"
   known "policy-rule IPv4 priority 998: gone (was: {\"fwmark\": \"0x163\", \"src\": \"all\", \"table\": \"355\"})" "$w"
}
# its rule has no priority of its own, so the kernel puts it before the first that is there: the engineers' begin at 401,
# instance 2's is at 998 or, where that went first, lower
known_rule_moves() {
   known "policy-rule IPv4 priority ${1:-400}: new: {\"fwmark\": \"0x162\", \"src\": \"all\", \"table\": \"354\"}" "TXE-13765 OpenClash adds its policy rule without a priority"
   known "policy-rule IPv4 priority 999: gone (was: {\"fwmark\": \"0x162\", \"src\": \"all\", \"table\": \"354\"})" "TXE-13765 OpenClash adds its policy rule without a priority"
}
fw_reload() { fw_marker && on_router 60 "fw4 reload" && prove reloaded fw_anew; }
fw_restart() { fw_marker && on_router 60 "/etc/init.d/firewall restart" && prove reloaded fw_anew; }
# as LuCI does it after "Save & Apply" on a network page: one setting of the WAN is another one
net_reload() {
   on_router 60 "uci set network.wan.metric=5; uci commit network; /etc/init.d/network reload; sleep 10; ip route show default | grep 'metric 5'"
   on_router 60 "uci delete network.wan.metric; uci commit network; /etc/init.d/network reload; sleep 10; ! ip route show default | grep 'metric 5'"
   prove reloaded vm "ip route show default | grep -v metric"
}
# the harness reaches the router through the WAN port, so the router does it alone, and writes down what it saw
wan_away() {
   on_router 90 "is() { ubus call network.interface.wan status | grep '\"up\": '; }
      ifdown wan; sleep 3; is > /tmp/wan-seen; ip route show default >> /tmp/wan-seen; sleep 10; ifup wan
      for i in 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15; do is | grep -q true && break; sleep 1; done; is >> /tmp/wan-seen; cat /tmp/wan-seen"
   prove wan-down vm "head -n 1 /tmp/wan-seen | grep false"
   prove wan-up vm "tail -n 1 /tmp/wan-seen | grep true"
}
# nothing goes out or comes back meanwhile; who has an open connection keeps it. When the WAN is back, firewall4 and
# OpenClash make their rules again, and for these seconds existing clients leave past Clash
known_wan_away() {
   local p w="TXE-13765 the WAN was away, with stock the same"
   local annex=; [ -z "${INSTANCE2:-}" ] || annex="of the annex"
   for p in "dns past Clash" "tcp past Clash" "udp past Clash" "tcp through Clash" "tcp of the static lease through Clash" \
      ${annex:+"tcp $annex" "udp $annex" "new connections $annex"} "udp through Clash" "new connections by address through Clash" "new udp by address through Clash"; do
      known "gap $p: <12-17> s without an answer, from <0-1> s" "$w"
   done
   known "gap new connections of the port forward: <0.5-17> s without an answer, from <0-3> s" "$w" 1-2
   for p in "new connections of the port forward" ${annex:+"new connections $annex"}; do known "broken $p: <1-9>x from <0-15> s to <1-17> s: timed out" "$w" 0-2; known "broken $p: <1-9>x from <0-15> s to <0-17> s: closed by the other side" "$w" 0-2; done
   # one gap, or two with an answer between them
   known "gap new connections through Clash: <12-30> s without an answer, from <0-1> s" "$w"
   known "gap new connections through Clash: <2-15> s without an answer, from <12-17> s" "$w" 0-1
   known "broken new connections through Clash: <5-250>x from <12-17> s to <14-30> s: [Errno 101] Network is unreachable" "$w"
   known "broken new connections through Clash: <1-9>x from <0-15> s to <1-17> s: timed out" "$w" 0-2
   known "broken new connections through Clash: <1-9>x from <0-15> s to <1-17> s: closed by the other side" "$w" 0-2
   known "gap udp through Clash: <2-15> s without an answer, from <12-17> s" "$w" 0-1
   for p in "tcp past Clash" "tcp through Clash" "tcp of the static lease through Clash"; do
      known "broken $p: 1x from <14-17> s to <14-17> s: silent for 15 s" "$w" 0-1
   done
   known_past_clash 1 17 2 14
   known_annex 17
   allow_fw4_made "the WAN came back: firewall4 makes its rules anew when a network of netifd comes up"
}
# twice there is no default route for a moment. Whoever asks just then loses one connection, or waits for its second
# SYN: in 3 of 10 runs on stock, in 6 of 10 beside engineers, where twice as many ask (2027-01-02)
known_net_reload() { # <probes of engineers...>
   local p w="TXE-13765 while the WAN's route changes one connection can fail, with stock too"
   for p in "tcp past Clash" "tcp through Clash" "tcp of the static lease through Clash" "new connections through Clash" "new connections by address through Clash" "$@"; do
      known "broken $p: 1x from <0-14> s to <0-14> s: closed by the other side" "$w" 0-2
      known "broken $p: 1x from <0-14> s to <0-14> s: timed out" "$w" 0-2
      known "gap $p: <0.5-3> s without an answer, from <0-14> s" "$w" 0-2
   done
}
# "network restart" takes every interface of netifd away and makes it again, br-lan too, and what others had put on
# them is gone: the engineers' networks, the port of a container on docker0, and every policy rule of others. Who
# made those has to make them again, as the daemons of a VPN do by themselves. Proves "restarted"
net_restart() {
   local was; was=$(vm "cat /sys/class/net/br-lan/ifindex")
   on_router 90 "/etc/init.d/network restart; sleep 20; ip link set vethweb master docker0; /etc/init.d/office-vpn restart; /etc/init.d/office-tailnet restart"
   prove restarted vm "now=\$(cat /sys/class/net/br-lan/ifindex); [ \$now != $was ] && echo \"br-lan was interface $was, is \$now\""
   office_ready 60
}
# what it does, with stock the same. The firewall is made anew two or three times within 30 s, as the networks come up,
# and each time OpenClash's clients leave past Clash until its rules are back
known_net_restart() { # <most times>
   local p w="TXE-13765 a restart of the whole network, with stock the same" n=$1 away="Network is unreachable"
   allow_fw4_made "its networks come up again"
   for p in br-lan br-lan.20 docker0; do
      allow "interface $p: removed: ifindex=<n>" "netifd makes it anew"; allow "interface $p: added: ifindex=<n>" "netifd makes it anew"
   done
   for p in dnsmasq/cfg01411c network/instance1 "office-vpn/*" "office-tailnet/*"; do allow_replaced "$p" "the network is restarted, and so are the programs that had put something on it"; done
   for p in "dns past Clash" "dns through AdGuard Home, mosdns and Clash" "http to nginx" "http to uhttpd" "ssh session" "tcp past Clash" "udp past Clash" \
      "tcp through Clash" "tcp of the static lease through Clash" "tcp of the port forward" "new connections of the port forward" ${INSTANCE2:+"tcp of the annex" "dns of the annex"}; do
      known "gap $p: <1-5> s without an answer, from <0-2> s" "$w" 1-2
   done
   # LuCI is asked once a second and may take 2.5
   known "gap LuCI session: <1-5> s without an answer, from <0-3> s" "$w" 0-1
   known "dns answers to the probe dns through AdGuard Home, mosdns and Clash: rcode 2, from <0-45> s" "$w" 0-2
   for p in "http to nginx" "http to uhttpd"; do known "broken $p: 1x from <0-6> s to <0-6> s: timed out" "$w" 0-1; done
   for p in "LuCI session" "ssh session" "tcp past Clash" "tcp through Clash" "tcp of the static lease through Clash" "tcp of the port forward" "http to nginx" "http to uhttpd" ${INSTANCE2:+"tcp of the annex"}; do
      known "broken $p: 1x from <0-6> s to <0-6> s: closed by the other side" "$w" 0-1
   done
   known "gap a device that joins: <3-14> s without an answer, from <0-5> s" "$w" 0-2
   known "broken new connections of the port forward: <1-3>x from <0-5> s to <0-5> s: timed out" "$w" 0-1
   for p in "new connections by address through Clash" "new udp by address through Clash"; do
      known "past $p: exit=203.0.113.193, from <0-40> s to <5-50> s" "$w" "1-$n"
      known "gap $p: <0.5-5> s without an answer, from <0-40> s" "$w" "0-$((n + 1))"
   done
   known "broken new connections by address through Clash: <1-3>x from <0-5> s to <0-5> s: timed out" "$w" 0-1
   known "gap new connections through Clash: <2-26> s without an answer, from <0-40> s" "$w" "1-$n"
   known "gap udp through Clash: <2-34> s without an answer, from <0-40> s" "$w" "0-$n"
   known "broken new connections through Clash: <20-300>x from <0-5> s to <10-50> s: [Errno 101] $away" "$w"
   known "broken new connections through Clash: <1-3>x from <0-5> s to <0-5> s: timed out" "$w" 0-1
   known "broken new connections through Clash: <1-3>x from <0-5> s to <0-5> s: closed by the other side" "$w" 0-1
   known_offloaded 40 30
   [ -z "${INSTANCE2:-}" ] || {
      known "past new connections of the annex: exit=203.0.113.193, from <0-45> s to <5-65> s" "$w" "1-$n"
      known "gap new connections of the annex: <0.5-5> s without an answer, from <0-45> s" "$w" "0-$((n + 1))"
      known "broken new connections of the annex: <1-3>x from <0-5> s to <0-5> s: timed out" "$w" 0-1
      known "gap udp of the annex: <2-30> s without an answer, from <0-45> s" "$w" "0-$n"
   }
   # until their own programs are started again, after 20 s
   for p in "tcp over the VPN" "tcp to the other office" "tcp to a container"; do
      known "gap $p: <0.5-27> s without an answer, from <0-15> s" "$w" 1-4
      known "broken $p: <1-250>x from <0-25> s to <0-27> s: [Errno 101] $away" "$w" 0-2
      known "broken $p: <1-9>x from <0-25> s to <0-27> s: [Errno 111] Connection refused" "$w" 0-2
      known "broken $p: <1-9>x from <0-25> s to <0-27> s: [Errno 113] No route to host" "$w" 0-2
      known "broken $p: <1-9>x from <0-25> s to <0-27> s: timed out" "$w" 0-2
      known "broken $p: 1x from <0-25> s to <0-27> s: closed by the other side" "$w" 0-2
      known "broken $p: 1x from <0-25> s to <0-27> s: silent for 15 s" "$w" 0-2
   done
}
