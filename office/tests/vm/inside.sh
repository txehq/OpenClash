#!/bin/bash
# inside.sh <package.ipk> <fake daemon>: the package on the OpenWrt test VM. Runs in the test
# container, started by run.sh. One line per check, "PASS <name>" or "FAIL <name>: <why>".
#
#   install  nothing on the router changes: firewall, routes, rules, interfaces, UCI, process
#            ids, and a TCP and a UDP flow through instance 1 that runs the whole time
#   luci     the administrator's pages (luci.sh): who may use them, and what stays nowhere
#   on       the shipped daemon answers, refuses to set anyone up, and the sockets are closed
#            to everyone but root and ocportal
#   portal   off until its own switch; then a client reaches it, as a user that has nothing
#   fake     the same package with the pretend router: live clash checks, a kill -9 during an
#            operation, an upgrade that keeps the state
#   remove   the router is byte for byte as before the install
set -uo pipefail
. /src/vm/inside/common.sh
PKG=$1 FAKE=$2
IMG=/work/vm.img
FAILS=0
check() { # check <name> <command...>: PASS when it succeeds
   local name=$1 out; shift
   if out=$("$@" 2>&1); then echo "PASS $name"; else echo "FAIL $name: $(tail -c 1500 <<< "$out")"; FAILS=$((FAILS + 1)); fi
}
# has <text> <command on the VM>: its output holds the text
has() { local out; out=$(vm "$2" 2>&1); grep -qF -- "$1" <<< "$out" || { echo "no '$1' in: $out"; return 1; }; }
refused() { ! vm "$1" || { echo "this worked: $1"; return 1; }; }
until_ok() { # until_ok <seconds> <command on the VM>
   local _; for _ in $(seq 1 "$(($1 * 2))"); do vm "$2" >/dev/null 2>&1 && return 0; sleep 0.5; done
   echo "not within $1 s: $2"; vm "$2; logread | grep -i 'oc-\|FAKE' | tail -15"; return 1
}

# The whole router as text. Counters, timeouts and lease ages are left out; process ids and
# start times are in, so a restarted service shows.
snapshot() {
   vm 'echo "== nft"; nft -s list ruleset
      echo "== routes"; ip -4 route show table all | sort; ip -6 route show table all | sed "s/expires [0-9]*sec//" | sort
      echo "== rules"; ip -4 rule; ip -6 rule
      echo "== links"; ip -o addr show | sed "s/valid_lft.*//"
      echo "== uci"; uci show; uci changes
      echo "== users"; cat /etc/passwd /etc/group /etc/shadow
      echo "== services"; ls /etc/rc.d /etc/init.d
      echo "== processes"; for p in clash dnsmasq netifd procd rpcd uhttpd dropbear ubusd logd odhcpd ntpd; do
         for i in $(pidof $p); do [ "$(cut -d" " -f4 /proc/$i/stat)" = "$(pidof -s dropbear)" ] || echo "$p $i $(cut -d" " -f22 /proc/$i/stat)"; done; done | grep -v "^dropbear" | sort
      echo "== files"; find /etc /usr /lib /www /root /overlay -xdev -type f ! -path "/usr/lib/opkg/*" ! -path "/etc/openclash*/cache.db" ! -path "/etc/openclash*/history/*" 2>/dev/null | sort | xargs md5sum' > "$1" 2>/dev/null
   [ "$(grep -c '^== ' "$1")" = 9 ] && grep -q '^clash ' "$1" && grep -q '^table inet fw4' "$1" || { echo "FAIL snapshot $1 is not complete"; FAILS=$((FAILS + 1)); }
}
same() { diff "$1" "$2"; }
# after the install: only the package's own files, user, service and configuration are new
only_ours() {
   diff "$1" "$2" | grep '^[<>]' | grep -vE '^> (ocportal:|oc-office(\.(office|portal).*)?$|S95oc-office$|K10oc-office$|[0-9a-f]{32}  /(usr/sbin/oc-(office|officed|portal)|etc/init.d/oc-office|etc/config/oc-office|lib/upgrade/keep.d/openclash-office|usr/lib/lua/luci/openclash_office.lua|usr/share/(luci/menu.d|rpcd/acl.d)/openclash-office.json|www/luci-static/resources/(view/)?openclash-office/[a-z-]+\.js)$)' |
      grep -vE '^[<>] [0-9a-f]{32}  /etc/(passwd|group|shadow)-?$' > /work/unexpected
   [ ! -s /work/unexpected ] || { cat /work/unexpected; return 1; }
}
flows() { # the two flows through instance 1 never broke
   python3 - <<'EOP'
import json, sys
d = json.load(open("/tmp/office-cont.json"))
print(d)
sys.exit(not (d["tcp_resets"] == 0 and d["ticks"] > 10 and d["udp_sent"] > 10 and d["udp_lost"] == 0))
EOP
}
# post <path> [body]: curl on the admin socket, as the daemon's clients do
office() { vm "oc-office $*"; }
. /office/luci.sh

