# instance 2 added, and then "Save & Apply" in LuCI: instances 2 to 9 have an entry in the firewall's settings, so
# LuCI reloads the firewall, and for some seconds existing clients leave past Clash
. "$OFF/router/disturb.sh"
proves instance-added saved
instance2_allow
known_fw 16
known_rule_moves 997
prepare() { hot_install "$PACKAGE"; on_router 30 "reload_config; sleep 5"; }
op() { instance2_add; sleep 5; on_router 60 "reload_config; sleep 15"; prove saved vm "ls -la /var/run/config.md5"; }
