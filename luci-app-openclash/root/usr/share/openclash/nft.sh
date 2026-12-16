#!/bin/sh
# nftables names of an OpenClash instance (TXE-12019, docs/multi-instance.md).
#
# Sourced after instance.sh by the init script and the watchdog, and run as "nft" by the
# wrapper nft-bin/nft for the custom firewall script. nft() below takes the commands an
# instance 1 script would run and, for instance N, renames its chains and sets with the
# "ocN_" prefix and tags its comments "[ocN] ". With OC_SRC_GUARD=1 (the instance has source
# CIDRs) each rule added to a prerouting-side fw4 chain gets "ip saddr @openclash_src"
# (IPv6: @openclash_src6), so other sources never reach it. Instance 1 without source CIDRs
# passes through unchanged, so its rules stay the upstream ones.

# the nft binary itself: PATH may start with the wrapper directory (nft-bin/nft)
OC_NFT_BIN=""
for _oc_nft in /usr/sbin/nft /sbin/nft /usr/bin/nft; do
   [ -x "$_oc_nft" ] && OC_NFT_BIN="$_oc_nft" && break
done
unset _oc_nft
OC_SRC_GUARD="${OC_SRC_GUARD:-0}"
OC_NFT_NAMES='openclash[a-z0-9_]*|localnetwork6?|lan_ac_(white|black)_(ips|ipv6s|macs)|wan_ac_black_(ips|ipv6s|ports)|common_ports|china_ip6?_route(_pass)?'

oc_nft_map()
{
   local guard4="" guard6=""
   if [ "$OC_SRC_GUARD" = "1" ]; then
      guard4="ip saddr @openclash_src "
      guard6="ip6 saddr @openclash_src6 "
   fi
   awk -v pfx="$OC_NFT_PFX" -v tag="$OC_NFT_TAG" -v g4="$guard4" -v g6="$guard6" -v names="$OC_NFT_NAMES" '
   function guard(line,   m, head, rest, g) {
      if (g4 == "") return line
      if (!match(line, /^[ \t]*(add|insert) rule inet fw4 (dstnat|mangle_prerouting|forward|input)( position [0-9]+)? /)) return line
      head = substr(line, 1, RLENGTH); rest = substr(line, RLENGTH + 1)
      # forward and input only carry the QUIC reject, the other rules there are not per source
      if (head ~ / (forward|input)( |$)/ && rest !~ /QUIC REJECT/) return line
      g = (rest ~ /ipv6|ip6 /) ? g6 : g4
      return head g rest
   }
   function rename(line,   out, re, s, pre) {
      if (pfx == "") return line
      re = "(" names ")"
      out = ""
      while (match(line, re)) {
         s = RSTART
         pre = (s > 1) ? substr(line, s - 1, 1) : ""
         if ((pre == "" || pre !~ /[A-Za-z0-9_]/) && substr(line, s + RLENGTH, 1) !~ /[A-Za-z0-9_]/) {
            out = out substr(line, 1, s - 1) pfx substr(line, s, RLENGTH)
         } else {
            out = out substr(line, 1, s + RLENGTH - 1)
         }
         line = substr(line, s + RLENGTH)
      }
      return out line
   }
   {
      line = guard($0)
      line = rename(line)
      if (tag != "") gsub(/comment "/, "comment \"" tag, line)
      print line
   }'
}

nft()
{
   if [ -z "$OC_NFT_PFX" ] && [ "$OC_SRC_GUARD" != "1" ]; then
      "$OC_NFT_BIN" "$@"
      return
   fi
   local opts="" mapped ret
   while [ "${1#-}" != "$1" ]; do
      if [ "$1" = "-f" ]; then
         mapped="/tmp/openclash${OC_SFX}_nft.$$"
         oc_nft_map < "$2" > "$mapped"
         "$OC_NFT_BIN" $opts -f "$mapped"
         ret=$?
         rm -f "$mapped"
         return $ret
      fi
      opts="$opts $1"
      shift
   done
   "$OC_NFT_BIN" $opts "$(printf '%s\n' "$*" | oc_nft_map)"
}

# Filters "nft list" output to the rules of this instance: instance 1 owns the untagged
# OpenClash rules, instance N the ones tagged "[ocN]".
oc_nft_own()
{
   if [ -z "$OC_NFT_TAG" ]; then
      grep -v '\[oc[2-9]\]'
   else
      grep -F "$OC_NFT_TAG"
   fi
}

