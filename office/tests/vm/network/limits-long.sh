#!/bin/bash
# limits-long: new TCP connections through two cores for five minutes, as many as a table of 262,144 carries.
# Not one of the scenarios that run by themselves. Another rate or table: RATE and TABLE
. /lab/lib.sh
. /lab/limits-lib.sh
RATE=${RATE:-220} TABLE=${TABLE:-262144}
# shellcheck disable=SC2034  # size reads it
ALL="1 2"
begin; put; clients
# what all together may open is asked here, so one engineer may open as much as the others leave
r 'printf "config office office\n\toption max_connections 100000\n" > /etc/config/oc-office'; size $TABLE
F=$(full); rm -f /tmp/stop.p; DNS=10.0.0.1:7874 ns ocA $L probe /tmp/stop.p whoami.test > /tmp/p.lan & PP=$!
# To many addresses: with one, source ports come again within two minutes, and the new connection takes the
# place of the old one in the table. A multiple of 10 each; the last seconds are for the fifth minute's line
A=$((RATE / 20 * 10)); ns e1 $L short $A 302 '192.0.2.*' 9200 > /tmp/o.1 & H=$!; ns e2 $L short $((RATE - A)) 302 '192.0.2.*' 9200 > /tmp/o.2 & H="$H $!"
for m in 1 2 3 4 5; do sleep 58; echo "note: minute $m: the table has $(table)"; done; wait $H; touch /tmp/stop.p; wait $PP
paste -d ' ' /tmp/o.1 /tmp/o.2 | sed "s/^/note: $TABLE, $RATE a second: /"
# a few fail at any rate, with no limits too: when a client has the same source port open to another address, both
# are the same connection after the redirect to the core
want "$RATE a second for five minutes, at most 1 in 1,000 failed" '^yes' "$(tail -qn 1 /tmp/o.1 /tmp/o.2 | tr '=' ' ' | awk '{ ok += $2; no += $4 } END { print (ok > 10000 && no * 1000 <= ok ? "yes" : "no") ": " no " of " ok + no }')"
want "the LAN client" 'new=[0-9]{2,} failed=0 ' "$(cat /tmp/p.lan)"; want "the table was never full" "^$F$" "$(full)"
echo "DONE fails=$FAILS"
