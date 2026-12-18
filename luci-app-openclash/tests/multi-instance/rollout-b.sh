#!/bin/sh
# rollout step b (TXE-12019): instance 2 for 10.40.0.0/24 with b.yaml, started; instance 1
# keeps serving every other source
[ -f /etc/config/openclash_2 ] || sh /usr/share/openclash/openclash_instance.sh add 2
mkdir -p /etc/openclash_2/config
cp -f /tmp/b.yaml /etc/openclash_2/config/b.yaml
uci set openclash_2.config.config_path=/etc/openclash_2/config/b.yaml
uci -q delete openclash_2.config.instance_src_cidr
uci add_list openclash_2.config.instance_src_cidr=10.40.0.0/24
uci set openclash_2.config.enable=1
uci commit openclash_2
/etc/init.d/openclash_2 start
i=0; while [ "$i" -lt 90 ] && ! grep -q "OpenClash Start Successful" /tmp/openclash_2.log 2>/dev/null; do sleep 1; i=$((i + 1)); done
grep -E "Not Started|Start Successful|Serves Source" /tmp/openclash_2.log | tail -3
