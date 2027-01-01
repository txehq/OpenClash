#!/bin/sh
# dhcp.sh <client> [udhcpc options]: get or renew the client's DHCP lease, put it on the client's
# eth0 and print it as "ip=... mask=... router=... dns=... domain=... lease=...". Exits 1 without one.
# As udhcpc's script it is called with the event in $1 and the lease in the environment.
case "${1:-}" in
   deconfig|leasefail|nak) exit 0 ;;
   bound|renew)
      if ! ip -4 addr show dev eth0 | grep -q "inet $ip/"; then
         ip -4 addr flush dev eth0; ip addr add "$ip/${mask:-24}" dev eth0
      fi
      ip route replace default via "${router%% *}"
      echo "ip=$ip mask=${mask:-} router=${router:-} dns=${dns:-} domain=${domain:-} lease=${lease:-}" > "$OFFICE_LEASE"
      exit 0 ;;
esac
c=$1; shift
export OFFICE_LEASE=/run/office/$c.lease
# a client that holds an address asks to keep it, and starts from nothing only when it is refused
# (or when udhcpc options are given)
if [ $# = 0 ] && [ -s "$OFFICE_LEASE" ]; then
   held=$(sed 's/^ip=\([^ ]*\) .* router=\([^ ]*\) .*/\1 \2/' "$OFFICE_LEASE")
   # shellcheck disable=SC2086
   new=$(ip netns exec "$c" "$(dirname "$(readlink -f "$0")")/renew.py" "$c" $held); rc=$?
   [ "$rc" = 0 ] && { echo "$new" > "$OFFICE_LEASE"; echo "$new"; exit 0; }
   [ "$rc" = 3 ] || exit 1
   rm -f "$OFFICE_LEASE"
fi
ip netns exec "$c" udhcpc -i eth0 -n -q -f -t 5 -T 2 -A 1 -x "hostname:$c" -s "$(readlink -f "$0")" "$@" >/run/office/$c.udhcpc 2>&1
[ -s "$OFFICE_LEASE" ] && cat "$OFFICE_LEASE"
