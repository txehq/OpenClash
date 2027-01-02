# firmware.sh: a firmware upgrade that keeps the settings (TXE-13765), with the image that the router already has. Every
# package is gone after it, and so is every file that no package calls a setting and /etc/sysupgrade.conf does not name.
# fw_image <out.gz>: the image with the router's own size of the second partition. With the size as published, the
# upgrade writes the whole disk anew and the partition is small again (100 MB): then the packages do not fit
fw_image() {
   local o=/work/fw.img start size
   gunzip -c /state/dl/openwrt-24.10.3-x86-64-generic-ext4-combined.img.gz > $o 2>/dev/null || [ $? = 2 ]
   truncate -s 2G $o && echo ', +' | sfdisk -q --no-reread --no-tell-kernel -N 2 $o || return 1
   read -r start size < <(sfdisk -J $o | python3 -c 'import json,sys; p=json.load(sys.stdin)["partitiontable"]["partitions"][1]; print(p["start"], p["size"])')
   dd if=$o of=/work/root.ext4 bs=512 skip="$start" count="$size" status=none
   e2fsck -fy /work/root.ext4 > /dev/null 2>&1 || [ $? = 1 ]; resize2fs -f /work/root.ext4 > /dev/null 2>&1
   dd if=/work/root.ext4 of=$o bs=1M seek="$((start * 512))" oflag=seek_bytes conv=notrunc status=none
   gzip -1 -c $o > "$1"; rm -f $o /work/root.ext4
}
# what of this office no package calls a setting: written down before, as the rollout plan asks
fw_keep() {
   vm "cat >> /etc/sysupgrade.conf" <<'E2'
/etc/adguardhome.yaml
/etc/mosdns/
/etc/init.d/mosdns
/etc/init.d/office-docker
/etc/init.d/office-vpn
/etc/init.d/office-tailnet
/etc/sysctl.d/
/www/office/
/www/office.txt
E2
}
# fw_flash <image.gz>: proves "too-big" and "flashed". sysupgrade keeps the settings on the small boot partition and does
# not say when they do not fit: it cuts them off. OpenClash's core alone is more than that, so the cores are put away, and the
# office's own programs are not among the settings
fw_settings() { vm "sysupgrade -b /tmp/b.tgz > /dev/null 2>&1; set -- \$(ls -l /tmp/b.tgz) \$(df -kP /boot | tail -n 1); rm /tmp/b.tgz; echo \$((\$5 / 1024)) \${13}"; }
fw_flash() {
   local now="" i size free
   read -r size free < <(fw_settings)
   prove too-big eval "[ $size -gt $free ] && echo 'the settings take $size KiB, the boot partition has $free'"
   vm "cat /etc/openclash/core/clash_meta" > /work/core && vm "rm -f /etc/openclash*/core/*" && vm "tar -C / -czf - usr/bin/mosdns usr/bin/office-peer" > /work/own.tgz || return 1
   read -r size free < <(fw_settings); echo "without the cores $size KiB, free $free"; [ "$size" -lt "$free" ] || return 1
   FW_ON=$(vm "for c in openclash \$(ls /etc/config | grep '^openclash_[0-9]'); do [ \"\$(uci -q get \$c.config.enable)\" != 1 ] || echo \$c; done" | tr '\n' ' ')
   FW_SINCE=$(mono); FW_WAS=$(boot_id) && put_package "$1" /tmp/fw.img.gz || return 1
   vm "ls -l /usr/bin/lua > /dev/null && setsid sh -c 'sleep 1; sysupgrade /tmp/fw.img.gz > /tmp/fw.log 2>&1' > /dev/null 2>&1 < /dev/null &"
   for i in $(seq 1 180); do now=$(boot_id 2>/dev/null) && [ -n "$now" ] && [ "$now" != "$FW_WAS" ] && break; now=""; sleep 1; done
   [ -n "$now" ] || { echo "the router did not come back"; vm "cat /tmp/fw.log"; return 1; }
   prove flashed vm "[ ! -e /usr/share/openclash ] && echo \"boot $FW_WAS -> $now, \$(opkg list-installed | grep -c .) packages, no OpenClash\""
}
# fw_packages <OpenClash's package>: every package again, and what the office started by itself
fw_packages() {
   local f
   vm "mkdir -p /tmp/pkgs"
   for f in $(awk '$3 ~ /^https:\/\/downloads\.openwrt\.org\/.*\.ipk$/ { print $2 }' /src/vm/pins "$OFF/pins"); do vm "cat > /tmp/pkgs/$f" < "/state/dl/$f" || return 1; done
   on_router 200 "opkg remove dnsmasq; opkg install /tmp/pkgs/*.ipk; rc=\$?; rm -r /tmp/pkgs; exit \$rc" || return 1
   # the core before OpenClash: without it an instance's link to it leads nowhere while the package is installed
   vm "tar -C / -xzf -" < /work/own.tgz && vm "mkdir -p /etc/openclash/core && cat > /etc/openclash/core/clash_meta && chmod 755 /etc/openclash/core/clash_meta" < /work/core || return 1
   put_package "$1" /tmp/office-pkg.ipk && on_router 200 "opkg install /tmp/office-pkg.ipk; rc=\$?; rm -f /tmp/office-pkg.ipk /etc/config/*-opkg; exit \$rc" || return 1
   # an installation on a new firmware turns every instance off
   on_router 60 "for c in $FW_ON; do [ \"\$(uci get \$c.config.enable)\" = 0 ] && echo \"\$c was turned off\"; uci set \$c.config.enable=1; uci commit \$c; done
      for s in adguardhome mosdns nginx office-docker office-vpn office-tailnet openclash; do /etc/init.d/\$s enable; done; for s in /etc/init.d/openclash_[1-9]*; do [ ! -e \$s ] || \$s enable; done"
}
# fw_reboot: everything starts as at any boot. The office is without its router, or without its programs, since fw_flash
fw_reboot() {
   local mid i; mid=$(boot_id) && [ -n "$mid" ] || return 125
   vm "{ setsid sh -c 'sleep 1; reboot' < /dev/null > /dev/null 2>&1 & echo started; }"
   for i in $(seq 1 60); do [ "$(boot_id 2>/dev/null)" = "$mid" ] || break; sleep 1; done
   router_back "$FW_WAS" "$FW_SINCE"
}
# what is another after it, all else has to be as it was
known_firmware() {
   allow_reboot
   allow "config *-opkg*: gone (was: *" "the defaults that opkg had put beside changed settings are cleaned up"
   allow "file /etc/urandom.seed: *" "the firmware makes a new one"
}
