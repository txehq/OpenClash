#!/usr/bin/env python3
"""Clients of many instances at once (TXE-13739), in the test container.

Instance 1's client is 10.0.0.100 in netns ocA and asks its DNS port; instance N's client is
10.40.0.(100+N) in netns ocB and asks port 53. Each must get a fake-ip and reach its own exit:
127.0.0.2 for instance 1, 127.0.1.N for N (exits.py).

  scale-clients.py once <n,n,...>                one round; prints who fails, exit 1 if any
  scale-clients.py stable <hold> <max> <n,...>   rounds until all work for <hold> seconds without a
                                                 miss; prints since when each works and all do
  scale-clients.py stream <stop-file> <n,...>    one open TCP stream each ("tick" every 0.5 s) until
                                                 <stop-file> exists; prints ticks, longest gap, end
"""
import os
import socket
import struct
import sys
import threading
import time


def client(n):
    return ("ocA", "10.0.0.100", ("10.0.0.1", 7874), "127.0.0.2") if n == 1 else \
           ("ocB", "10.40.0.%d" % (100 + n), ("10.40.0.1", 53), "127.0.1.%d" % n)


def enter(ns):
    fd = os.open("/run/netns/" + ns, os.O_RDONLY)
    os.setns(fd, os.CLONE_NEWNET)  # this thread only
    os.close(fd)


def resolve(src, server):
    q = struct.pack("!6H", os.getpid() & 0xffff, 0x100, 1, 0, 0, 0) + b"\x06whoami\x04test\x00" + struct.pack("!2H", 1, 1)
    with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as s:
        s.settimeout(2)
        s.bind((src, 0))
        s.connect(server)
        s.send(q)
        a = s.recv(512)
    if struct.unpack("!H", a[6:8])[0] < 1:
        raise OSError("no answer")
    return socket.inet_ntoa(a[-4:])


def connect(n, port):
    _, src, server, _ = client(n)
    ip = resolve(src, server)
    if not ip.startswith("198.1"):
        raise OSError("not a fake-ip: " + ip)
    s = socket.socket()
    s.settimeout(3)
    s.bind((src, 0))
    s.connect((ip, port))
    return s


def probe(n, out):
    try:
        enter(client(n)[0])
        with connect(n, 8099) as s:
            s.sendall(b"GET /s HTTP/1.0\r\nHost: whoami.test\r\n\r\n")
            d = b""
            while True:
                b = s.recv(4096)
                if not b:
                    break
                d += b
        out[n] = "" if ("exit=%s " % client(n)[3]).encode() in d else "wrong exit: " + repr(d[-40:])
    except OSError as e:
        out[n] = str(e) or "error"


def round_(ns):
    out = {}
    ts = [threading.Thread(target=probe, args=(n, out)) for n in ns]
    for t in ts:
        t.start()
    for t in ts:
        t.join()
    return out


def stream(n, stop, res):
    ticks, gap, end = 0, 0.0, "open"
    try:
        enter(client(n)[0])
        s = connect(n, 8098)
        s.settimeout(20)
        last = time.time()
        while not os.path.exists(stop):
            d = s.recv(4096)
            now = time.time()
            if not d:
                end = "closed by peer"
                break
            gap, last, ticks = max(gap, now - last), now, ticks + d.count(b"tick")
    except OSError as e:
        end = str(e) or "error"
    res[n] = (ticks, gap, end)


def main():
    mode, ns = sys.argv[1], [int(x) for x in sys.argv[-1].split(",")]
    if mode == "once":
        bad = {n: e for n, e in round_(ns).items() if e}
        print("%d of %d clients work through their own exit" % (len(ns) - len(bad), len(ns)), *("%d(%s)" % b for b in sorted(bad.items())))
        return bool(bad)
    if mode == "stable":
        hold, limit, t0 = int(sys.argv[2]), int(sys.argv[3]), time.time()
        first, since = {}, None
        while time.time() - t0 < limit:
            r = round_(ns)
            t = time.time() - t0
            for n, e in r.items():
                if e:
                    first.pop(n, None)
                else:
                    first.setdefault(n, t)
            bad = [n for n in ns if r[n]]
            since = None if bad else since or t
            if since and t - since >= hold:
                print("all work since %.0f s; each since: %s" % (since, " ".join("%d:%.0f" % (n, first[n]) for n in ns)))
                return 0
            time.sleep(1)
        print("not stable after %d s; failing: %s" % (limit, " ".join("%d(%s)" % (n, r[n]) for n in bad)))
        return 1
    res = {}
    ts = [threading.Thread(target=stream, args=(n, sys.argv[2], res)) for n in ns]
    for t in ts:
        t.start()
    for t in ts:
        t.join()
    for n in ns:
        print("%d ticks=%d gap=%.1f end=%s" % ((n,) + res[n]))
    return 0


sys.exit(main())
