#!/bin/sh
# rollout step d (TXE-12019): instance 2 stopped, then removed
/etc/init.d/openclash_2 stop >/dev/null 2>&1; echo "stop rc=$?"
sh /usr/share/openclash/openclash_instance.sh remove 2; echo "remove rc=$?"
nft list set inet fw4 openclash_excl >/dev/null 2>&1 && echo "openclash_excl still there" || echo "openclash_excl gone"
