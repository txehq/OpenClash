#!/bin/sh
# Checks of a catch-all instance 1 next to instance 2 (TXE-12019, review 3 of PR #1), one per
# finding. Test router only: they restart instances 1 and 2 and reconfigure them. Instance 1
# serves every source, instance 2 serves 10.40.0.0/24 with b.yaml (/tmp/b.yaml). A firewall
# reload drops ssh sessions, so run it detached like run.sh:
#   setsid sh /root/mi-tests/run-catchall.sh [check...] > /tmp/mi-catchall.out 2>&1 &

D=$(dirname "$0")
. "$D/lib.sh"
RS=/usr/share/openclash/openclash_instance.sh

ca_setup() {
   uci -q delete openclash.config.instance_src_cidr
   uci set openclash.config.enable_redirect_dns=1
   uci commit openclash
   [ -f /etc/config/openclash_3 ] && sh "$RS" remove 3 >/dev/null 2>&1
   sh "$D/rollout-b.sh" >/dev/null 2>&1
   uci -q delete openclash_2.config.instance_src_cidr
   uci add_list openclash_2.config.instance_src_cidr=10.40.0.0/24
   uci set openclash_2.config.enable_redirect_dns=2
   uci commit openclash_2
   restart_wait 2
   # instance 1 last: its rules at position 0 come before instance 2's
   restart_wait 1
   sleep 3
}

# instance 1's DNS hijack rules in dstnat
hijack1() { nft -a list chain inet fw4 dstnat | grep 'OpenClash DNS Hijack' | grep -v '\[oc[2-9]\]'; }

c01_base_guard() {
   # finding 1: every rule instance 1 puts in fw4's base chains skips the other instances'
   # sources, and check-ranges finds one that does not
   T=c01
   local r h t out rc
   r=$(hijack1)
   if [ -z "$r" ]; then fail "instance 1 has no DNS hijack rule with enable_redirect_dns=1"; return; fi
   if echo "$r" | grep -vq 'saddr != @openclash_excl'; then fail "instance 1 DNS hijack without exclusion guard: $(echo "$r" | head -1 | sed 's/^[[:space:]]*//')"
   else pass "instance 1 DNS hijack guarded: $(echo "$r" | head -1 | sed 's/^[[:space:]]*//' | cut -c1-90)..."; fi
   out=$(sh "$RS" check-ranges 2>&1); rc=$?
   [ "$rc" = 0 ] && pass "check-ranges: $out" || fail "check-ranges rc=$rc: $out"
   # take the guard off by hand: check-ranges finds it, apply-ranges puts it back in place
   h=$(echo "$r" | head -1 | sed 's/.*# handle //')
   t=$(echo "$r" | head -1 | sed 's/ # handle.*//; s/^[[:space:]]*//; s/^ip saddr != @openclash_excl //')
   case "$t" in "meta nfproto "*) ;; *) t="meta nfproto ipv4 $t" ;; esac
   nft replace rule inet fw4 dstnat handle "$h" $t
   out=$(sh "$RS" check-ranges 2>&1); rc=$?
   if [ "$rc" != 0 ] && echo "$out" | grep -q "handle $h) has no guard"; then pass "unguarded rule found: $(echo "$out" | grep "handle $h" | cut -c1-110)"
   else fail "check-ranges rc=$rc with the guard of handle $h taken off: $out"; fi
   sh "$RS" apply-ranges >/dev/null 2>&1
   if hijack1 | grep "# handle $h\$" | grep -q 'saddr != @openclash_excl' && sh "$RS" check-ranges >/dev/null 2>&1; then
      pass "apply-ranges put the guard back on handle $h"
   else fail "after apply-ranges: $(hijack1 | grep "# handle $h\$")"; fi
}

c02_down_instance() {
   # finding 2: an enabled instance that does not run (empty list, refused) neither keeps
   # instance 1 from starting nor takes instance 2's sources out of its exclusions
   T=c02
   local p1
   sh "$RS" add 3 >/dev/null 2>&1
   uci set openclash_3.config.enable=1; uci commit openclash_3
   if restart_wait 1 && [ -n "$(core_pid 1)" ]; then pass "instance 1 restarted next to enabled, stopped instance 3 without a list"
   else fail "instance 1 did not start: $(grep 'Not Started' /tmp/openclash.log | tail -1)"; fi
   sleep 3
   if nft get element inet fw4 openclash_excl '{ 10.40.0.1 }' >/dev/null 2>&1; then pass "10.40.0.0/24 of running instance 2 excluded from instance 1"
   else fail "10.40.0.1 not excluded from instance 1: $(nft list set inet fw4 openclash_excl 2>&1 | grep -E 'elements|Error' | head -1)"; fi
   sh "$RS" remove 3 >/dev/null 2>&1
   p1=$(core_pid 1)
   [ -n "$p1" ] || { restart_wait 1; sleep 3; }
}