echo "== boot"
net_up
cp --sparse=always /state/base/owrt-stock.img "$IMG"
boot "$IMG" || { echo "FAIL boot"; exit 1; }
for _ in $(seq 1 60); do vm "grep -q 'OpenClash Start Successful' /tmp/openclash.log" 2>/dev/null && break; sleep 1; done
for _ in $(seq 1 30); do client-test.sh ocA 7874 up 2>/dev/null | grep -q 'exit=127.0.0.2' && break; sleep 1; done
check "instance 1 serves before the test" bash -c 'client-test.sh ocA 7874 up | grep exit=127.0.0.2'
luci_accounts
# Instance 1 rebuilds its firewall rules for a while after its start, and the WAN gets an IPv6
# address late. Wait until the router has been the same for 15 seconds.
settled=0
snapshot /work/s1
for _ in $(seq 1 12); do
   sleep 15; snapshot /work/s2
   same /work/s1 /work/s2 >/dev/null && { settled=1; break; }
   mv /work/s2 /work/s1
done
check "the router is at rest before the test" [ "$settled" = 1 ]
rm -f /tmp/office-cont.json*
ip netns exec ocA python3 /src/multi-instance/host/cont.py 10.0.0.1 7874 /tmp/office-cont.json > /work/cont.log 2>&1 &
vm "cat > /tmp/office.ipk" < "$PKG"
vm "cat > /tmp/oc-officed-fake; chmod 755 /tmp/oc-officed-fake" < "$FAKE"
sleep 8
check "the flows run" flows
snapshot /work/before

echo "== install"
vm "opkg install /tmp/office.ipk" > /work/install.log 2>&1; rc=$?
installs() { [ "$rc" = 0 ] || { cat /work/install.log; return 1; }; }
check "the package installs" installs
sleep 3
snapshot /work/installed
check "installing changes nothing but its own files and user" only_ours /work/before /work/installed
check "the check works while it is turned off" has '"problems":[' "oc-office preflight --offline"
check "nothing of it runs" refused "pidof oc-officed || pidof oc-portal || ls /var/run/oc-office || ls /etc/oc-office"
check "the flows through instance 1 never broke" flows

echo "== luci: installed, and still off"
luci_off

