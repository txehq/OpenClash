# the setup script commits the router's firewall settings on a full disk and is killed: see
# ../router/commit-cut.sh (TXE-13744)
. "$OFF/router/helpers.sh"
proves never-cut
prepare() { hot_install "$PACKAGE"; }
op() {
   tar -xzOf "$PACKAGE" ./data.tar.gz | tar -xzO ./etc/uci-defaults/luci-openclash > /work/setup
   vm "cat > /tmp/luci-openclash" < /work/setup
   vm "cat > /tmp/office-commit.sh" < "$OFF/router/commit-cut.sh"
   on_router 250 "sh /tmp/office-commit.sh"
   prove never-cut evidence
}
