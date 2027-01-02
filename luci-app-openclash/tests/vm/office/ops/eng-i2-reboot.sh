# a reboot with two engineers, whose networks are made again after it: nothing of theirs leaves before or after. With instance 2 and a client of its own
INSTANCE2=1
. "$OFF/ops/eng-reboot.sh"
# until instance 2 is there, instance 1 has its clients too, and a flow that began then stays with it until it ends
w="TXE-13765 at boot instance 1 comes first, and serves the clients of instance 2 until that is there, or for a moment nobody does"
sometimes "past new connections of the annex: exit=203.0.113.193, from <30-90> s to <30-120> s" "$w"
sometimes "past new connections of the annex: exit=203.0.113.201, from <30-90> s to <30-120> s" "$w"
sometimes "past udp of the annex: exit=203.0.113.201, from <30-90> s to <30-400> s" "$w"
sometimes "policy-rule IPv4 priority 400: new: {\"fwmark\": \"0x163\", \"src\": \"all\", \"table\": \"355\"}" "TXE-13765 OpenClash adds its policy rule without a priority"
sometimes "policy-rule IPv4 priority 998: gone (was: {\"fwmark\": \"0x163\", \"src\": \"all\", \"table\": \"355\"})" "TXE-13765 OpenClash adds its policy rule without a priority"
