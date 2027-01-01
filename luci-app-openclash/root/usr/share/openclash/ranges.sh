#!/bin/sh
# Source ranges of the OpenClash instances, applied to the live firewall (TXE-12019,
# docs/multi-instance.md "Live source ranges"). Sourced by openclash_instance.sh:
#   apply-ranges   push every instance's source CIDRs (UCI) into the live nft sets, and the
#                  exclusions of a catch-all instance 1, in one nft transaction
#   check-ranges   compare the live sets and exclusion rules with what a full regeneration
#                  produces; prints DRIFT lines and exits 1 when they differ
#
# What is live-applied, and what a start or a firewall reload generates (set_firewall calls
# apply-ranges at its end, so both go through the same code):
# - instance N (from 2) and an instance 1 with source CIDRs guard their prerouting rules with
#   the set <pfx>openclash_src (and openclash_src6); its elements are the UCI list.
# - instance 1 without source CIDRs serves every source. While another instance exists
#   (/etc/config/openclash_N), it gets the sets openclash_excl and openclash_excl6 and, as
#   the first rules of each of its prerouting-side chains, one return rule per family:
#     ip saddr @openclash_excl counter return comment "OpenClash Instance Exclusion"
#   (ip6 saddr @openclash_excl6 in the IPv6 chains), like upstream's lan_ac return rules.
#   The sets hold what the live source sets of the instances that are up hold, so instance 1
#   never takes the sources a running instance serves, even when a list in UCI is refused.
#   An instance whose core runs while it rebuilds its rules (a reload: no source set for a
#   moment) keeps its UCI sources in them; only its stop gives them back (TXE-13008).
#   Its own rules directly in fw4's base chains (DNS hijack, QUIC and ICMP rejects, its
#   jumps: the choice is OC_GUARD_AWK of nft.sh) carry "ip saddr != @openclash_excl" or
#   "ip6 saddr != @openclash_excl6" then; a rule that lacks it gets it by "replace rule",
#   which keeps its handle and counters. An instance with source CIDRs has the same rules
#   guarded by its own set, and gets a missing guard the same way.
# Only set elements, these exclusion rules and these guards change; no core is restarted.
# A change between "serves every source" and "has source CIDRs" changes the rules
# themselves and needs a restart of that instance.

# OC_GUARD_AWK, the one choice of the rules that carry a source guard
. /usr/share/openclash/nft.sh

OC_RANGES_COMMENT="OpenClash Instance Exclusion"
OC_RANGES_V4_CHAINS="openclash openclash_mangle openclash_dns_redirect"
OC_RANGES_V6_CHAINS="openclash_v6 openclash_mangle_v6 openclash_dns_redirect"

oc_ranges_nft_bin() {
   local b
   for b in /usr/sbin/nft /sbin/nft /usr/bin/nft; do
      [ -x "$b" ] && { echo "$b"; return 0; }
   done
   return 1
}
OC_RANGES_NFT="$(oc_ranges_nft_bin)"

oc_rnft() { "$OC_RANGES_NFT" "$@"; }
oc_has_set() { oc_rnft list set inet fw4 "$1" >/dev/null 2>&1; }
oc_has_chain() { oc_rnft list chain inet fw4 "$1" >/dev/null 2>&1; }
oc_pfx() { [ "$1" = 1 ] || echo "oc$1_"; }
oc_pkg() { [ "$1" = 1 ] && echo openclash || echo "openclash_$1"; }
oc_cidrs() { uci -q get "$(oc_pkg "$1").config.instance_src_cidr"; }
oc_v4() { for c in "$@"; do case "$c" in *:*) ;; *) echo "$c" ;; esac; done; }
oc_v6() { for c in "$@"; do case "$c" in *:*) echo "$c" ;; esac; done; }

# instances that exist: 1 and every N with a UCI file
oc_ranges_instances() {
   oc_instance_list
}

oc_others_exist() {
   [ "$(oc_ranges_instances | grep -vc '^1$')" -gt 0 ]
}

