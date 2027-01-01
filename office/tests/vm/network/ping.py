#!/usr/bin/env python3
"""ping.py <ip>: ping | no-ping. ping.py six: sends router and neighbour solicitations on eth0 and
waits for any IPv6 frame of the router: some | none."""
import socket
import struct
import sys
import time

if sys.argv[1] == "six":
    ROUTER = bytes.fromhex("5254000c000a")
    s = socket.socket(socket.AF_PACKET, socket.SOCK_RAW, socket.ntohs(0x86dd))
    s.bind(("eth0", 0))
    s.settimeout(0.5)
    i = socket.socket(socket.AF_INET6, socket.SOCK_RAW, socket.IPPROTO_ICMPV6)
    i.setsockopt(socket.IPPROTO_IPV6, socket.IPV6_MULTICAST_HOPS, 255)
    i.setsockopt(socket.SOL_SOCKET, 25, b"eth0")
    for _ in range(3):
        i.sendto(struct.pack(">BBHI", 133, 0, 0, 0), ("ff02::2", 0))
        i.sendto(struct.pack(">BBHHH", 128, 0, 0, 1, 1), ("ff02::1", 0))
        time.sleep(0.3)
    end, got = time.time() + 3, 0
    while time.time() < end:
        try:
            d, a = s.recvfrom(2048)
            got += d[6:12] == ROUTER
        except OSError:
            pass
    print("some %d" % got if got else "none")
    sys.exit()
s = socket.socket(socket.AF_INET, socket.SOCK_RAW, socket.IPPROTO_ICMP)
s.settimeout(1)
h = struct.pack(">BBHHH", 8, 0, 0, 77, 1)
c = sum(struct.unpack(">4H", h))
c = ~((c & 0xffff) + (c >> 16)) & 0xffff
for _ in range(2):
    try:
        s.sendto(struct.pack(">BBHHH", 8, 0, c, 77, 1), (sys.argv[1], 0))
        d = s.recv(1024)
        if d[20] == 0:
            print("ping")
            sys.exit()
    except OSError:
        pass
print("no-ping")
