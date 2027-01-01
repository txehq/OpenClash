# instance 2 restarted, then its source ranges applied again
proves instance-restarted ranges-applied
instance2_restart_allow "instance 2 is restarted"
known_dnsmasq_restart
prepare() { hot_install "$PACKAGE" && instance2_add; }
op() {
   instance2_restart
   # a live set without the range: applying the ranges has to bring it back
   on_router 20 "nft flush set inet fw4 oc2_openclash_src && ! nft list set inet fw4 oc2_openclash_src | grep 203.0.113.96"
   on_router 60 "/etc/init.d/openclash_2 reload ranges"
   prove ranges-applied vm "nft list set inet fw4 oc2_openclash_src | grep 203.0.113.96/27"
}
