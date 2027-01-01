#!/bin/sh
# OpenClash multi-instance names (TXE-12019, docs/multi-instance.md).
#
# OC_INSTANCE (from 1, default 1) selects the instance. Instance 1 keeps every upstream
# name; instance N gets a "_N" suffix on its UCI package, home dir, init script, logs
# and temp files, and an "ocN_" prefix on its nftables objects.

[ -n "$OC_INSTANCE_LOADED" ] && [ "$OC_INSTANCE_LOADED" = "${OC_INSTANCE:-1}" ] && return 0 2>/dev/null

# An instance number: 1..264, no leading zero (HARD_MAX of openclash_instance.lua). Whether a
# number from 10 up may run is the configured limit's business (openclash_instance.lua).
oc_instance_valid() {
   case "$1" in
      [1-9]|[1-9][0-9]|[12][0-9][0-9]) [ "$1" -le 264 ] ;;
      *) return 1 ;;
   esac
}

oc_instance_valid "${OC_INSTANCE:-1}" || OC_INSTANCE=1
OC_INSTANCE=${OC_INSTANCE:-1}
export OC_INSTANCE

if [ "$OC_INSTANCE" = "1" ]; then
   OC_SFX=""
   OC_NFT_PFX=""
   OC_NFT_TAG=""
else
   OC_SFX="_${OC_INSTANCE}"
   OC_NFT_PFX="oc${OC_INSTANCE}_"
   OC_NFT_TAG="[oc${OC_INSTANCE}] "
fi
OC_UCI="openclash${OC_SFX}"
OC_ETC="/etc/openclash${OC_SFX}"
OC_SHARED_ETC="/etc/openclash"
OC_INIT="/etc/init.d/openclash${OC_SFX}"
OC_SERVICE="openclash${OC_SFX}"
# fwmark and route table: 0x162 + N - 1 for instances 1..9; an instance from 10 up has its own
# in its UCI file, from the blocks it was added with (TXE-13739)
if [ "$OC_INSTANCE" -le 9 ]; then
   OC_ROUTE_TABLE=$((0x162 + OC_INSTANCE - 1))
   OC_FWMARK=$(printf '0x%x' "$OC_ROUTE_TABLE")
else
   OC_ROUTE_TABLE=$(uci -q get "$OC_UCI.config.instance_route_table")
   OC_FWMARK=$(uci -q get "$OC_UCI.config.instance_fwmark")
fi
OC_INSTANCE_LOADED="$OC_INSTANCE"
export OC_SFX OC_UCI OC_ETC OC_INIT OC_SERVICE OC_NFT_PFX OC_NFT_TAG

# Files of /etc/openclash every instance shares; instance N's home links them.
OC_SHARED_FILES="core Country.mmdb GeoSite.dat GeoIP.dat geosite.dat geoip.dat ASN.mmdb GeoLite2-ASN.mmdb Model.bin china_ip_route.ipset china_ip6_route.ipset accelerated-domains.china.conf"
OC_INSTANCE_DIRS="config custom overwrite rule_provider proxy_provider history backup game_rules"

# Prints the instance numbers that exist, one per line, instance 1 first.
oc_instance_list() {
   local n
   echo 1
   for n in $(ls /etc/config 2>/dev/null | sed -n 's/^openclash_\([1-9][0-9]*\)$/\1/p' | sort -n); do
      [ "$n" != 1 ] && oc_instance_valid "$n" && echo "$n"
   done
   return 0
}

oc_instance_exists() {
   [ "$1" = "1" ] && return 0
   oc_instance_valid "$1" || return 1
   [ -f "/etc/config/openclash_$1" ]
}

# Links the shared files into an instance home (no-op for instance 1).
oc_instance_link_shared() {
   local n="${1:-$OC_INSTANCE}" home f
   [ "$n" = "1" ] && return 0
   home="/etc/openclash_$n"
   mkdir -p "$home"
   for f in $OC_SHARED_FILES; do
      if [ -L "$home/$f" ]; then
         [ -e "$OC_SHARED_ETC/$f" ] || rm -f "$home/$f"
         continue
      fi
      [ -e "$OC_SHARED_ETC/$f" ] || continue
      rm -rf "$home/$f"
      ln -s "$OC_SHARED_ETC/$f" "$home/$f"
   done
   for f in $OC_INSTANCE_DIRS; do
      mkdir -p "$home/$f"
   done
}

# The core process of an instance is the one started with "-d <its home> -f".
oc_core_pids() {
   local home="/etc/openclash"
   [ "${1:-$OC_INSTANCE}" != "1" ] && home="/etc/openclash_${1:-$OC_INSTANCE}"
   local pid args
   for pid in $(pidof clash 2>/dev/null); do
      args=$(tr '\0' ' ' < "/proc/$pid/cmdline" 2>/dev/null)
      case "$args" in
         *" -d $home -f "*) echo "$pid" ;;
      esac
   done
}

oc_core_running() {
   [ -n "$(oc_core_pids "$1")" ]
}
