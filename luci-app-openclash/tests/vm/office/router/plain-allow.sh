# plain_allow: what plain opkg does to instance 1 in ../ops/plain-*.sh: it stops the cores and starts
# them again (docs/multi-instance.md, TXE-13744)
plain_allow() {
   local why="plain opkg stops the cores and starts them again (docs/multi-instance.md)"
   for p in "gap new connections through Clash" "gap tcp of the static lease through Clash" "gap tcp through Clash" "gap udp through Clash" \
      "broken new connections through Clash" "broken tcp of the static lease through Clash" "broken tcp through Clash" "dns answers to the probe *" \
      "process openclash/*" "process openclash-watchdog/*" "process dnsmasq/*" "dns * whoami.test A*" "file /etc/nginx/conf.d/openclash.*: new: *" \
      "process nginx/instance1 workers" "broken http to nginx"; do allow "$p" "$why"; done
}
