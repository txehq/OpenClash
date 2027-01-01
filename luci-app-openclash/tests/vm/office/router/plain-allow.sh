# servfail_allow: for operations that install dozens of times. Under disk load AdGuard Home now and then
# gets no answer from mosdns for 5 s and says SERVFAIL. Measured on 2027-01-01, a query every 50 ms: 2 of
# 6001 while the router only unpacked and copied files, without opkg or OpenClash, 4 of 3000 during 39
# installs, 0 of 6001 idle; Clash itself answered all of them, within 22 ms
servfail_allow() { allow "dns answers to the probe dns through AdGuard Home, mosdns and Clash: changed while it ran: rcode 0 198.18.* | rcode 2" "disk load alone does this on the test router (router/plain-allow.sh)"; }
# plain_allow: what plain opkg does to instance 1 in ../ops/plain-*.sh: it stops the cores and starts
# them again (docs/multi-instance.md, TXE-13744)
plain_allow() {
   local why="plain opkg stops the cores and starts them again (docs/multi-instance.md)"
   for p in "gap new connections through Clash" "gap tcp of the static lease through Clash" "gap tcp through Clash" "gap udp through Clash" \
      "broken new connections through Clash" "broken tcp of the static lease through Clash" "broken tcp through Clash" "dns answers to the probe *" \
      "process openclash/*" "process openclash-watchdog/*" "process dnsmasq/*" "dns * whoami.test A*" "file /etc/nginx/conf.d/openclash.*: new: *" \
      "process nginx/instance1 workers" "broken http to nginx"; do allow "$p" "$why"; done
}
