#!/bin/sh
# nftables names of an OpenClash instance (TXE-12019, docs/multi-instance.md).
#
# Sourced after instance.sh by the init script and the watchdog, and run as "nft" by the
# wrapper nft-bin/nft for the custom firewall script. nft() below takes the commands an
# instance 1 script would run and, for instance N, renames its chains and sets with the
# "ocN_" prefix and tags its comments "[ocN] ". With OC_SRC_GUARD=1 (the instance has source
# CIDRs) each rule added to a prerouting-side fw4 chain gets "ip saddr @openclash_src"
# (IPv6: @openclash_src6), so other sources never reach it. With OC_EXCL_GUARD=1 (instance 1
# without source CIDRs, next to other instances) the same rules get "ip saddr !=
# @openclash_excl" (IPv6: @openclash_excl6), so the sources of the other instances never
# reach them. Instance 1 alone passes through unchanged, so its rules stay the upstream ones.

# the nft binary itself: PATH may start with the wrapper directory (nft-bin/nft)
OC_NFT_BIN=""
for _oc_nft in /usr/sbin/nft /sbin/nft /usr/bin/nft; do
   [ -x "$_oc_nft" ] && OC_NFT_BIN="$_oc_nft" && break
done
unset _oc_nft
OC_SRC_GUARD="${OC_SRC_GUARD:-0}"
OC_EXCL_GUARD="${OC_EXCL_GUARD:-0}"
# The one choice of the rules that carry a source guard, used when rules are added (here)
# and when ranges.sh puts guards on live rules and checks them: every rule in dstnat and
# mangle_prerouting, and the rejects (QUIC, ICMP) in forward and input. The other rules there
# accept traffic another rule already chose, or concern the WAN side, not a LAN source.
OC_GUARD_AWK='
function oc_guarded(chain, rule) {
   return chain ~ /^(dstnat|mangle_prerouting)$/ || (chain ~ /^(forward|input)$/ && rule ~ /REJECT/)
}
function oc_rule_v6(rule) { return rule ~ /ipv6|ip6 / }
'
OC_NFT_NAMES='openclash[a-z0-9_]*|localnetwork6?|lan_ac_(white|black)_(ips|ipv6s|macs)|wan_ac_black_(ips|ipv6s|ports)|common_ports|china_ip6?_route(_pass)?'

oc_nft_map()
{
   local guard4="" guard6=""
   if [ "$OC_SRC_GUARD" = "1" ]; then
      guard4="ip saddr @openclash_src "
      guard6="ip6 saddr @openclash_src6 "
   elif [ "$OC_EXCL_GUARD" = "1" ]; then
      guard4="ip saddr != @openclash_excl "
      guard6="ip6 saddr != @openclash_excl6 "
   fi
   awk -v pfx="$OC_NFT_PFX" -v tag="$OC_NFT_TAG" -v g4="$guard4" -v g6="$guard6" -v names="$OC_NFT_NAMES" "$OC_GUARD_AWK"'
   function guard(line,   head, rest, chain) {
      if (g4 == "") return line
      if (!match(line, /^[ \t]*(add|insert) rule inet fw4 [a-z_]+( position [0-9]+)? /)) return line
      head = substr(line, 1, RLENGTH); rest = substr(line, RLENGTH + 1)
      chain = head; sub(/^[ \t]*(add|insert) rule inet fw4 /, "", chain); sub(/ .*/, "", chain)
      if (!oc_guarded(chain, rest)) return line
      return head (oc_rule_v6(rest) ? g6 : g4) rest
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

# an nft call the wrapper cannot map: say so on stderr and in the instance log
oc_nft_fail()
{
   echo "nft (OpenClash instance ${OC_INSTANCE:-1}): $1" >&2
   echo "$(date "+%Y-%m-%d %H:%M:%S") [Error] nft: $1" >> "/tmp/openclash${OC_SFX}.log"
}

# nft [options] [commands...] or nft [options] -f <file|-> with the names of this instance.
# Options keep their order and values (-I dir, -D name=value, -d level, and the --long and
# --long=value forms); -f, --file and --file= read the file, or stdin for "-" and
# /dev/stdin; the commands or the file content go through oc_nft_map.
nft()
{
   if [ -z "$OC_NFT_PFX" ] && [ "$OC_SRC_GUARD" != "1" ] && [ "$OC_EXCL_GUARD" != "1" ]; then
      "$OC_NFT_BIN" "$@"
      return
   fi
   local count=$# arg file="" from_file=0 cmds="" in_cmds=0 mapped ret
   # the options are rotated to the end of "$@", the command words collected in $cmds
   while [ "$count" -gt 0 ]; do
      arg="$1"; shift; count=$((count - 1))
      if [ "$in_cmds" = 0 ]; then
         case "$arg" in
            -f|--file)
               [ "$count" -gt 0 ] || { oc_nft_fail "$arg needs a file name"; return 1; }
               file="$1"; from_file=1; shift; count=$((count - 1)); continue ;;
            --file=*) file="${arg#--file=}"; from_file=1; continue ;;
            -f?*) file="${arg#-f}"; from_file=1; continue ;;
            -I|-D|-d|--includepath|--define|--debug)
               [ "$count" -gt 0 ] || { oc_nft_fail "$arg needs a value"; return 1; }
               set -- "$@" "$arg" "$1"; shift; count=$((count - 1)); continue ;;
            --) set -- "$@" "$arg"; in_cmds=1; continue ;;
            -?*) set -- "$@" "$arg"; continue ;;
            *) in_cmds=1 ;;
         esac
      fi
      cmds="${cmds:+$cmds }$arg"
   done
   if [ "$from_file" = 1 ]; then
      mapped="/tmp/openclash${OC_SFX}_nft.$$"
      if [ "$file" = "-" ] || [ "$file" = "/dev/stdin" ]; then
         oc_nft_map > "$mapped"
      elif [ -f "$file" ] && [ -r "$file" ]; then
         oc_nft_map < "$file" > "$mapped"
      else
         rm -f "$mapped"
         oc_nft_fail "cannot read $file"
         return 1
      fi
      ret=$?
      if [ "$ret" -ne 0 ]; then
         rm -f "$mapped"
         oc_nft_fail "cannot map $file"
         return 1
      fi
      oc_nft_flush
      oc_nft_run "$@" -f "$mapped"
      ret=$?
      rm -f "$mapped"
      return $ret
   fi
   if [ -n "$OC_NFT_QUEUE" ]; then
      case "$#:$cmds" in
         "0:add "*|"0:insert "*|"0:delete "*|"0:flush "*) printf '%s\n' "$cmds" >> "$OC_NFT_QUEUE"; return 0 ;;
      esac
      oc_nft_flush
   fi
   if [ -z "$cmds" ]; then
      "$OC_NFT_BIN" "$@"
      return
   fi
   "$OC_NFT_BIN" "$@" "$(printf '%s\n' "$cmds" | oc_nft_map)"
}