c03_reload_keeps() {
   # finding 3: a firewall reload of instance 2 keeps its sources excluded from instance 1
   # (its core keeps serving them); only a stop gives them back. A lookup that nft itself
   # fails (EINTR while a transaction commits, TXE-13008) is no answer: it is counted apart
   # and the sample is taken again. Only "No such file or directory" (the element or the set
   # is gone) is a miss.
   T=c03
   local seen=0 miss=0 back=0 nfterr=0 t0 err firsterr="" missat=""
   /etc/init.d/openclash_2 reload manual >/dev/null 2>&1 &
   # until the reload ended and instance 2's rules are back (its source set), at most 90 s
   t0=$(date +%s)
   while [ $(($(date +%s) - t0)) -lt 90 ]; do
      if err=$(nft get element inet fw4 openclash_excl '{ 10.40.0.1 }' 2>&1 >/dev/null); then seen=$((seen + 1))
      elif echo "$err" | grep -q 'No such file or directory'; then
         miss=$((miss + 1)); [ -n "$missat" ] || missat="$(cut -d' ' -f1 /proc/uptime)s: $(nft list set inet fw4 openclash_excl 2>&1 | tr -d '\n\t' | sed 's/.*elements = //' | cut -c1-60)"
      else nfterr=$((nfterr + 1)); [ -n "$firsterr" ] || firsterr=$(echo "$err" | head -1); continue; fi
      if ! kill -0 $! 2>/dev/null && nft list set inet fw4 oc2_openclash_src >/dev/null 2>&1 && \
         nft list chain inet fw4 dstnat | grep -q 'jump oc2_openclash'; then
         back=$((back + 1)); [ "$back" -ge 20 ] && break
      fi
   done
   [ "$nfterr" -gt 0 ] && echo "c03: $nfterr lookups failed in nft itself and were taken again: $firsterr"
   [ "$miss" = 0 ] && [ "$seen" -gt 0 ] && pass "10.40.0.1 excluded in all $seen samples during the reload" \
      || fail "10.40.0.1 missing from openclash_excl in $miss of $((seen + miss)) samples during the reload (first at $missat)"
   sh "$RS" check-ranges >/dev/null 2>&1 && pass "check-ranges matches after the reload" || fail "check-ranges after the reload: $(sh "$RS" check-ranges 2>&1 | head -2)"
}

c07_apply_mid_reload() {
   # TXE-13008: an apply-ranges while instance 2 rebuilds its rules (its source set deleted by
   # revert_firewall, not yet added by set_firewall; LuCI's Save & Apply, another instance's
   # start or a fw4 reload run one) keeps instance 2's sources excluded: its core still serves
   # them. A real stop of instance 2 still gives them back, also with an apply-ranges in the
   # middle of that stop.
   T=c07
   local i=0 pid st v6
   uci add_list openclash_2.config.instance_src_cidr=2001:db8:40::/48; uci commit openclash_2
   sh "$RS" apply-ranges >/dev/null 2>&1
   /etc/init.d/openclash_2 reload manual >/dev/null 2>&1 &
   pid=$!
   while nft list set inet fw4 oc2_openclash_src >/dev/null 2>&1 && [ "$i" -lt 2000 ]; do i=$((i + 1)); done
   if nft list set inet fw4 oc2_openclash_src >/dev/null 2>&1; then
      fail "oc2_openclash_src never absent during the reload: the window was not reached"
   else
      sh "$RS" apply-ranges >/dev/null 2>&1
      nft get element inet fw4 openclash_excl '{ 10.40.0.1 }' >/dev/null 2>&1 && st=kept || st=missing
      nft get element inet fw4 openclash_excl6 '{ 2001:db8:40::1 }' >/dev/null 2>&1 && v6=kept || v6=missing
      [ "$st" = kept ] && [ "$v6" = kept ] && pass "apply-ranges mid-reload: 10.40.0.1 and 2001:db8:40::1 still excluded from instance 1" \
         || fail "apply-ranges mid-reload: 10.40.0.1 $st, 2001:db8:40::1 $v6 in openclash_excl/openclash_excl6 [$(nft list set inet fw4 openclash_excl 2>&1 | tr -d '\n\t' | sed 's/.*elements = //' | cut -c1-60)]"
   fi
   wait $pid
   i=0; while [ "$i" -lt 60 ] && ! nft list chain inet fw4 dstnat | grep -q 'jump oc2_openclash'; do sleep 1; i=$((i + 1)); done
   sleep 5
   # a stop for good, with an apply-ranges after the stop's own one and before its core is gone
   # (as another instance's start would run it then): the core is held (SIGSTOP) once the
   # stop deleted the source set, so it lives on as it does until procd's kill takes effect
   /etc/init.d/openclash_2 stop >/dev/null 2>&1 &
   pid=$!; i=0; cp2=""
   while nft list set inet fw4 oc2_openclash_src >/dev/null 2>&1 && [ "$i" -lt 2000 ]; do i=$((i + 1)); done
   cp2=$(core_pid 2); [ -n "$cp2" ] && kill -STOP $cp2
   i=0; while nft get element inet fw4 openclash_excl '{ 10.40.0.1 }' >/dev/null 2>&1 && [ "$i" -lt 20 ]; do sleep 1; i=$((i + 1)); done
   if [ -n "$cp2" ] && [ -d "/proc/$cp2" ]; then
      sh "$RS" apply-ranges >/dev/null 2>&1
      echo "c07: apply-ranges mid-stop, core $cp2 of instance 2 held"
   else fail "the core of instance 2 was gone before the stop deleted its rules: the mid-stop window was not reached"; fi
   [ -n "$cp2" ] && kill -CONT $cp2 2>/dev/null
   wait $pid
   wait_core 2 down 30
   if nft get element inet fw4 openclash_excl '{ 10.40.0.1 }' >/dev/null 2>&1 || nft get element inet fw4 openclash_excl6 '{ 2001:db8:40::1 }' >/dev/null 2>&1; then
      fail "after a stop of instance 2 its sources are still excluded from instance 1"
   else pass "a stop of instance 2 gives 10.40.0.0/24 and 2001:db8:40::/48 back to instance 1"; fi
   uci del_list openclash_2.config.instance_src_cidr=2001:db8:40::/48; uci commit openclash_2
   restart_wait 2; sleep 3
   nft get element inet fw4 openclash_excl '{ 10.40.0.1 }' >/dev/null 2>&1 && pass "instance 2 started again, 10.40.0.1 excluded" \
      || fail "instance 2 started again, 10.40.0.1 not excluded"
}