# the firewall rules of instance n are in place
oc_inst_up() {
   local c
   oc_has_set "$(oc_pfx "$1")openclash_src" && return 0
   [ "$1" = 1 ] || return 1
   for c in openclash openclash_mangle openclash_v6 openclash_mangle_v6; do
      oc_has_chain "$c" && return 0
   done
   return 1
}

# instance 1 serves every source (no guard set) and is up, or is setting up its firewall
# (OC_RANGES_INST1_START=1 from its set_firewall, before it adds its rules). Its core runs then:
# an apply-ranges of another instance in that moment must not delete the exclusion sets its
# rules are about to name, or those rules fail and it serves nobody (TXE-13739)
oc_inst1_catch_all() {
   oc_has_set openclash_src && return 1
   [ "$OC_RANGES_INST1_START" = 1 ] || oc_inst_up 1 || \
      { [ -z "$(oc_cidrs 1)" ] && [ ! -e /tmp/lock/openclash.stopped ] && [ -n "$(oc_core_pids 1)" ]; }
}

# what the live source sets of the up instances but 1 hold, one element per line
# instance n (not 1) rebuilds its rules: its core runs, but its source set is gone (revert_firewall
# of a reload or of a fw4 reload, until set_firewall adds it again), and it is not stopping for
# good (its stop writes /tmp/lock/openclash_n.stopped before its rules go, its next start
# removes it). Its UCI sources stay excluded from instance 1 meanwhile: its core still serves
# them (TXE-13008). An instance with config.external_firewall=1 never has a source set here, and
# its sources are never instance 1's, whether its core runs or not (TXE-13749)
oc_rebuilding() {
   [ "$1" -ge 10 ] && [ "$(uci -q get "$(oc_pkg "$1").config.external_firewall")" = 1 ] && return 0
   [ "$1" != 1 ] && [ ! -e "/tmp/lock/openclash_$1.stopped" ] && [ -n "$(oc_core_pids "$1")" ]
}

oc_claimed_live() {
   local n c
   for n in $(oc_ranges_instances); do
      [ "$n" = 1 ] && continue
      if ! oc_has_set "oc${n}_openclash_src"; then
         oc_rebuilding "$n" && for c in $(oc_cidrs "$n"); do echo "$c"; done
         continue
      fi
      oc_set_elems "oc${n}_openclash_src"
      oc_set_elems "oc${n}_openclash_src6"
   done
}

# elements of a live set, one per line, sorted; /32 and /128 written as plain addresses
oc_set_elems() {
   oc_rnft list set inet "${2:-fw4}" "$1" 2>/dev/null | awk '
      /elements = \{/ { on = 1; sub(/.*elements = \{/, "") }
      on { line = $0; sub(/\}.*/, "", line); n = split(line, a, /[ ,\t]+/)
           for (i = 1; i <= n; i++) if (a[i] != "") print a[i]
           if ($0 ~ /\}/) on = 0 }' | sort
}

# IPv6 CIDRs as nft lists them in an auto-merge set (lower case, compressed, merged): put
# into a set of a scratch table, listed, the table deleted
oc_canon6() {
   local t="oc_ranges_canon_$$" f="/tmp/openclash_ranges_canon.$$" list
   list=$(echo "$@" | tr ' ' '\n' | awk 'NF { printf "%s%s", (n++ ? ", " : ""), $0 }')
   [ -n "$list" ] || return 0
   printf 'add table inet %s\nadd set inet %s s { type ipv6_addr; flags interval; auto-merge; }\nadd element inet %s s { %s }\n' \
      "$t" "$t" "$t" "$list" > "$f"
   oc_rnft -f "$f" 2>/dev/null && oc_set_elems s "$t"
   oc_rnft delete table inet "$t" 2>/dev/null
   rm -f "$f"
}

