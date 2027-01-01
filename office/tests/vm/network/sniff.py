#!/usr/bin/env python3
"""sniff.py <netns> <dev> <out> <seconds>: writes FORGED lines for forged packets that arrive
there from the router (not those the sender's own stack sees leaving)."""
import os
import socket
import sys
import time

ns, dev, out, secs = sys.argv[1:5]
if os.environ.get("IN_NS") != "1":
    os.environ["IN_NS"] = "1"
    os.execvp("ip", ["ip", "netns", "exec", ns, "python3"] + sys.argv)
ROUTER = bytes.fromhex("5254000c000a")
s = socket.socket(socket.AF_PACKET, socket.SOCK_RAW, socket.ntohs(3))
s.bind((dev, 0))
s.settimeout(0.3)
end = time.time() + float(secs)
n = 0
with open(out, "w") as f:
    while time.time() < end:
        try:
            d, a = s.recvfrom(4096)
        except OSError:
            continue
        if a[2] == socket.PACKET_OUTGOING or d[6:12] != ROUTER:
            continue
        n += 1
        if b"FORGED" in d or (d[12:14] == b"\x08\x00" and d[14 + 9] == 6 and b"\x15\xb4" == d[34:36]):
            f.write("FORGED %s\n" % d[14:60].hex())
    f.write("frames from the router seen: %d\n" % n)
