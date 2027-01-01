#!/bin/bash
# reboot: a reboot under traffic that must not leave
. /lab/lib.sh
cores_up 60; install; r "$P open 1; $P open 2"; clients
echo "== a reboot under traffic"
rm -f /tmp/stop.*; T=$(date +%s); b=$(r 'cat /proc/sys/kernel/random/boot_id')
for n in e1 e2; do ns $n $E hammer /tmp/stop.h > /tmp/h.$n 2>&1 & done
r "sync; (sleep 1; reboot) >/dev/null 2>&1 &" 2>/dev/null; sleep 4
for _ in $(seq 1 60); do sleep 2; n=$(r 'cat /proc/sys/kernel/random/boot_id' 2>/dev/null); [ -n "$n" ] && [ "$n" != "$b" ] && break; done
cores_up 90; sleep 15
r 'ip link | grep -c oceng; nft list tables | tr "\n" " "; ip rule; cut -d. -f1 /proc/uptime'
want "e1 after the boot, no daemon" 'no-dns' "$(ns e1 $E get whoami.test)"
touch /tmp/stop.h; sleep 1; cat /tmp/h.e1; wan "reboot, no daemon" "$T"
T=$(date +%s); echo "== the networks come up again, cores running, gates closed, then open"
rm -f /tmp/stop.h; for n in e1 e2; do ns $n $E hammer /tmp/stop.h > /tmp/h.$n 2>&1 & done
install; sleep 3; want "e1 closed" 'no-dns' "$(ns e1 $E get whoami.test)"
r "$P open 1"; want "e1 open" 'exit=127.0.1.11' "$(ns e1 $E get whoami.test)"
touch /tmp/stop.h; wan "coming up" "$T"
inst1 end
echo "DONE fails=$FAILS"
