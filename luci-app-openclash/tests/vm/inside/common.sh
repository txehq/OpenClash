#!/bin/bash
# Helpers of the scripts that run inside the test container (TXE-12963). /src is
# luci-app-openclash/tests (read-only), /state the setup's state directory, /work this
# container's own directory.
VMI=/src/vm/inside
export PATH="$VMI:$PATH"
vm() { "$VMI/vmssh" "$@"; }

# net_up: client networks and test exits (idempotent)
net_up() {
   "$VMI/net-up.sh" >/dev/null
   if ! pgrep -f "python3 $VMI/exits.py" >/dev/null; then
      setsid python3 "$VMI/exits.py" > /work/exits.log 2>&1 < /dev/null &
      for i in $(seq 1 20); do curl -s -m 2 --socks5-hostname 127.0.0.1:10801 http://whoami.test:8099/x >/dev/null && break; sleep 0.5; done
   fi
}

# boot <img>: start the VM on <img> and wait for its ssh
boot() {
   "$VMI/vm-start.sh" "$1" || return 1
   for i in $(seq 1 90); do vm true 2>/dev/null && return 0; sleep 2; done
   echo "VM on $1 did not answer ssh; console tail:"; tail -20 "$1.console"; return 1
}

# halt <img>: power the VM off and wait for qemu to exit
halt() {
   local pid; pid=$(cat "$1.pid" 2>/dev/null)
   vm "sync; poweroff" >/dev/null 2>&1
   for i in $(seq 1 60); do [ -n "$pid" ] && kill -0 "$pid" 2>/dev/null || return 0; sleep 1; done
   kill "$pid" 2>/dev/null; sleep 2
}

# vmrun <out-name> <seconds> <cmd>: run cmd on the VM detached from ssh (a firewall reload drops
# the session) with /root/mi-tests/detached.sh, wait until it finished, print its output.
# Returns 124 if it did not finish in time, 125 if it could not be started.
vmrun() {
   local out="/tmp/$1.out" i=0
   # detached.sh removes what an earlier run of this name left; without that it would be taken for this one's
   vm "rm -f $out $out.done && sh /root/mi-tests/detached.sh $out $3" || { echo "could not start: $3"; return 125; }
   while [ "$i" -lt "$2" ]; do
      vm "[ -f $out.done ]" 2>/dev/null && { vm "cat $out"; return 0; }
      sleep 2; i=$((i + 2))
   done
   vm "cat $out" 2>/dev/null; echo "TIMEOUT after $2 s: $3"; return 124
}

# push_tests: tests/multi-instance to /root/mi-tests and tests/release to /root/rel-tests on
# the VM, b.yaml to /tmp/b.yaml
push_tests() {
   tar -czf - -C /src/multi-instance . | vm "rm -rf /root/mi-tests; mkdir -p /root/mi-tests; tar -xzf - -C /root/mi-tests" &&
   tar -czf - -C /src release | vm "rm -rf /root/rel-tests; mkdir -p /root/rel-tests; tar -xzf - -C /root/rel-tests" &&
   vm "cat > /tmp/b.yaml" < "$VMI/b.yaml" &&
   vm "[ -f /root/mi-tests/run.sh ] && [ -f /root/mi-tests/detached.sh ] && [ -f /root/rel-tests/release/updater-source.sh ] && [ -s /tmp/b.yaml ]"
}
