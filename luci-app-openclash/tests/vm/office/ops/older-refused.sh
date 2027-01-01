# back to the released v0.48.002_p1 with an instance 10, which that version takes for instance 1: refused (TXE-13744)
. "$OFF/router/helpers.sh"
proves refused
prepare() {
   hot_install "$PACKAGE"
   on_router 60 'set -e; touch /etc/config/openclash_instances
      uci set openclash_instances.settings=instances; uci set openclash_instances.settings.limit=21; uci commit openclash_instances
      sh /usr/share/openclash/openclash_instance.sh add 10; [ -f /etc/config/openclash_10 ]'
}
op() { hot_refused "$RELEASE" "0.48.002_p1 knows only the instances 1 to 9, .*: 10" "$PACKAGE"; }
