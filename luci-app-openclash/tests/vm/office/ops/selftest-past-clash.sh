# self-test: for five seconds instance 1's rules let the LAN past Clash
# Who asks by address just then leaves directly and is answered, so silence cannot show it. By name there is
# silence, because a fake IP leads nowhere else
want "past new connections by address through Clash" "a new connection left from another exit"
want "past new udp by address through Clash" "and so did UDP"
want "gap new connections through Clash" "by name nobody answers"
want "broken new connections through Clash" "by name nobody answers"
# its entry in the connection table, and in the one for offloading, is from the time past Clash
want "lost udp through Clash" "an open UDP flow does not find back by itself"
op() {
   on_router 20 'for c in openclash openclash_mangle; do nft insert rule inet fw4 $c iifname br-lan return comment \"office-past\" || exit 1; done'
   sleep 5
   on_router 20 'for c in openclash openclash_mangle; do nft delete rule inet fw4 $c handle $(nft -a list chain inet fw4 $c | sed -n "/office-past/s/.*# handle //p") || exit 1; done'
}
