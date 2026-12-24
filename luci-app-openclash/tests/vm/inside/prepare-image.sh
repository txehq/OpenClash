#!/bin/bash
# prepare-image.sh <out.img>: the OpenWrt 24.10.3 x86/64 image, grown to 2 GiB, with the test
# ssh key and the test network (uci-defaults, applied at first boot). No loop device or mount:
# the root partition is resized and written with e2fsprogs as a file.
#   lan  eth0 10.0.0.1/24 (client network A), lanb eth2 10.40.0.1/24 (B), wan eth1 (qemu user net)
set -euo pipefail
OUT=$1
T=$(mktemp -d)
gunzip -c /state/dl/openwrt-24.10.3-x86-64-generic-ext4-combined.img.gz > "$OUT" || [ $? = 2 ] # 2: "trailing garbage ignored"
truncate -s 2G "$OUT"
echo ', +' | sfdisk -q --no-reread --no-tell-kernel -N 2 "$OUT"
read -r START SIZE < <(sfdisk -J "$OUT" | python3 -c 'import json,sys; p=json.load(sys.stdin)["partitiontable"]["partitions"][1]; print(p["start"], p["size"])')
dd if="$OUT" of="$T/root.ext4" bs=512 skip="$START" count="$SIZE" status=none
e2fsck -fy "$T/root.ext4" >/dev/null 2>&1 || [ $? -le 1 ]
resize2fs -f "$T/root.ext4" >/dev/null 2>&1
cat > "$T/10-octest" <<'EOS'
uci -q batch <<'EOT'
set network.lan.ipaddr='10.0.0.1'
set network.lan.netmask='255.255.255.0'
set network.lanb=interface
set network.lanb.proto='static'
set network.lanb.device='eth2'
set network.lanb.ipaddr='10.40.0.1'
set network.lanb.netmask='255.255.255.0'
set dhcp.lan.ignore='1'
add_list firewall.@zone[0].network='lanb'
add firewall rule
set firewall.@rule[-1].name='test-mgmt'
set firewall.@rule[-1].src='wan'
set firewall.@rule[-1].proto='tcp'
set firewall.@rule[-1].dest_port='22 80 9090'
set firewall.@rule[-1].target='ACCEPT'
EOT
uci commit
exit 0
EOS
cp /state/id_vm.pub "$T/authorized_keys"
debugfs -w -f - "$T/root.ext4" >/dev/null 2>&1 <<EOS
mkdir /etc/dropbear
cd /etc/dropbear
write $T/authorized_keys authorized_keys
set_inode_field authorized_keys mode 0100600
cd /etc/uci-defaults
write $T/10-octest 10-octest
set_inode_field 10-octest mode 0100644
EOS
debugfs -R 'stat /etc/dropbear/authorized_keys' "$T/root.ext4" 2>/dev/null | grep -q 'Size: [1-9]' || { echo "authorized_keys not written"; exit 1; }
e2fsck -fy "$T/root.ext4" >/dev/null 2>&1 || [ $? -le 1 ]
e2fsck -fn "$T/root.ext4" >/dev/null 2>&1 || { echo "root filesystem not clean"; exit 1; }
# no conv=sparse: zero blocks must overwrite what the image held there
dd if="$T/root.ext4" of="$OUT" bs=1M seek="$((START * 512))" oflag=seek_bytes conv=notrunc status=none
rm -rf "$T"
echo "prepared $OUT"
