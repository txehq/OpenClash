#!/bin/bash
# core: no core yet, a core that dies, a reboot, all under traffic that must not leave
. /lab/lib.sh
cores_up 60; r '/etc/init.d/openclash_12 stop >/dev/null 2>&1'
install; r "$P open 1; $P open 2"; clients
T=$(date +%s)
echo "== the table and an open gate before the core runs"
ns e2 $E hammer /tmp/stop.h > /tmp/h 2>&1 & sleep 4; touch /tmp/stop.h; sleep 1; cat /tmp/h
want "e2 without a core" 'no-dns' "$(ns e2 $E get whoami.test)"
want "e2 without a core, by address" 'refused|reset' "$(ns e2 $E try tcp 198.51.100.9 80)"
want "e1 meanwhile" 'exit=127.0.1.11' "$(ns e1 $E get whoami.test)"
wan "no core" "$T"
echo "== nobody listens: no other service of the router gets it"
router() { # router <label> <ports> <client's command...>: what a program of the router on these ports got
   local l=$1 p=$2; shift 2; r "$P hear 3 $p" > /tmp/heard & local h=$!; sleep 1; O=$(ns e2 "$@" 2>&1); wait $h
   want "$l: the router's program" '^listening $' "$(tr '\n' ' ' < /tmp/heard)"
}
R="python3 /lab/reach.py"
r "$P hear 3 9999" > /tmp/heard & sleep 1; ns ocA $R send 10.0.0.1 9999 > /tmp/lan; wait $!; want "control: the LAN reaches it" '^answered' "$(cat /tmp/lan)"
router "UDP" 9999 $R send 198.51.100.9 9999; router "UDP to the number of a port of the core" 20025 $R send 198.51.100.9 20025
router "a program on the core's tproxy port" 20025 $R send 198.51.100.9 9999
router "TCP" 9999 $R tcp 198.51.100.9 9999; want "TCP: the client" '^refused' "$O"
for p in dns tcp; do want "DNS, $p" '^refused' "$(ns e2 $R $p 198.51.100.9 53)"; done
want "they are counted" '^[1-9]' "$(r 'nft list chain inet oc_office after_mangle' | sed -n 's/.*packets \([0-9]*\).*no core listens.*/\1/p')"
r 'nft delete element inet oc_office to_redir { oceng2 : 20022 }; nft delete element inet oc_office to_dns { oceng2 : 20024 }' # as if the redirect were missing
ns e2 $R tcp 198.51.100.9 9999 >/dev/null; ns e2 $R dns 198.51.100.9 53 >/dev/null
want "TCP and DNS without a redirect go nowhere" '^[1-9][0-9]* [1-9][0-9]* $' "$(r 'nft list chain inet oc_office input' | sed -n 's/.*packets \([0-9]*\).*not redirected to the core.*/\1/p' | tr '\n' ' ')"
r "$P ensure 2" 2>/dev/null
r '/etc/init.d/openclash_12 start >/dev/null 2>&1'; cores_up 60
for _ in $(seq 1 30); do g=$(ns e2 $E get whoami.test); echo "$g" | grep -q exit= && break; done
want "e2 once its core runs" 'exit=127.0.1.12' "$g"
echo "== the core of e1 is killed under traffic"
start_load e1 e2
r 'for p in $(pidof clash); do tr "\0" " " < /proc/$p/cmdline | grep -q "openclash_11 " && kill -9 $p && echo killed $p; done'
sleep 1; want "e1 just after" 'no-dns|Error|exit=127.0.1.11' "$(ns e1 $E get whoami.test)"
sleep 12; stop_load e1 e2; streams_ok 3 e2; wan "core killed" "$T0"
inst1 end
echo "DONE fails=$FAILS"