c05_self_overlap() {
   # finding 5: a list that overlaps itself (a duplicate, a CIDR inside another) still starts;
   # nft merges the elements
   T=c05
   uci -q delete openclash_2.config.instance_src_cidr
   for c in 10.40.0.0/24 10.40.0.0/25 10.40.0.0/24; do uci add_list openclash_2.config.instance_src_cidr=$c; done
   uci commit openclash_2
   if restart_wait 2 && [ -n "$(core_pid 2)" ]; then pass "instance 2 started with 10.40.0.0/24 10.40.0.0/25 10.40.0.0/24: $(nft list set inet fw4 oc2_openclash_src | grep elements | sed 's/^[[:space:]]*//')"
   else fail "instance 2 with an overlapping list: $(grep 'Not Started' /tmp/openclash_2.log | tail -1)"; fi
   sleep 3
   sh "$RS" check-ranges >/dev/null 2>&1 && pass "check-ranges matches" || fail "check-ranges: $(sh "$RS" check-ranges 2>&1 | head -2)"
   uci -q delete openclash_2.config.instance_src_cidr
   uci add_list openclash_2.config.instance_src_cidr=10.40.0.0/24; uci commit openclash_2
   sh "$RS" apply-ranges >/dev/null 2>&1
}

c06_v6_drift() {
   # finding 6: IPv6 lists are compared in nft's form (lower case, compressed, merged)
   T=c06
   local out rc
   uci add_list openclash_2.config.instance_src_cidr=2001:DB8::/33
   uci add_list openclash_2.config.instance_src_cidr=2001:db8:8000::/33
   uci commit openclash_2
   sh "$RS" apply-ranges >/dev/null 2>&1
   out=$(sh "$RS" check-ranges 2>&1); rc=$?
   [ "$rc" = 0 ] && pass "2001:DB8::/33 + 2001:db8:8000::/33 live as [$(nft list set inet fw4 oc2_openclash_src6 | grep elements | sed 's/.*{ //; s/ }//')], check-ranges: $out" \
      || fail "check-ranges rc=$rc for a correct IPv6 set: $(echo "$out" | head -2)"
   nft delete element inet fw4 oc2_openclash_src6 '{ 2001:db8:8000::/33 }' 2>/dev/null || {
      nft flush set inet fw4 oc2_openclash_src6; nft add element inet fw4 oc2_openclash_src6 '{ 2001:db8::/33 }'; }
   out=$(sh "$RS" check-ranges 2>&1); rc=$?
   [ "$rc" != 0 ] && echo "$out" | grep -q "oc2_openclash_src6" && pass "a missing IPv6 half found: $(echo "$out" | grep src6 | head -1)" \
      || fail "check-ranges rc=$rc with half of the IPv6 range gone: $out"
   uci del_list openclash_2.config.instance_src_cidr=2001:DB8::/33
   uci del_list openclash_2.config.instance_src_cidr=2001:db8:8000::/33
   uci commit openclash_2
   sh "$RS" apply-ranges >/dev/null 2>&1
}

[ "${CA_SETUP:-1}" = 1 ] && ca_setup
TESTS="${*:-c01_base_guard c02_down_instance c03_reload_keeps c05_self_overlap c06_v6_drift c07_apply_mid_reload}"
for t in $TESTS; do "$t"; done
echo "DONE failures=$FAILS"
