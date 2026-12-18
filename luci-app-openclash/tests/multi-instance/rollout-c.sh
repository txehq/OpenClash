#!/bin/sh
# rollout step c (TXE-12019): 10.50.0.0/24 added to instance 2 and applied live
uci add_list openclash_2.config.instance_src_cidr=10.50.0.0/24
uci commit openclash_2
sh /usr/share/openclash/openclash_instance.sh apply-ranges; echo "apply-ranges rc=$?"
echo "oc2_openclash_src: $(nft list set inet fw4 oc2_openclash_src | grep elements)"
echo "openclash_excl: $(nft list set inet fw4 openclash_excl | grep elements)"
