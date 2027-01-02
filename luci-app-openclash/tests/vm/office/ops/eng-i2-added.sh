# another instance added beside two engineers: instance 2, whose fake-IP range engineers have by now, is refused; instance 9, whose
# range is still free, works, and is removed again. The first two instances' clients and the engineers notice nothing
ENGINEERS=2
. "$OFF/router/engineers.sh"
proves refused instance-added asked-again instance-removed
known_instance2_stop
known "process openclash_9-watchdog/openclash_9-watchdog: new: not running" "TXE-13741 procd keeps an empty entry of the removed instance" 0-1
for s in 1 2; do known "lease client eng$s: * -> no lease" "TXE-13765 once the office's dnsmasq was restarted, it gets what a device asks its DHCP server directly, and is silent" 1; done
prepare() { engineers_up; }
op() {
   local was add="sh /usr/share/openclash/openclash_instance.sh add"
   on_router 60 "! $add 2 > /tmp/i2.out 2>&1"
   prove refused vm "[ ! -e /etc/config/openclash_2 ] && grep -m 1 overlaps /tmp/i2.out"
   vm "cat > /tmp/office-i9.yaml" < "$OFF/router/clash.yaml"
   on_router 120 "$add 9 && mv /tmp/office-i9.yaml /etc/openclash_9/config/office.yaml || exit 1
      uci set openclash_9.config.config_path=/etc/openclash_9/config/office.yaml; uci add_list openclash_9.config.instance_src_cidr=203.0.113.96/27; uci set openclash_9.config.enable=1; uci commit openclash_9
      /etc/init.d/openclash_9 enable; /etc/init.d/openclash_9 start"
   core_ready 9; core_answers 9; prove instance-added core_of 9
   sleep 20; engineers_ready
   on_router 120 "/etc/init.d/openclash_9 stop && sh /usr/share/openclash/openclash_instance.sh remove 9"
   # a device that got no answer asks everybody, 7 minutes before its hour is over: then it keeps its address
   prove asked-again ip netns exec eng1 "$OFF/inside/renew.py" eng1 "$(sed 's/^ip=\([^ ]*\) .*/\1/' /run/office/eng1.lease)" 255.255.255.255
   prove instance-removed vm "[ ! -e /etc/config/openclash_9 ] && [ ! -e /etc/openclash_9 ] && echo gone"
}
