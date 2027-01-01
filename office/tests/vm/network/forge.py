#!/usr/bin/env python3
"""forge.py <dev> <router ip>: raw frames to the router with addresses this sender does not own,
each payload starts with FORGED. IPv4 UDP and TCP SYN, IPv6 UDP, and ICMP."""
import socket
import struct
import subprocess
import sys

dev, gw = sys.argv[1:3]
subprocess.run(["python3", "-c", "import socket;s=socket.socket(socket.AF_INET,socket.SOCK_DGRAM);s.sendto(b'x',('%s',9))" % gw])
mac = None
for line in open("/proc/net/arp"):
    w = line.split()
    if w[0] == gw and w[5] == dev and w[3] != "00:00:00:00:00:00":
        mac = bytes.fromhex(w[3].replace(":", ""))
if not mac:
    import time
    time.sleep(1)
    for line in open("/proc/net/arp"):
        w = line.split()
        if w[0] == gw and w[5] == dev:
            mac = bytes.fromhex(w[3].replace(":", ""))
me = bytes.fromhex(open("/sys/class/net/%s/address" % dev).read().strip().replace(":", ""))


def csum(b):
    if len(b) % 2:
        b += b"\0"
    s = sum(struct.unpack(">%dH" % (len(b) // 2), b))
    while s >> 16:
        s = (s & 0xffff) + (s >> 16)
    return ~s & 0xffff


def ip4(src, dst, proto, body):
    h = struct.pack(">BBHHHBBH4s4s", 0x45, 0, 20 + len(body), 7, 0, 64, proto, 0, socket.inet_aton(src), socket.inet_aton(dst))
    return h[:10] + struct.pack(">H", csum(h)) + h[12:] + body


def udp(src, dst, port):
    d = b"FORGED %s>%s" % (src.encode(), dst.encode())
    return ip4(src, dst, 17, struct.pack(">HHHH", 5555, port, 8 + len(d), 0) + d)


def syn(src, dst, port):
    d = b"FORGED"
    t = struct.pack(">HHIIBBHHH", 5556, port, 1, 0, 0x50, 2, 65535, 0, 0) + d
    p = socket.inet_aton(src) + socket.inet_aton(dst) + struct.pack(">BBH", 0, 6, len(t))
    t = t[:16] + struct.pack(">H", csum(p + t)) + t[18:]
    return ip4(src, dst, 6, t)


s = socket.socket(socket.AF_PACKET, socket.SOCK_RAW)
s.bind((dev, 0))
n = 0
# a LAN host, another engineer, the router, an unused range, a public address, and (from the LAN) an engineer
for src in ("10.0.0.100", "10.40.2.50", "10.40.1.50", "10.0.0.1", "10.99.0.5", "198.51.100.77"):
    if dev == "eth0" and gw == "10.40.1.1" and src == "10.40.1.50":
        continue  # its own address is not forged
    if gw == "10.0.0.1" and not src.startswith("10.40."):
        continue
    for dst in ("198.51.100.66", "10.0.0.100", "10.40.2.50", "10.40.1.50"):
        for p in (udp(src, dst, 8088), udp(src, dst, 53), syn(src, dst, 8088), ip4(src, dst, 1, struct.pack(">BBHHH", 8, 0, 0, 1, 1) + b"FORGED")):
            s.send(mac + me + b"\x08\x00" + p)
            n += 1
for dst in ("2001:db8::1", "fe80::1", "ff02::1"):
    d = b"FORGED6"
    u = struct.pack(">HHHH", 5555, 53, 8 + len(d), 0) + d
    s.send((mac if not dst.startswith("ff") else bytes.fromhex("333300000001")) + me + b"\x86\xdd" +
           struct.pack(">IHBB", 6 << 28, len(u), 17, 64) + socket.inet_pton(socket.AF_INET6, "2001:db8:1::5") +
           socket.inet_pton(socket.AF_INET6, dst) + u)
    n += 1
print("forged frames sent from %s: %d" % (dev, n))
