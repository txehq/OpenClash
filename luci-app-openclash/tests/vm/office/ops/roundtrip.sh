# installed, second instance added and removed, back to stock: everything must be as it was
proves installed instance-added instance-removed installed
allow_package_files
known_instance2_stop
known_web_restart 2 2 45
known_watchdog_dns
known_nginx_files
known_cache_db
known "process openclash_2-watchdog/openclash_2-watchdog: new: not running" "TXE-13741 procd keeps an empty entry of the removed instance"
op() { hot_install "$PACKAGE"; instance2_add; instance2_remove; hot_rollback; }
