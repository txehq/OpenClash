#!/bin/sh
# OpenClash multi-instance names (TXE-12019, docs/multi-instance.md).
#
# OC_INSTANCE (1..9, default 1) selects the instance. Instance 1 keeps every upstream
# name; instance N gets a "_N" suffix on its UCI package, home dir, init script, logs
# and temp files, and an "ocN_" prefix on its nftables objects.

[ -n "$OC_INSTANCE_LOADED" ] && [ "$OC_INSTANCE_LOADED" = "${OC_INSTANCE:-1}" ] && return 0 2>/dev/null

case "${OC_INSTANCE:-1}" in
   [1-9]) ;;
   *) OC_INSTANCE=1 ;;
esac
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
OC_INSTANCE_LOADED="$OC_INSTANCE"
export OC_SFX OC_UCI OC_ETC OC_INIT OC_SERVICE OC_NFT_PFX OC_NFT_TAG

# Files of /etc/openclash every instance shares; instance N's home links them.
OC_SHARED_FILES="core Country.mmdb GeoSite.dat GeoIP.dat geosite.dat geoip.dat ASN.mmdb GeoLite2-ASN.mmdb Model.bin china_ip_route.ipset china_ip6_route.ipset accelerated-domains.china.conf"
OC_INSTANCE_DIRS="config custom overwrite rule_provider proxy_provider history backup game_rules"

# Prints the instance numbers that exist, one per line, instance 1 first.
oc_instance_list() {
   local f n
   echo 1
   for f in /etc/config/openclash_[2-9]; do
      [ -f "$f" ] || continue
      n=${f##*_}
      echo "$n"
   done
}

oc_instance_exists() {
   [ "$1" = "1" ] && return 0
   case "$1" in [2-9]) ;; *) return 1 ;; esac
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
