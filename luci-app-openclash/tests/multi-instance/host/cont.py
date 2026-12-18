#!/usr/bin/env python3
"""Continuity client for the rollout test (TXE-12019), run inside a client netns of the test
host, never against a production router.

    cont.py <router ip> <dns port> <status file>

Resolves whoami.test through the instance DNS (a fake-ip), then keeps two flows through the
proxy of that instance open until <status file>.stop exists:
- TCP: one connection to whoami.test:8098, which sends a tick every 0.5 s; an EOF or error is
  a reset (counted, then it reconnects)
- UDP: a datagram to 192.0.2.97:8097 (TEST-NET, which the test exits map to their UDP echo:
  mihomo resolves a domain itself before it sends UDP through SOCKS5) every 0.5 s, each
  answered by the echo
Every second it writes <status file> as JSON: resets, ticks, longest TCP silence, UDP sent,
answered, lost, longest UDP silence, and the exits seen.
"""
import json
import os
import socket
import struct
import sys
import threading
import time

router, dns_port, status = sys.argv[1], int(sys.argv[2]), sys.argv[3]


def resolve(name):
    q = struct.pack("!HHHHHH", 0x1234, 0x0100, 1, 0, 0, 0)
    for part in name.split("."):
        q += bytes([len(part)]) + part.encode()
    q += b"\x00" + struct.pack("!HH", 1, 1)
    s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    s.settimeout(3)
    s.sendto(q, (router, dns_port))
    d, _ = s.recvfrom(512)
    return socket.inet_ntoa(d[-4:])


st = {"ip": None, "tcp_resets": 0, "tcp_errors": [], "ticks": 0, "tcp_max_gap": 0.0,
      "udp_sent": 0, "udp_answered": 0, "udp_max_gap": 0.0, "exits": [], "started": time.time()}
lock = threading.Lock()
stop = lambda: os.path.exists(status + ".stop")


def tcp():
    while not stop():
        try:
            c = socket.create_connection((st["ip"], 8098), timeout=10)
            c.settimeout(10)
            last, buf = time.time(), b""
            while not stop():
                d = c.recv(4096)
                if not d:
                    raise OSError("EOF")
                now = time.time()
                buf += d
                while b"\n" in buf:
                    line, buf = buf.split(b"\n", 1)
                    with lock:
                        st["ticks"] += 1
                        st["tcp_max_gap"] = max(st["tcp_max_gap"], round(now - last, 2))
                        ex = line.decode().split("exit=")[-1]
                        if ex not in st["exits"]:
                            st["exits"].append(ex)
                    last = now
            c.close()
        except OSError as e:
            if stop():
                break
            with lock:
                st["tcp_resets"] += 1
                st["tcp_errors"].append("%s %s" % (time.strftime("%H:%M:%S"), e))
            time.sleep(1)


def udp():
    u = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    u.settimeout(0.1)
    last, n = time.time(), 0
    while not stop():
        n += 1
        u.sendto(b"seq %d" % n, ("192.0.2.97", 8097))
        with lock:
            st["udp_sent"] += 1
        end = time.time() + 0.5
        while time.time() < end:
            try:
                d, _ = u.recvfrom(2048)
                now = time.time()
                with lock:
                    st["udp_answered"] += 1
                    st["udp_max_gap"] = max(st["udp_max_gap"], round(now - last, 2))
                last = now
            except socket.timeout:
                pass


st["ip"] = resolve("whoami.test")
for f in (tcp, udp):
    threading.Thread(target=f, daemon=True).start()
while not stop():
    time.sleep(1)
    with lock:
        st["udp_lost"] = st["udp_sent"] - st["udp_answered"]
        st["seconds"] = round(time.time() - st["started"])
        tmp = status + ".tmp"
        with open(tmp, "w") as f:
            json.dump(st, f)
        os.replace(tmp, status)
