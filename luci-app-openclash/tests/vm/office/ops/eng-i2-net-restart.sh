# the whole network restarted beside two engineers: their networks are gone until they are made again, and nothing leaves. With instance 2 and a client of its own
INSTANCE2=1
. "$OFF/ops/eng-net-restart.sh"
known_rule_moves 399
known "policy-rule IPv4 priority 398: new: {\"fwmark\": \"0x163\", \"src\": \"all\", \"table\": \"355\"}" "TXE-13765 OpenClash adds its policy rule without a priority"
known "policy-rule IPv4 priority 998: gone (was: {\"fwmark\": \"0x163\", \"src\": \"all\", \"table\": \"355\"})" "TXE-13765 OpenClash adds its policy rule without a priority"