echo "== on: the shipped daemon, turned on in LuCI"
check "an administrator turns it on" luci_says '"on":true' admin turn_on
check "the daemon starts" until_ok 15 "pidof oc-officed && oc-office engineers"
check "the portal does not: it has a switch of its own" refused "pidof oc-portal"
check "it says that its parts are not built yet" has not_ready "oc-office preflight"
check "the check without the daemon says the same" vm "[ \"\$(oc-office preflight | tr -d ' \n')\" = \"\$(oc-office preflight --offline | tr -d ' \n')\" ]"
check "it refuses to set anyone up" has '"not_ready"' "echo https://sub.example.net/x | oc-office add Alex alex@example.com"
check "admin.sock is root's, 0600" has "srw------- root root" "ls -l /var/run/oc-office/admin.sock | awk '{print \$1, \$3, \$4}'"
check "portal.sock is ocportal's group, 0660" has "srw-rw---- root ocportal" "ls -l /var/run/oc-office/portal.sock | awk '{print \$1, \$3, \$4}'"
check "the state directory is 0700" has "drwx------ root root" "ls -ld /etc/oc-office | awk '{print \$1, \$3, \$4}'"
echo "== portal"
portal_cert() { # a new certificate for network.example.com, as the files an administrator puts there
   rm -rf /work/cert && mkdir /work/cert
   openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -days 2 -subj "/CN=$1" \
      -addext subjectAltName=DNS:network.example.com -keyout /work/cert/key.pem -out /work/cert/cert.pem 2>/dev/null
   tar -C /work/cert -cf - cert.pem key.pem | vm "mkdir -p /tmp/portal-cert/new && cd /tmp/portal-cert/new && tar -xf - && chown root:ocportal *.pem && chmod 640 *.pem && mv -f *.pem .."
}
portal_cert first
vm "uci batch >/dev/null" <<'EOU'
set oc-office.office.portal_host=network.example.com
set oc-office.portal.enabled=1
set oc-office.portal.certificate=/tmp/portal-cert/cert.pem
set oc-office.portal.key=/tmp/portal-cert/key.pem
commit oc-office
EOU
vm "/etc/init.d/oc-office restart"
check "the portal starts" until_ok 15 "pidof oc-portal && logread | grep 'oc-portal.*msg=ready'"
# what the network part will do: the address of an engineer's network comes after the portal has
# started, and 443 and 80 there lead to the portal's own ports
check "the engineer's address and its redirect are set" vm "ip addr add 10.40.1.1/32 dev br-lan && nft add table ip octest &&
   nft add chain ip octest pre '{ type nat hook prerouting priority -110; }' &&
   nft add rule ip octest pre ip daddr 10.40.1.1 tcp dport 443 dnat to 10.40.1.1:19443 &&
   nft add rule ip octest pre ip daddr 10.40.1.1 tcp dport 80 dnat to 10.40.1.1:19080"
