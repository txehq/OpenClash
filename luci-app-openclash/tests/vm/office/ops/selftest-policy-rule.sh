# self-test: one existing policy rule of the VPN removed
want "policy-rule IPv4 priority 1010" "the VPN's source rule is gone"
op() { on_router 20 "ip rule del pref 1010"; }