# the live set covers exactly the given CIDRs: IPv4 compared as address intervals, IPv6 in
# the form nft gives it
oc_same() { # <set> <cidr...>
   local set="$1"
   shift
   case "$set" in
      *6) [ "$(oc_canon6 "$@" | oc_join)" = "$(oc_set_elems "$set" | oc_join)" ] ;;
      *) [ "$(echo "$@" | tr ' ' '\n' | oc_norm | oc_join)" = "$(oc_set_elems "$set" | oc_norm | oc_join)" ] ;;
   esac
}
oc_raw() { oc_set_elems "$1" | oc_join; }

oc_join() { awk 'NF { printf "%s%s", (n++ ? " " : ""), $0 }'; }
# a list of IPv4 CIDRs, addresses or a-b ranges as the merged intervals it covers (nft
# merges adjacent elements of an auto-merge set); IPv6 entries are kept as written
oc_norm() {
   awk '
      function ip(a,   o) { split(a, o, "."); return ((o[1] * 256 + o[2]) * 256 + o[3]) * 256 + o[4] }
      NF == 0 { next }
      /:/ { sub(/\/128$/, ""); v6[$0] = 1; next }
      {
         if (index($0, "-")) { split($0, r, "-"); s = ip(r[1]); e = ip(r[2]) }
         else { split($0, c, "/"); l = (c[2] == "") ? 32 : c[2] + 0; sz = 2 ^ (32 - l)
                s = int(ip(c[1]) / sz) * sz; e = s + sz - 1 }
         n++; S[n] = s; E[n] = e
      }
      END {
         for (i = 1; i <= n; i++) for (j = i + 1; j <= n; j++) if (S[j] < S[i]) {
            t = S[i]; S[i] = S[j]; S[j] = t; t = E[i]; E[i] = E[j]; E[j] = t }
         for (i = 1; i <= n; i++) {
            if (i > 1 && S[i] <= ce + 1) { if (E[i] > ce) ce = E[i]; continue }
            if (i > 1) printf "%.0f-%.0f\n", cs, ce
            cs = S[i]; ce = E[i]
         }
         if (n) printf "%.0f-%.0f\n", cs, ce
         for (a in v6) print a
      }' | sort
}

# "add element" line for a set and a list of CIDRs (nothing when the list is empty)
oc_elem_line() {
   local set="$1" list
   shift
   list=$(echo "$@" | tr ' ' '\n' | awk 'NF { printf "%s%s", (n++ ? ", " : ""), $0 }')
   [ -n "$list" ] && echo "add element inet fw4 $set { $list }"
}

# rules of a chain in order: "<handle> X4|X6|O"
oc_chain_layout() {
   oc_rnft -a list chain inet fw4 "$1" 2>/dev/null | awk -v c="$OC_RANGES_COMMENT" '
      /# handle/ && !/chain / {
         h = $0; sub(/.*# handle /, "", h)
         k = "O"
         if (index($0, "comment \"" c "\"")) k = (index($0, "ip6 saddr @openclash_excl6")) ? "X6" : "X4"
         print h, k
      }'
}

# the exclusion rules of a chain are right: one per wanted family, all before the other rules
oc_chain_ok() { # <chain> <want4 0|1> <want6 0|1>
   oc_chain_layout "$1" | awk -v w4="$2" -v w6="$3" '
      { if ($2 == "O") seen_o = 1; else { if (seen_o) bad = 1; n[$2]++ } }
      END { if (bad || (n["X4"] + 0) != w4 || (n["X6"] + 0) != w6) exit 1 }'
}

# batch lines that make the exclusion rules of a chain right (empty when they are)
oc_chain_fix() { # <chain> <want4> <want6>
   local h k
   oc_chain_ok "$@" && return 0
   oc_chain_layout "$1" | while read -r h k; do
      [ "$k" != "O" ] && echo "delete rule inet fw4 $1 handle $h"
   done
   # inserted at the top: the IPv6 rule first, so the IPv4 one ends up first
   [ "$3" = 1 ] && echo "insert rule inet fw4 $1 ip6 saddr @openclash_excl6 counter return comment \"$OC_RANGES_COMMENT\""
   [ "$2" = 1 ] && echo "insert rule inet fw4 $1 ip saddr @openclash_excl counter return comment \"$OC_RANGES_COMMENT\""
}

