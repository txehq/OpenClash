# the core of instance 2 killed: instance 1 and the rest must not notice; procd starts it again
proves core-killed
instance2_restart_allow "procd starts the killed core again"
prepare() { hot_install "$PACKAGE" && instance2_add; }
op() {
   local was; was=$(core_of 2)
   on_router 30 "set -- $was; kill -9 \$2"
   prove core-killed core_replaced 2 "$was"
}
