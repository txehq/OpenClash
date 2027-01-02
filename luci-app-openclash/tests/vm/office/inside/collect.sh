#!/bin/sh
# collect.sh: everything of the router a snapshot holds (TXE-13741), run on the VM by snapshot.sh.
# Read only. Each source is one section, "=== begin <name>" to "=== end <name> rc=<status>", and
# the last line is "=== done": compare.py takes a section that is missing, cut short or failed as
# unread, never as unchanged.
sec() { # sec <name> <command...>
   local n=$1 rc; shift
   echo "=== begin $n"; "$@"; rc=$?; echo; echo "=== end $n rc=$rc"
}
procs() { # pid ppid comm start-time of every process
   local d l r
   for d in /proc/[0-9]*; do
      read -r l < "$d/stat" 2>/dev/null || continue
      r=${l##*) }; set -- $r
      shift; r=$1; shift 18
      echo "${d#/proc/} $r $1 $(cat "$d/comm" 2>/dev/null)"
   done
}
files() {
   # /etc/config is read as uci; what OpenClash's core rewrites while it runs, and the log-like
   # history of its groups, are not configuration; cron.update is crond's own "read your tables
   # again" mark, which it deletes
   # (busybox find returns 0 when what it runs with -exec fails, so it only lists)
   local l f t
   l=$(find /etc -type f ! -path '/etc/config/*' ! -path /etc/crontabs/cron.update ! -path '/etc/openclash*/cache.db' ! -path '/etc/openclash*/history/*') || return 1
   echo "$l" | tr '\n' '\0' | xargs -0 sha256sum || return 1
   l=$(find /etc -type l) || return 1
   while read -r f; do t=$(readlink "$f") || return 1; echo "link:$t $f"; done <<-EOF
	$l
	EOF
}
clash_api() { # selection and mode of every instance, from the core's own API
   local u port sec out n=0
   for u in $(cd /etc/config && ls | grep -E '^openclash(_[0-9]+)?$'); do
      [ "$(uci -q get $u.config.enable)" = 1 ] || { echo "$u disabled"; n=1; continue; }
      port=$(uci -q get $u.config.cn_port) sec=$(uci -q get $u.config.dashboard_password)
      out=$(curl -sf -m 5 -H "Authorization: Bearer $sec" "http://127.0.0.1:$port/proxies") || { echo "$u no-answer"; n=1; continue; }
      echo "$u proxies $(echo "$out" | tr -d '\n')"
      out=$(curl -sf -m 5 -H "Authorization: Bearer $sec" "http://127.0.0.1:$port/configs") || { echo "$u no-answer"; n=1; continue; }
      echo "$u configs $(echo "$out" | tr -d '\n')"
      # where a connection given to this instance leaves from, whoever its clients are
      port=$(uci -q get $u.config.mixed_port) sec=$(uci -q get "$u.@authentication[0].username"):$(uci -q get "$u.@authentication[0].password")
      echo "$u exit $(curl -sf -m 8 -U "$sec" -x "http://127.0.0.1:$port" http://203.0.113.200/ || echo no connection)"
      n=1
   done
   [ "$n" = 1 ] || echo "no-instance"
}
# firewall4's own first rule has another handle after every reload of its rule set
fw4made() { nft -a list chain inet fw4 input | sed -n 's/.*comment "!fw4: Handle inbound flows" # handle \([0-9]*\)$/\1/p'; }
route6() { ip -j -6 route show table all; }
sysctls() { # an unset stable_secret cannot be read; any other error is one
   local o; o=$(sysctl -a 2>&1)
   echo "$o" | grep '^sysctl:' | grep -v "key 'net\.ipv6\.conf\..*\.stable_secret'" && return 1
   echo "$o" | grep -E '^net\.(ipv4|ipv6|netfilter|bridge)\.'
}

sec boot cat /proc/sys/kernel/random/boot_id
sec link ip -j -d link show
sec addr ip -j addr show
sec route4 ip -j -4 route show table all
sec route6 route6
sec rule4 ip -j -4 rule show
sec rule6 ip -j -6 rule show
sec nft nft list ruleset
sec nfttables nft -a list tables
sec fw4made fw4made
sec services ubus call service list
sec procs procs
sec leases cat /tmp/dhcp.leases
sec uci uci show
sec files files
sec listen netstat -lntup
sec ports cat /proc/sys/net/ipv4/ip_local_port_range /proc/net/udp /proc/net/udp6
sec sysctl sysctls
sec packages opkg list-installed
sec clash clash_api
sec disk df -k /
echo "=== done"
