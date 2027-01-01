#!/usr/bin/env python3
"""wan.py <pcap> [since-epoch [until-epoch]]: what left the router's WAN port, from qemu's own
capture. Prints packets per destination, and LEAK lines for every packet that no core may send:
to the canary networks 198.51.100.0/24 (only engineers ever talk to it, and their cores send it
to a SOCKS exit), with an engineer source, or IPv6 of an engineer."""
import collections
import ipaddress
import struct
import sys

since = float(sys.argv[2]) if len(sys.argv) > 2 else 0
until = float(sys.argv[3]) if len(sys.argv) > 3 else 9e18
CANARY = ipaddress.ip_network("198.51.100.0/24")
ENG = ipaddress.ip_network("10.40.0.0/16")
WAN = bytes.fromhex("5254000c0001")
out, leaks, total = collections.Counter(), collections.Counter(), 0
with open(sys.argv[1], "rb") as f:
    f.read(24)
    while True:
        h = f.read(16)
        if len(h) < 16:
            break
        s, us, n, _ = struct.unpack("<IIII", h)
        d = f.read(n)
        t = s + us / 1e6
        if t < since or t > until or len(d) < 34 or d[6:12] != WAN:
            continue  # only frames the router sent
        total += 1
        kind = d[12:14]
        if kind == b"\x86\xdd":
            dst = ipaddress.ip_address(d[38:54])
            out["ip6 " + str(dst)] += 1
            if dst in ipaddress.ip_network("2001:db8::/32"):
                leaks["ip6 %s -> %s" % (ipaddress.ip_address(d[22:38]), dst)] += 1
            continue
        if kind != b"\x08\x00":
            out["ethertype " + kind.hex()] += 1
            continue
        ihl, proto = (d[14] & 15) * 4, d[23]
        src, dst = ipaddress.ip_address(d[26:30]), ipaddress.ip_address(d[30:34])
        port = struct.unpack(">H", d[14 + ihl + 2:14 + ihl + 4])[0] if proto in (6, 17) else 0
        key = "%s %s:%d" % ({6: "tcp", 17: "udp", 1: "icmp"}.get(proto, proto), dst, port)
        out[key] += 1
        if dst in CANARY or src in ENG or dst in ENG:
            leaks["%s from %s" % (key, src)] += 1
print("WAN frames sent by the router: %d" % total)
for k, v in out.most_common(14):
    print("  %6d %s" % (v, k))
for k, v in leaks.most_common(20):
    print("LEAK %d %s" % (v, k))
print("leaks: %d" % sum(leaks.values()))
