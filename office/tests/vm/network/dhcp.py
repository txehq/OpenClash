#!/usr/bin/env python3
"""dhcp.py <dev> [seconds]: DISCOVER, then REQUEST what the first offer gives; prints every server
that answers, the address, router and DNS, and the answer to the request."""
import os, socket, struct, sys, time
dev = sys.argv[1]; secs = float(sys.argv[2]) if len(sys.argv) > 2 else 3
mac = bytes.fromhex(open(f"/sys/class/net/{dev}/address").read().strip().replace(":", ""))
xid = os.urandom(4)
s = socket.socket(socket.AF_PACKET, socket.SOCK_RAW, socket.htons(0x0800)); s.bind((dev, 0)); s.settimeout(0.2)
def csum(b):
    if len(b) % 2: b += b"\0"
    t = sum(struct.unpack(">%dH" % (len(b) // 2), b))
    while t >> 16: t = (t & 0xffff) + (t >> 16)
    return ~t & 0xffff
def send(opts):
    p = struct.pack(">BBBB4sHH", 1, 1, 6, 0, xid, 0, 0x8000) + b"\0" * 16 + mac + b"\0" * 202 + b"\x63\x82\x53\x63" + opts + b"\xff"
    p += b"\0" * max(0, 300 - len(p))
    u = struct.pack(">HHHH", 68, 67, 8 + len(p), 0) + p
    h = struct.pack(">BBHHHBBH4s4s", 0x45, 0, 20 + len(u), 1, 0, 64, 17, 0, b"\0" * 4, b"\xff" * 4)
    h = h[:10] + struct.pack(">H", csum(h)) + h[12:]
    s.send(b"\xff" * 6 + mac + b"\x08\x00" + h + u)
def answers(t):
    out, end = [], time.time() + t
    while time.time() < end:
        try: d = s.recv(4096)
        except OSError: continue
        if len(d) < 290 or d[23] != 17 or d[34:38] != b"\0\x43\0\x44" or d[46:50] != xid: continue
        o, i, opts = {}, 42 + 240, d
        while i < len(opts) and opts[i] != 255:
            if opts[i] == 0: i += 1; continue
            o[opts[i]] = opts[i + 2:i + 2 + opts[i + 1]]; i += 2 + opts[i + 1]
        out.append((socket.inet_ntoa(d[58:62]), o, time.time() - sent))
    return out
ip = lambda b: socket.inet_ntoa(b[:4]) if b else "-"
sent = time.time()
send(b"\x35\x01\x01\x37\x03\x01\x03\x06")
offers = answers(secs)
print("offers=%d servers=%s" % (len(offers), ",".join(sorted({ip(o.get(54)) for _, o, _ in offers})) or "-"), end=" ")
if offers:
    a, o, late = offers[0]
    send(b"\x35\x01\x03\x32\x04" + socket.inet_aton(a) + b"\x36\x04" + o[54])
    acks = answers(1)
    print("address=%s router=%s dns=%s acks=%d type=%s offer-after=%.1fs" % (a, ip(o.get(3)), ip(o.get(6)), len(acks), acks[0][1][53][0] if acks else "-", late))
else:
    print()
