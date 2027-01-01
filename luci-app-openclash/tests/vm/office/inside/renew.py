#!/usr/bin/env python3
"""renew.py <client> <address> <server> [release]: renew the DHCP lease of the address the client holds, as
RFC 2131 4.3.2 has it (DHCPREQUEST from that address to the server), run in the client's network
namespace. udhcpc can only start from nothing, and dnsmasq then offers an address that nobody
answers on: not the one the client still has. Prints the lease as dhcp.sh does. Exits 1 without an
answer, 3 when the server refuses the address. With "release" it gives the address back instead."""
import os
import socket
import struct
import sys

client, held, server = sys.argv[1:4]
mac = bytes.fromhex(open("/sys/class/net/eth0/address").read().strip().replace(":", ""))
xid = os.urandom(4)
pkt = struct.pack("!BBBB4sHH4s4s4s4s", 1, 1, 6, 0, xid, 0, 0, socket.inet_aton(held), b"\0" * 4,
                  b"\0" * 4, b"\0" * 4) + mac.ljust(16, b"\0") + b"\0" * 192 + b"\x63\x82\x53\x63"
release = sys.argv[4:] == ["release"]
opts = [(53, b"\x07"), (54, socket.inet_aton(server)), (61, b"\x01" + mac)] if release else \
    [(53, b"\x03"), (61, b"\x01" + mac), (12, client.encode()), (55, bytes([1, 3, 6, 15, 51]))]
for code, val in opts:
    pkt += bytes([code, len(val)]) + val
s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
s.setsockopt(socket.SOL_SOCKET, socket.SO_BROADCAST, 1)
s.bind(("", 68))
s.settimeout(1)
if release:
    s.sendto(pkt + b"\xff", (server, 67))    # has no answer
    sys.exit(0)
for _ in range(3):
    try:
        s.sendto(pkt + b"\xff", (server, 67))
        d = s.recv(2048)
    except OSError:
        continue
    if d[4:8] != xid:
        continue
    opt, i = {}, 240
    while i < len(d) and d[i] != 255:
        if d[i]:
            opt[d[i]] = d[i + 2:i + 2 + d[i + 1]]
            i += d[i + 1] + 1
        i += 1
    if opt.get(53) == b"\x06":
        sys.exit(3)
    if opt.get(53) != b"\x05":
        continue
    ips = lambda c: " ".join(socket.inet_ntoa(opt[c][n:n + 4]) for n in range(0, len(opt.get(c, b"")), 4))
    mask = bin(int.from_bytes(opt.get(1, b""), "big")).count("1")
    print("ip=%s mask=%d router=%s dns=%s domain=%s lease=%d" % (
        socket.inet_ntoa(d[16:20]), mask, ips(3), ips(6), opt.get(15, b"").rstrip(b"\0").decode(),
        struct.unpack("!I", opt[51])[0]))
    sys.exit(0)
sys.exit(1)