# which families of exclusion rule a chain of instance 1 gets
oc_chain_wants() { # <chain> -> "<want4> <want6>"
   local w4=0 w6=0 c
   for c in $OC_RANGES_V4_CHAINS; do [ "$c" = "$1" ] && w4=1; done
   for c in $OC_RANGES_V6_CHAINS; do [ "$c" = "$1" ] && w6=1; done
   echo "$w4 $w6"
}

oc_excl_chains() {
   echo $OC_RANGES_V4_CHAINS $OC_RANGES_V6_CHAINS | tr ' ' '\n' | sort -u
}

# rules of an instance in fw4's base chains that carry a source guard (OC_GUARD_AWK), one per
# line: "<chain> <handle> <guarded 0|1> <v6 0|1>" a tab and the rule as nft lists it
oc_guard_rules() { # <instance> <guard: src|excl>
   local c re
   if [ "$2" = excl ]; then re='^ip6? saddr != @openclash_excl6? '
   else re="^ip6? saddr @$(oc_pfx "$1")openclash_src6? "; fi
   for c in dstnat mangle_prerouting forward input; do
      oc_rnft -a list chain inet fw4 "$c" 2>/dev/null | awk -v c="$c" -v n="$1" -v re="$re" "$OC_GUARD_AWK"'
         /# handle/ && !/^[ \t]*chain / {
            if (n == 1) { if ($0 !~ /[Oo]pen[Cc]lash/ || $0 ~ /\[oc[0-9]+\]|oc[0-9]+_/) next }
            else if (index($0, "[oc" n "]") == 0 && index($0, "oc" n "_") == 0) next
            h = $0; sub(/.*# handle /, "", h)
            t = $0; sub(/ # handle.*/, "", t); sub(/^[ \t]+/, "", t)
            if (!oc_guarded(c, t)) next
            printf "%s %s %d %d\t%s\n", c, h, (t ~ re) ? 1 : 0, oc_rule_v6(t) ? 1 : 0, t
         }'
   done
}

# batch lines that give every chosen rule of an instance its guard ("on") or take the
# exclusion guard of instance 1 off ("off"); "replace rule" keeps handle and counters. nft
# lists "meta nfproto" no more once a saddr match comes first, so taking a guard off puts it
# back unless the rule still has it.
oc_guard_fix() { # <instance> <src|excl> <on|off>
   local p g4 g6 chain h has v6 t op="$3"
   p=$(oc_pfx "$1")
   if [ "$2" = excl ]; then g4="ip saddr != @openclash_excl"; g6="ip6 saddr != @openclash_excl6"
   else g4="ip saddr @${p}openclash_src"; g6="ip6 saddr @${p}openclash_src6"; fi
   oc_guard_rules "$1" "$2" | while IFS="$(printf '\t')" read -r head t; do
      set -- $head; chain=$1; h=$2; has=$3; v6=$4
      if [ "$has" = 0 ] && [ "$op" = on ]; then
         [ "$v6" = 1 ] && echo "replace rule inet fw4 $chain handle $h $g6 $t" || echo "replace rule inet fw4 $chain handle $h $g4 $t"
      elif [ "$has" = 1 ] && [ "$op" = off ]; then
         t="${t#ip saddr != @openclash_excl }"; t="${t#ip6 saddr != @openclash_excl6 }"
         case "$t" in
            "meta nfproto "*) ;;
            *) [ "$v6" = 1 ] && t="meta nfproto ipv6 $t" || t="meta nfproto ipv4 $t" ;;
         esac
         echo "replace rule inet fw4 $chain handle $h $t"
      fi
   done
}

oc_ranges_warn() {
   echo "$*" >&2
   echo "$(date "+%Y-%m-%d %H:%M:%S") [Warning] $*" >> /tmp/openclash.log
}

