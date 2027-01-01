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
