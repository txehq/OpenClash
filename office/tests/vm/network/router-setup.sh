#!/bin/sh
# router-setup.sh: on the router: this fork's package, and instances 11 and 12 with exits of their
# own. external_firewall=1: their rules are in inet oc_office only.
RS=/usr/share/openclash/openclash_instance.sh
tar -xzOf /tmp/oc.ipk ./data.tar.gz | tar -xzO ./usr/share/openclash/openclash_hot_install.sh > /tmp/hot.sh
sh /tmp/hot.sh /tmp/oc.ipk 2>&1 | tail -2
sed -i 's/server: 10.0.2.2/server: 203.0.113.2/' /etc/openclash/config/a.yaml
touch /etc/config/openclash_instances
uci set openclash_instances.settings=instances; uci set openclash_instances.settings.limit=41; uci commit openclash_instances
for n in 11 12; do
   sh $RS add $n >/dev/null || exit 1
   mkdir -p /etc/openclash_$n/config
   cat > /etc/openclash_$n/config/e.yaml <<EOF
proxies:
  - {name: exit, type: socks5, server: 192.0.2.250, port: $((10900 + n)), udp: true}
proxy-groups:
  - {name: PROXY, type: select, proxies: [exit]}
rules:
  - IP-CIDR,192.0.2.250/32,DIRECT
  - MATCH,PROXY
EOF
   uci set openclash_$n.config.config_path=/etc/openclash_$n/config/e.yaml
   uci add_list openclash_$n.config.instance_src_cidr=10.40.$((n - 10)).0/24
   uci set openclash_$n.config.enable_redirect_dns=0
   uci set openclash_$n.config.china_ip_route=0
   uci set openclash_$n.config.external_firewall=1
   uci set openclash_$n.config.enable=1
   uci commit openclash_$n
done
/etc/init.d/openclash restart >/dev/null 2>&1
for n in 11 12; do /etc/init.d/openclash_$n start >/dev/null 2>&1 & done; wait
for n in "" _11 _12; do
   i=0; while [ $i -lt 90 ] && ! tail -n 3 /tmp/openclash$n.log | grep -q 'Start Successful'; do sleep 1; i=$((i + 1)); done
   echo "openclash$n: $i s, $(tail -n 1 /tmp/openclash$n.log)"
done
[ -z "$(nft list table inet fw4 | grep -E 'oc1[12]_|\[oc1[12]\]')" ] && echo "no rules of 11 and 12 in fw4" || { echo "11 or 12 has rules in fw4"; exit 1; }