# the batch; OC_RANGES_ELEMS=0 leaves the elements of the source sets as they are (the lists
# in UCI were refused), the exclusions and guards still follow the live sets
oc_apply_ranges_batch() {
   local n p cidrs c claimed="" add
   for n in $(oc_ranges_instances); do
      p=$(oc_pfx "$n")
      if ! oc_has_set "${p}openclash_src"; then
         oc_rebuilding "$n" && claimed="$claimed $(oc_cidrs "$n")"
         continue
      fi
      cidrs=$(oc_cidrs "$n")
      add=0
      if [ "$OC_RANGES_ELEMS" = 0 ]; then
         :
      elif [ -z "$cidrs" ]; then
         oc_ranges_warn "instance $n: no source CIDRs set, but its rules serve only its old ones; restart instance $n to serve every source"
      else
         add=1
         echo "flush set inet fw4 ${p}openclash_src"
         oc_elem_line "${p}openclash_src" $(oc_v4 $cidrs)
         echo "add set inet fw4 ${p}openclash_src6 { type ipv6_addr; flags interval; auto-merge; }"
         echo "flush set inet fw4 ${p}openclash_src6"
         oc_elem_line "${p}openclash_src6" $(oc_v6 $cidrs)
      fi
      # what the set holds after this batch
      [ "$n" = 1 ] && continue
      if [ "$add" = 1 ]; then claimed="$claimed $cidrs"
      else claimed="$claimed $(oc_set_elems "${p}openclash_src") $(oc_set_elems "${p}openclash_src6")"; fi
      # rules of this instance added before their guard existed (an older version) get it
      oc_guard_fix "$n" src on
   done
   oc_has_set openclash_src && oc_guard_fix 1 src on

   if oc_inst1_catch_all && oc_others_exist; then
      [ -n "$(oc_cidrs 1)" ] && oc_ranges_warn "instance 1: source CIDRs set, but it serves every source until it is restarted"
      echo "add set inet fw4 openclash_excl { type ipv4_addr; flags interval; auto-merge; }"
      echo "add set inet fw4 openclash_excl6 { type ipv6_addr; flags interval; auto-merge; }"
      echo "flush set inet fw4 openclash_excl"
      echo "flush set inet fw4 openclash_excl6"
      oc_elem_line openclash_excl $(oc_v4 $claimed)
      oc_elem_line openclash_excl6 $(oc_v6 $claimed)
      for c in $(oc_excl_chains); do
         oc_has_chain "$c" && oc_chain_fix "$c" $(oc_chain_wants "$c")
      done
      oc_guard_fix 1 excl on
   else
      for c in $(oc_excl_chains); do
         oc_has_chain "$c" && oc_chain_fix "$c" 0 0
      done
      oc_guard_fix 1 excl off
      oc_has_set openclash_excl && echo "delete set inet fw4 openclash_excl"
      oc_has_set openclash_excl6 && echo "delete set inet fw4 openclash_excl6"
   fi
   return 0
}

apply_ranges() {
   local batch rc=0 n errs elems=1 up=""
   [ -n "$OC_RANGES_NFT" ] && command -v fw4 >/dev/null 2>&1 || return 0
   oc_rnft list table inet fw4 >/dev/null 2>&1 || return 0
   exec 886>"/tmp/lock/openclash_ranges.lock" 2>/dev/null
   flock -x 886 2>/dev/null
   # lists that fail the overlap check of a start (for an up instance) leave the elements of
   # the source sets alone; instance 1's exclusions still follow what the up instances serve
   for n in $(oc_ranges_instances); do
      oc_inst_up "$n" && up="$up $n"
   done
   [ -n "$up" ] && errs=$(lua /usr/share/openclash/openclash_instance.lua check $up 2>&1 | grep -i 'source\|serves every')
   if [ -n "$errs" ]; then
      echo "$errs" >&2
      elems=0
      rc=1
   fi
   [ "$elems" = 0 ] && echo "apply-ranges: source CIDRs refused, the source sets keep their elements" >&2
   batch="/tmp/openclash_ranges.$$.nft"
   OC_RANGES_ELEMS=$elems oc_apply_ranges_batch > "$batch"
   if [ -s "$batch" ]; then
      if ! oc_rnft -f "$batch"; then
         echo "apply-ranges: nft refused the batch, nothing changed" >&2
         rc=1
      fi
   fi
   rm -f "$batch"
   flock -u 886 2>/dev/null
   return $rc
}