ip netns exec ocA ip route replace 10.40.1.1/32 via 10.0.0.1
web() { ip netns exec ocA curl -sk --max-time 10 --resolve network.example.com:443:10.40.1.1 --resolve network.example.com:80:10.40.1.1 "$@"; }
pages() { # pages <text> <curl arguments>: the answer holds the text
   local want=$1 out; shift; out=$(web -i "$@"); grep -qF -- "$want" <<< "$out" || { echo "no '$want' in: $out"; return 1; }
}
check "a client gets its first page on 443, at an address that came later" pages "Sign in</a>" https://network.example.com/
check "with the strict policy" pages "frame-ancestors 'none'" https://network.example.com/
check "plain HTTP only redirects" pages "ocation: https://network.example.com/" http://network.example.com/callback?code=x
check "another name is refused" pages "421" -H "Host: router.lan" https://network.example.com/
check "a change from another site is refused" pages "403" -X POST -H "Origin: https://evil.example.org" https://network.example.com/rules
check "without a sign-in service it says so" pages "Sign-in is unavailable" -H "Sec-Fetch-Site: same-origin" https://network.example.com/signin
vm "pidof oc-portal" > /work/portal.pid
portal_cert second
sleep 6
check "a replaced certificate is used" bash -c "ip netns exec ocA openssl s_client -connect 10.40.1.1:443 -servername network.example.com </dev/null 2>/dev/null | grep -i 'subject.*second'"
check "without a restart" has "$(cat /work/portal.pid)" "pidof oc-portal"
check "it listens on the engineers' addresses only" vm "netstat -lntp | grep oc-portal | awk '{print \$4}' | grep -vE '^10\.40\.([1-9]|[12][0-9]|3[01])\.1:(19443|19080)\$' | { ! grep .; } && [ \$(netstat -lntp | grep -c oc-portal) = 62 ]"
check "its ports are not taken for another program's" bash -c "! grep -q portal.port <<< \"\$1\"" _ "$(vm "oc-office preflight" 2>&1)"
check "it has no capability" has "CapEff:	0000000000000000" "cat /proc/\$(pidof oc-portal)/status"
check "and can get none back" has "CapPrm:	0000000000000000" "cat /proc/\$(pidof oc-portal)/status"
vm "cd /proc/\$(pidof oc-portal)/root && find . -xdev | sort; echo; find . -type f -o -type s | sort" > /work/sees 2>&1
check "it sees nothing of the router's disk but what it needs" bash -c "sed '1,/^\$/d' /work/sees | grep -vxE './(oc-portal|etc/(hosts|resolv.conf|ssl/certs/ca-certificates.crt)|tmp/portal-cert/(cert|key).pem|var/run/oc-office/(admin|portal).sock)' | { ! grep .; } && grep -qx './var/run/oc-office/portal.sock' /work/sees"
check "the router does not see its mounts" refused "grep oc-portal /proc/mounts"
check "the portal runs as ocportal" has "ocportal ocportal" "ls -ld /proc/\$(pidof oc-portal) | awk '{print \$3, \$4}'"
check "the portal cannot gain privileges" has "NoNewPrivs:	1" "cat /proc/\$(pidof oc-portal)/status"
# BusyBox has no su for a user without a shell. start-stop-daemon can change the user, but does
# nothing when the same program file already runs, so it gets copies.
vm "mkdir -p /tmp/as && cp /usr/sbin/oc-portal /usr/sbin/oc-office /usr/bin/curl /tmp/as/ && cp /bin/busybox /tmp/as/busybox && chmod -R 755 /tmp/as"
as() { echo "start-stop-daemon -S -c $1 -x /tmp/as/$2 -- $3"; }
me="-s --unix-socket /var/run/oc-office/portal.sock http://x/v1/me -o /dev/null -w '%{http_code}'"
check "control: this way of running as ocportal works" has "ocportal" "$(as ocportal:ocportal busybox 'id -un')"
check "control: and can read a public file" has "ocportal:" "$(as ocportal:ocportal busybox 'cat /etc/passwd')"
check "control: and as nobody" has "nobody" "$(as nobody:nogroup busybox 'id -un')"
check "ocportal reaches the portal socket only" vm "$(as ocportal:ocportal oc-portal -check)"
check "ocportal is answered 401 there without a session" has 401 "$(as ocportal:ocportal curl "$me")"
check "ocportal cannot use the admin socket" has "permission denied" "$(as ocportal:ocportal oc-office engineers) 2>&1"
check "ocportal cannot read the state" has "Permission denied" "$(as ocportal:ocportal busybox 'cat /etc/oc-office/state.json') 2>&1"
check "ocportal cannot read the office settings" has "Permission denied" "$(as ocportal:ocportal busybox 'cat /etc/config/oc-office') 2>&1"
check "nobody else can open the portal socket" has 000 "$(as nobody:nogroup curl "$me")"
check "the portal check refuses to run as root" refused "oc-portal -check"
vm "nft delete table ip octest; ip addr del 10.40.1.1/32 dev br-lan"
snapshot /work/on
check "turning it on changes nothing else" bash -c "diff <(sed '/^== uci/,/^== users/d' /work/installed) <(sed '/^== uci/,/^== users/d' /work/on) | grep '^[<>]' | grep -vE '/etc/(config/oc-office|oc-office/)' | { ! grep .; }"

echo "== networks: turning the feature off, and removing the package, takes them along"
# netctl makes what the daemon makes once all its parts are built
vm "cat > /tmp/netctl; chmod 755 /tmp/netctl" < /work/netctl
networks() { vm "/tmp/netctl ensure 1 && /tmp/netctl ensure 2 && /tmp/netctl open 1 && /tmp/netctl inspect 1 | grep -q true && /tmp/netctl inspect 2 | grep -q true"; }
kept() { vm "/tmp/netctl inspect 1 | grep true && /tmp/netctl state 1 | grep open"; }
check "two networks are made" networks
vm "/etc/init.d/oc-office restart"
check "a restart of the daemon works" until_ok 15 "oc-office engineers"
check "and leaves the networks, with their access" kept
vm "kill -9 \$(pidof oc-officed)"
check "a daemon that was killed leaves them too" kept
vm "uci set oc-office.office.enabled=0; uci commit oc-office; /etc/init.d/oc-office restart"; sleep 2
snapshot /work/turned-off
check "turned off, nothing of them is left" bash -c "diff <(sed '/^== uci/,/^== users/d' /work/installed) <(sed '/^== uci/,/^== users/d' /work/turned-off) | grep '^[<>]' | grep -vE '/etc/(config/oc-office|oc-office/)' | { ! grep .; }"
check "two networks are made again" networks
vm "cat /etc/config/oc-office" > /work/settings # for what follows
vm "opkg remove openclash-office" > /work/remove1.log 2>&1
snapshot /work/removed1
check "removing the package takes them along, and the router is as before the install" same /work/before /work/removed1
check "the flows through instance 1 never broke" flows
vm "opkg install /tmp/office.ipk" > /work/install2.log 2>&1
vm "cat > /etc/config/oc-office; uci set oc-office.office.enabled=1; uci commit oc-office" < /work/settings

