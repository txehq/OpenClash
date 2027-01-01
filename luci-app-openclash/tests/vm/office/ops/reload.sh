# instance 2 restarted, then its source ranges applied again
instance2_allow
known_dnsmasq_restart
prepare() { hot_install "$PACKAGE" && instance2_add; }
op() {
   on_router 120 "/etc/init.d/openclash_2 restart" && sleep 5 && core_ready 2 &&
   on_router 60 "/etc/init.d/openclash_2 reload ranges"
}
