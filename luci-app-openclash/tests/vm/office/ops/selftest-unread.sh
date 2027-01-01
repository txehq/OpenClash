# self-test: a source the check cannot read (nft does not run) is a failure, not "no change"
for s in nft "section nft" "section nfttables"; do want "unread $s (after)" "the firewall could not be read"; done
op() { on_router 20 "mv /usr/sbin/nft /usr/sbin/nft.away"; }
