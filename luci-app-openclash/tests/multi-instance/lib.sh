#!/bin/sh
# Helpers for the multi-instance checks (TXE-12019). They run on an OpenWrt test router,
# never on a production one: they start, stop and reconfigure instances 1 and 2.

LUCI="http://127.0.0.1/cgi-bin/luci"
JAR="/tmp/mi-test.jar"
FAILS=0

pass() { echo "PASS $T: $*"; }
fail() { echo "FAIL $T: $*"; FAILS=$((FAILS + 1)); }

# pid of the core of instance n (the clash process started with "-d <home> -f")
core_pid() {
   OC_INSTANCE="$1" sh -c '. /usr/share/openclash/instance.sh; oc_core_pids' | head -1
}

wait_core() { # wait_core <n> <up|down> [seconds]
   local i=0
   while [ "$i" -lt "${3:-60}" ]; do
      if [ "$2" = up ]; then [ -n "$(core_pid "$1")" ] && return 0
      else [ -z "$(core_pid "$1")" ] && return 0; fi
      sleep 1; i=$((i + 1))
   done
   return 1
}

luci_login() {
   rm -f "$JAR"
   curl -s -c "$JAR" -o /dev/null -d 'luci_username=root&luci_password=' "$LUCI/"
}

# luci <instance> <path> [curl args...]: request an OpenClash page as the browser would,
# with the instance selected by the oc_instance cookie
luci() {
   local n="$1" path="$2"; shift 2
   curl -s -m 60 -b "$JAR" -b "oc_instance=$n" "$LUCI/admin/services/openclash/$path" "$@"
}

# restart_wait n: restart instance n and wait until its start finished (firewall rules and
# the custom firewall script come after the core is up)
restart_wait() {
   local n="$1" log i=0 before
   [ "$n" = 1 ] && log=/tmp/openclash.log || log="/tmp/openclash_$n.log"
   before=$(grep -c "OpenClash Start Successful" "$log" 2>/dev/null)
   if [ "$n" = 1 ]; then /etc/init.d/openclash restart >/dev/null 2>&1; else "/etc/init.d/openclash_$n" restart >/dev/null 2>&1; fi
   while [ "$i" -lt 120 ]; do
      [ "$(grep -c "OpenClash Start Successful" "$log" 2>/dev/null)" -gt "${before:-0}" ] && return 0
      sleep 1; i=$((i + 1))
   done
   return 1
}
