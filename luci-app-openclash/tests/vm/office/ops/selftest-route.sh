# self-test: one existing route removed
want "route IPv4 table main 203.0.113.64/27 *" "the branch route is gone"
op() { on_router 20 "ip route del 203.0.113.64/27"; }