check_ranges() {
   local n p cidrs drift=0 c claimed
   [ -n "$OC_RANGES_NFT" ] && oc_rnft list table inet fw4 >/dev/null 2>&1 || { echo "check-ranges: no fw4 table"; return 0; }
   d() { echo "DRIFT: $*"; drift=1; }
   for n in $(oc_ranges_instances); do
      p=$(oc_pfx "$n")
      oc_inst_up "$n" || continue
      cidrs=$(oc_cidrs "$n")
      if oc_has_set "${p}openclash_src"; then
         [ -n "$cidrs" ] || d "instance $n serves only its source set, its UCI list is empty"
         oc_same "${p}openclash_src" $(oc_v4 $cidrs) || d "${p}openclash_src is [$(oc_raw "${p}openclash_src")], UCI says [$(oc_v4 $cidrs | oc_join)]"
         oc_same "${p}openclash_src6" $(oc_v6 $cidrs) || d "${p}openclash_src6 is [$(oc_raw "${p}openclash_src6")], UCI says [$(oc_v6 $cidrs | oc_join)]"
         # every chosen base-chain rule of the instance is guarded by its set
         oc_guard_rules "$n" src | while IFS="$(printf '\t')" read -r head t; do
            set -- $head; [ "$3" = 1 ] || echo "DRIFT: instance $n: $1 rule (handle $2) has no guard @${p}openclash_src: $t"
         done | grep . && drift=1
      else
         [ -n "$cidrs" ] && d "instance $n serves every source, its UCI list is [$cidrs]"
      fi
   done
   if oc_inst1_catch_all && oc_others_exist; then
      claimed=$(oc_claimed_live)
      oc_has_set openclash_excl || d "set openclash_excl missing"
      oc_same openclash_excl $(oc_v4 $claimed) || d "openclash_excl is [$(oc_raw openclash_excl)], the other instances claim [$(oc_v4 $claimed | oc_join)]"
      oc_has_set openclash_excl6 || d "set openclash_excl6 missing"
      oc_same openclash_excl6 $(oc_v6 $claimed) || d "openclash_excl6 is [$(oc_raw openclash_excl6)], the other instances claim [$(oc_v6 $claimed | oc_join)]"
      for c in $(oc_excl_chains); do
         oc_has_chain "$c" || continue
         oc_chain_ok "$c" $(oc_chain_wants "$c") || d "chain $c: exclusion rules missing or not first ($(oc_chain_layout "$c" | awk '{printf "%s ", $2}'))"
      done
      # every chosen rule of instance 1 in fw4's base chains skips the other instances' sources
      oc_guard_rules 1 excl | while IFS="$(printf '\t')" read -r head t; do
         set -- $head; [ "$3" = 1 ] || echo "DRIFT: instance 1: $1 rule (handle $2) has no guard != @openclash_excl: $t"
      done | grep . && drift=1
   else
      for c in $(oc_excl_chains); do
         oc_has_chain "$c" || continue
         oc_chain_ok "$c" 0 0 || d "chain $c has exclusion rules, but instance 1 needs none"
      done
      oc_guard_rules 1 excl | while IFS="$(printf '\t')" read -r head t; do
         set -- $head; [ "$3" = 0 ] || echo "DRIFT: instance 1: $1 rule (handle $2) has an exclusion guard, but instance 1 needs none: $t"
      done | grep . && drift=1
      oc_has_set openclash_excl && d "set openclash_excl exists, but instance 1 needs none"
      oc_has_set openclash_excl6 && d "set openclash_excl6 exists, but instance 1 needs none"
   fi
   if [ "$drift" = 0 ]; then
      echo "check-ranges: live rules match a full regeneration"
      return 0
   fi
   return 1
}