echo "== fake: the same package on the pretend router"
vm '/etc/init.d/oc-office stop; sleep 1; cp /usr/sbin/oc-officed /tmp/oc-officed.real
   printf "#!/bin/sh\nexport OC_FAKE_WORLD=/tmp/fake-world.json OC_FAKE_LIVE=1\nexec /tmp/oc-officed-fake \"\$@\"\n" > /usr/sbin/oc-officed
   /etc/init.d/oc-office start'
check "it starts" until_ok 15 "oc-office engineers"
add() { vm "echo 'https://sub.example.net/feed/tok3n-Alpha?key=s3cret' | oc-office -wait add $1 $1@example.com"; }
check "an engineer is set up" add alex
check "and is online with slot 1" has '"slot": 1' "oc-office engineers"

vm "ip link add link eth0 name eth0.402 type vlan id 402"
check "a live VLAN is refused with its name" has 'VLAN 402 is used by interface eth0.402' "echo https://sub.example.net/x | oc-office add blake blake@example.com"
vm "ip link del eth0.402; ip route add 10.40.2.0/25 dev eth0 table 77"
check "a route in any table is refused" has '10.40.2.0/24 overlaps 10.40.2.0/25' "oc-office preflight"
vm "ip route del 10.40.2.0/25 dev eth0 table 77; ip rule add fwmark 0x4002 lookup 77"
check "a policy rule's mark is refused" has 'mark 0x4002 is used by a policy rule' "oc-office preflight"
vm "ip rule del fwmark 0x4002 lookup 77; nft add table inet octest; nft add chain inet octest c; nft add rule inet octest c meta mark set 0x4002"
check "a firewall rule's mark is refused" has 'mark 0x4002 is used by a firewall rule' "oc-office preflight"
vm "nft delete table inet octest; uhttpd -p 127.0.0.1:20020 -h /www; sleep 1"
check "an open port is refused" has 'port 20020 is used by a running program' "oc-office preflight"
vm "kill \$(netstat -lntp | sed -n 's#.*:20020 .* \([0-9]*\)/.*#\1#p'); cp /etc/config/openclash /etc/config/openclash_2"
check "a later instance 2 takes its fake-IP range" has 'OpenClash instance 2 uses 198.19.0.0/19' "oc-office preflight"
vm "rm /etc/config/openclash_2"
# the note: this router's table of connections is too small for 31 engineers
check "then nothing but the missing sign-in and a note is left" vm "oc-office preflight | grep -c '\"message\"' | grep -qx 2 && oc-office preflight | grep -q 'nobody can sign in' && oc-office preflight | grep -q 'that is good for about [0-9]* engineers'"

luci_on

# kill -9 while nothing runs: nobody is cut off, and no core is started again
vm "rm -f /tmp/closed /tmp/stop; (while [ ! -e /tmp/stop ]; do grep -q '\"open\": false' /tmp/fake-world.json && touch /tmp/closed; usleep 20000; done) >/dev/null 2>&1 &
   grep '\"starts\"' /tmp/fake-world.json > /tmp/starts; pidof oc-officed-fake > /tmp/pid0; kill -9 \$(pidof oc-officed-fake)"
check "after kill -9 with nothing running procd starts it again" until_ok 20 "oc-office engineers | grep -q '\"state\": \"online\"' && [ \"\$(pidof oc-officed-fake)\" != \"\$(cat /tmp/pid0)\" ]"
sleep 3
vm "touch /tmp/stop"
check "and the engineer was online the whole time, on the same core" vm "[ ! -e /tmp/closed ] && grep -q '\"open\": true' /tmp/fake-world.json && grep '\"starts\"' /tmp/fake-world.json | cmp -s - /tmp/starts"

