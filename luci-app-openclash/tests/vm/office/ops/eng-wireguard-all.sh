# a WireGuard VPN that takes all traffic, turned on for a minute and back, beside two engineers: whoever went out directly goes
# through it meanwhile, as with stock, and the engineers keep their own exit. The daemon's watch runs, as it always does
ENGINEERS=2
. "$OFF/router/engineers.sh"; . "$OFF/router/disturb.sh"; . "$OFF/router/wireguard.sh"
proves all back
prepare() { wg_up && engineers_up && wg_works; }
allowed() { on_router 60 "uci delete network.wgpeer.allowed_ips; for a in $1; do uci add_list network.wgpeer.allowed_ips=\$a; done; uci commit network; /etc/init.d/network reload; sleep 10"; }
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
