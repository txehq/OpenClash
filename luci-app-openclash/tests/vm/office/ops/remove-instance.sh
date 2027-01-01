# the second instance stopped and removed: back to one catch-all
proves instance-removed
instance2_allow gone
known_instance2_stop
known "process openclash_2-watchdog/openclash_2-watchdog: pid <n> started <n> -> not running" "TXE-13741 procd keeps an empty entry of the removed instance"
prepare() { hot_install "$PACKAGE" && instance2_add; }
op() { instance2_remove; }
