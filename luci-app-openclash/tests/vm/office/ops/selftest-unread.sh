# self-test: a source the check cannot read (nft does not run) is a failure, not "no change"
want "unread nft (after)" "the firewall could not be read"
op() { on_router 20 "mv /usr/sbin/nft /usr/sbin/nft.away"; }