# Instances from 10 up add and delete their rules in a few transactions (TXE-13739). A single nft
# call that adds to an interval set reads the whole ruleset first, again each time another process
# commits: 33 instances starting together, with about 100 calls each, needed over 10 minutes.
# Between oc_nft_queue and oc_nft_end, nft() collects such commands in a file and applies them
# before the next call of another kind (list, -f), one instance at a time.
oc_nft_queue()
{
   [ "${OC_INSTANCE:-1}" -ge 10 ] || return 0
   mkdir -p /tmp/lock
   OC_NFT_QUEUE="/tmp/openclash${OC_SFX}_nft_queue.$$"
   : > "$OC_NFT_QUEUE"
}

oc_nft_end()
{
   [ -n "$OC_NFT_QUEUE" ] || return 0
   oc_nft_flush
   rm -f "$OC_NFT_QUEUE"
   OC_NFT_QUEUE=""
}

# the nft binary, one instance at a time while there is a queue
oc_nft_run()
{
   if [ -z "$OC_NFT_QUEUE" ]; then
      "$OC_NFT_BIN" "$@"
      return
   fi
   ( flock -x 8; "$OC_NFT_BIN" "$@" ) 8>/tmp/lock/openclash_nft.lock
}

# applies the queue. A command that nft refuses is left out and the others are applied, as when
# each ran alone: the init script adds rules for sets that exist only with some settings
oc_nft_flush()
{
   local m="$OC_NFT_QUEUE.batch" out bad line n
   [ -n "$OC_NFT_QUEUE" ] && [ -s "$OC_NFT_QUEUE" ] || return 0
   oc_nft_map < "$OC_NFT_QUEUE" > "$m"
   : > "$OC_NFT_QUEUE"
   while [ -s "$m" ]; do
      out=$(oc_nft_run -f "$m" 2>&1) && break
      bad=$(echo "$out" | sed -n "s|^$m:\\([1-9][0-9]*\\):[^ ]* Error:.*|\\1d|p" | sort -u)
      # a syntax error can be reported on a later line than its own
      case "$out" in *"syntax error"*) bad="" ;; esac
      n=$(wc -l < "$m")
      [ -z "$bad" ] || sed -i "$bad" "$m"
      if [ "$(wc -l < "$m")" -ge "$n" ]; then
         # no line to blame: one by one
         while read -r line; do oc_nft_run "$line" < /dev/null; done < "$m"
         break
      fi
   done
   rm -f "$m"
}

# Filters "nft list" output to the rules of this instance: instance 1 owns the untagged
# OpenClash rules, instance N the ones tagged "[ocN]".
oc_nft_own()
{
   if [ -z "$OC_NFT_TAG" ]; then
      grep -v '\[oc[0-9]*\]'
   else
      grep -F "$OC_NFT_TAG"
   fi
}

