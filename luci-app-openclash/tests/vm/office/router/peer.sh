#!/bin/sh
# office-peer <name>: answers one HTTP request with the service's name and the address it was
# asked from (run by socat in the network namespace of a container or the VPN's far end)
while read -r l; do l=$(printf %s "$l" | tr -d '\r'); [ -z "$l" ] && break; done
b="service=$1 exit=$SOCAT_PEERADDR"
printf 'HTTP/1.0 200 OK\r\nContent-Length: %s\r\n\r\n%s\n' $((${#b} + 1)) "$b"
