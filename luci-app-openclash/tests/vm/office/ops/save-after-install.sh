# our package over stock, and then "Save & Apply" on any page of LuCI: that reloads whatever changed since the last time,
# so a change of ours to the firewall's settings would take Clash's rules away only now
proves installed saved
allow_package_files
known_nginx_files
op() { hot_install "$PACKAGE"; on_router 60 "reload_config; sleep 20"; prove saved vm "ls -la /var/run/config.md5"; }
