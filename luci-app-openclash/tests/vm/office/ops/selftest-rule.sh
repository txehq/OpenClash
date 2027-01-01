# self-test: one existing firewall rule removed
want "nft inet fw4 chain input_wan" "the rule Allow-Ping is gone"
op() { on_router 20 'nft delete rule inet fw4 input_wan handle $(nft -a list chain inet fw4 input_wan | sed -n "/Allow-Ping/s/.*# handle //p")'; }