# kill -9 while operations run; procd starts it again and the journal goes on
vm 'for n in blake casey; do echo https://sub.example.net/x | oc-office add $n $n@example.com >/dev/null & done; wait; kill -9 $(pidof oc-officed-fake)'
check "after kill -9 procd brings it back and everyone is online" until_ok 30 "[ \$(oc-office engineers | grep -c '\"state\": \"online\"') = 3 ]"
check "no slot is there twice" vm "[ \$(oc-office engineers | grep '\"slot\"' | sort | uniq -d | wc -l) = 0 ]"
check "no secret in the system log, the 90-day log or an answer" refused "{ logread; cat /etc/oc-office/log.jsonl; oc-office engineers; oc-office log; } | grep -E 'tok3n|s3cret|sub.example.net'"

vm "cp /tmp/oc-officed.real /usr/sbin/oc-officed; md5sum /etc/oc-office/state.json | cut -c1-32 > /tmp/state.md5; /etc/init.d/oc-office stop; sleep 1; md5sum /etc/oc-office/state.json | cut -c1-32 > /tmp/state.md5"
check "removal is refused while engineers' networks could not be taken down" refused "opkg remove openclash-office"
check "and everything is still there" vm "[ -x /usr/sbin/oc-officed ] && grep -q ocportal /etc/passwd && [ \"\$(md5sum /etc/oc-office/state.json | cut -c1-32)\" = \"\$(cat /tmp/state.md5)\" ]"
# the same package as the next version
mkdir -p /work/up/c && tar -xzf "$PKG" -C /work/up && tar -xzf /work/up/control.tar.gz -C /work/up/c &&
   sed -i 's/^Version: .*/Version: 99.0.0-r1/' /work/up/c/control && tar -C /work/up/c -czf /work/up/control.tar.gz . &&
   tar -C /work/up -czf /work/office-next.ipk ./debian-binary ./data.tar.gz ./control.tar.gz
vm "cat > /tmp/next.ipk" < /work/office-next.ipk
vm "/etc/init.d/oc-office start; sleep 1; opkg install /tmp/next.ipk" > /work/upgrade.log 2>&1
check "an upgrade is installed" has 99.0.0-r1 "opkg status openclash-office"
check "it keeps the state, the settings and the user" vm "[ \"\$(uci get oc-office.office.enabled)\" = 1 ] && grep -q blake /etc/oc-office/state.json && grep -q ^ocportal: /etc/passwd && [ \"\$(md5sum /etc/oc-office/state.json | cut -c1-32)\" = \"\$(cat /tmp/state.md5)\" ]"
check "the new version runs" until_ok 15 "oc-office engineers | grep -q blake"
check "and so does its portal" until_ok 15 "[ \$(netstat -lntp | grep -c oc-portal) = 62 ]"
check "and the portal's user can still reach its socket" until_ok 15 "$(as ocportal:ocportal oc-portal -check)"

echo "== remove"
vm '/etc/init.d/oc-office stop; sleep 1; cp /usr/sbin/oc-officed /tmp/oc-officed.real
   printf "#!/bin/sh\nexport OC_FAKE_WORLD=/tmp/fake-world.json OC_FAKE_LIVE=1\nexec /tmp/oc-officed-fake \"\$@\"\n" > /usr/sbin/oc-officed; /etc/init.d/oc-office start; sleep 2
   opkg remove openclash-office' > /work/remove.log 2>&1; rc=$?
check "the package is removed" [ "$rc" = 0 ]
check "and has taken down every network, instance and password first" vm "! grep -qE '\"vlan\"|sub.example' /tmp/fake-world.json && ! grep -q '10.40' /tmp/fake-world.json"
sleep 3
snapshot /work/removed
check "the router is as before the install" same /work/before /work/removed
luci_gone
check "the flows through instance 1 never broke, start to end" flows
touch /tmp/office-cont.json.stop
python3 -c 'import json; d=json.load(open("/tmp/office-cont.json")); print("flows: ticks=%s tcp_resets=%s udp_sent=%s udp_lost=%s" % (d["ticks"], d["tcp_resets"], d["udp_sent"], d["udp_lost"]))'
echo "DONE fails=$FAILS"
[ "$FAILS" = 0 ]
