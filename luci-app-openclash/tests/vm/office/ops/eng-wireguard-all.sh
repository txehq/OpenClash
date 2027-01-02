# a WireGuard VPN that takes all traffic, turned on for a minute and back, beside two engineers: whoever went out directly goes
# through it meanwhile, as with stock, and the engineers keep their own exit. The daemon's watch runs, as it always does
ENGINEERS=2
. "$OFF/router/engineers.sh"; . "$OFF/router/disturb.sh"; . "$OFF/router/wireguard.sh"
proves all back
for s in 1 2; do engineer_notices $s "the way to their exit is another one: open connections end, once each time"; done
allow_fw4_made "a network of netifd comes up"
known_rule_moves
allow "interface wg0: removed: ifindex=<n>" "the VPN is made anew"; allow "interface wg0: added: ifindex=<n>" "the VPN is made anew"
allow "listener udp *: new: ?" "WireGuard takes another port"; allow "listener udp *: gone (was: ?)" "WireGuard takes another port"
w="TXE-13765 all traffic goes another way, and the firewall is made anew each time"
for p in "new connections" "new udp"; do
   # through the VPN the first time, which is the way out then
   known "past $p by address through Clash: exit=203.0.113.146, from <0-4> s to <4-20> s" "$w"
   known "past $p by address through Clash: exit=203.0.113.193, from <35-60> s to <40-75> s" "$w"
   known "gap $p by address through Clash: <0.5-4> s without an answer, from <0-60> s" "$w" 0-2
done
known "past udp past Clash: exit=203.0.113.146, from <0-4> s to <35-60> s" "$w"
known "gap udp past Clash: <0.5-4> s without an answer, from <0-60> s" "$w" 0-2
known "gap new connections through Clash: <2-16> s without an answer, from <0-60> s" "$w" 2
known "broken new connections through Clash: <1-250>x from <0-60> s to <0-75> s: [Errno 101] Network is unreachable" "$w" 1-2
known "broken new connections through Clash: <1-9>x from <0-60> s to <0-75> s: timed out" "$w" 0-2
for p in "tcp past Clash" "tcp through Clash" "tcp of the static lease through Clash"; do
   known "broken $p: 1x from <0-60> s to <0-60> s: closed by the other side" "$w" 0-2
   known "gap $p: <0.5-16> s without an answer, from <0-60> s" "$w" 0-2
   known "broken $p: 1x from <0-60> s to <0-75> s: silent for 15 s" "$w" 0-2
done
known "gap udp through Clash: <2-60> s without an answer, from <0-60> s" "$w" 0-2
known_offloaded 60 16
prepare() { wg_up && engineers_up && wg_works; }
allowed() { on_router 60 "uci delete network.wgpeer.allowed_ips; for a in $1; do uci add_list network.wgpeer.allowed_ips=\$a; done; uci commit network; ifup wg0; sleep 10"; }
op() {
   vm "setsid $NETCTL watch > /tmp/watch.out 2>&1 < /dev/null & echo \$! > /tmp/watch.pid"
   allowed "0.0.0.0/1 128.0.0.0/1"
   prove all vm "ip route get 203.0.113.200 | grep 'dev wg0'"
   engineers_ready; sleep 30; engineers_ready
   allowed 203.0.113.144/30
   prove back vm "ip route get 203.0.113.200 | grep 'dev eth1'"
   engineers_ready; wg_works
   on_router 10 "kill \$(cat /tmp/watch.pid); rm /tmp/watch.pid; cat /tmp/watch.out"
}
