# the core of instance 2 killed: instance 1 and the rest must not notice; procd starts it again
instance2_allow
prepare() { hot_install "$PACKAGE" && instance2_add; }
op() { on_router 60 'kill -9 $(pgrep -f "clash -d /etc/openclash_2 "); sleep 20'; }
