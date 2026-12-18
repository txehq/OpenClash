#!/bin/sh
# state.sh: what must not change for instance 1 during a rollout step (TXE-12019).
# Prints the core pid of instance 1, the number of its nft rules, the sum of their packet
# counters, and a signature of "<chain> <handle> <rule without counters>" of every rule
# instance 1 owns (its rules in the fw4 base chains and every rule of its openclash* chains),
# leaving out the exclusion rules, which a step may add or remove, and the exclusion guard a
# step may put on or take off a base-chain rule in place (same handle), with the
# "meta nfproto" that nft lists or drops next to it; "guards1" counts the guarded rules.
# works on a stock install too: no OpenClash helper is used
core_pid1() {
   local p
   for p in $(pidof clash); do
      case "$(tr '\0' ' ' < /proc/$p/cmdline 2>/dev/null)" in *" -d /etc/openclash -f "*) echo "$p" ;; esac
   done
}
own() {
   nft -a list table inet fw4 | awk '
      /^\tchain / { ch = $2; base = (ch !~ /^openclash/); inch = 1; next }
      /^\t(set|map|flowtable) / || /^\t}/ { inch = 0; next }
      inch && /# handle/ {
         if (ch ~ /^oc[2-9]_/) next
         if (base && ($0 !~ /openclash|OpenClash/ || $0 ~ /oc[2-9]_|\[oc[2-9]\]/)) next
         if ($0 ~ /OpenClash Instance Exclusion/) next
         h = $0; sub(/.*# handle /, "", h)
         r = $0; sub(/ # handle.*/, "", r); gsub(/^[ \t]+/, "", r)
         p = 0; if (match(r, /packets [0-9]+/)) p = substr(r, RSTART + 8, RLENGTH - 8)
         gsub(/counter packets [0-9]+ bytes [0-9]+/, "counter", r)
         g = sub(/^ip6? saddr != @openclash_excl6? /, "", r)
         gsub(/meta nfproto ipv[46] /, "", r)
         print ch, h, p, g, r
      }'
}
own > /tmp/mi-own.txt
sig=$(awk '{ $3 = ""; $4 = ""; print }' /tmp/mi-own.txt | md5sum | cut -c1-12)
pk=$(awk '{ s += $3 } END { print s + 0 }' /tmp/mi-own.txt)
gd=$(awk '{ s += $4 } END { print s + 0 }' /tmp/mi-own.txt)
echo "pid1=$(core_pid1) rules1=$(wc -l < /tmp/mi-own.txt) sig1=$sig guards1=$gd packets1=$pk"
