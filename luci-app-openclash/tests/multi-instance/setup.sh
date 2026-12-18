#!/bin/sh
# Two instances: 1 serves 10.0.0.0/16 with a.yaml, 2 serves 10.40.0.0/16 with b.yaml.
[ -f /etc/config/openclash_2 ] || /usr/share/openclash/openclash_instance.sh add 2
[ -f /etc/openclash_2/config/b.yaml ] || cp /tmp/b.yaml /etc/openclash_2/config/b.yaml
uci -q delete openclash.config.instance_src_cidr
uci add_list openclash.config.instance_src_cidr=10.0.0.0/16
uci set openclash.config.enable=1
uci commit openclash
uci set openclash_2.config.config_path=/etc/openclash_2/config/b.yaml
uci -q delete openclash_2.config.instance_src_cidr
uci add_list openclash_2.config.instance_src_cidr=10.40.0.0/16
uci set openclash_2.config.enable=1
uci commit openclash_2
/etc/init.d/openclash restart >/dev/null 2>&1
/etc/init.d/openclash_2 restart >/dev/null 2>&1
