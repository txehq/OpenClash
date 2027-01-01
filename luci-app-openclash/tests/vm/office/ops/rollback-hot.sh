# back to stock OpenClash 0.48.002 with our hot install helper
proves installed
allow_package_files
known_web_restart
prepare() { hot_install "$PACKAGE"; }
op() { hot_rollback; }
