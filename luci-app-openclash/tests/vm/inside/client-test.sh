#!/bin/sh
# client-test.sh <netns> <dns-port> <tag>: resolve whoami.test via the instance DNS port on the
# router (what AdGuard per-client upstream would do), then fetch through the router.
ns=$1; port=$2; tag=$3
ip=$(sudo ip netns exec "$ns" dig +short +time=3 +tries=1 @$(sudo ip netns exec "$ns" ip route | awk "/default/{print \$3}") -p "$port" whoami.test | head -1)
echo "[$ns] dns@$port whoami.test -> ${ip:-NO-ANSWER}"
[ -n "$ip" ] || exit 1
echo "[$ns] http -> $(sudo ip netns exec "$ns" curl -s -m 8 --resolve whoami.test:8099:$ip http://whoami.test:8099/$tag || echo FAILED rc=$?)"
