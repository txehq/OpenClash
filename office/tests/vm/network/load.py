#!/usr/bin/env python3
"""load.py: many connections, run inside a network namespace.
  load.py serve <port>                        TCP that holds every connection and UDP echo, on every address
  load.py hold <n> <ip> <port> <stop>         open n TCP connections at once and keep what opens, until the
                                              file exists; then say how many are still open. <stop>.tick: one byte through each
  load.py udp <n> <ip> <port>                 n datagrams from n ports; how many were answered
  load.py short <rate> <seconds> <ip> <port>  open and close at this rate
  load.py probe <stop> <name|ip:port>         a new connection 4 times a second: how many failed, the slowest
"""
import asyncio
import os
import resource
import socket
import sys
import time

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import eng  # noqa: E402

resource.setrlimit(resource.RLIMIT_NOFILE, (200000, 200000))


async def serve(port):
    async def one(r, w):
        try:
            w.write(b"x")
            await r.read()
        except OSError:
            pass
        w.close()

    class Echo(asyncio.DatagramProtocol):
        def connection_made(self, t):
            self.t = t

        def datagram_received(self, d, a):
            self.t.sendto(d, a)

    await asyncio.get_running_loop().create_datagram_endpoint(Echo, ("0.0.0.0", port))
    async with await asyncio.start_server(one, "0.0.0.0", port, backlog=4096) as s:
        await s.serve_forever()


async def connect(ip, port, wait=6):
    """a connection through which the far end was heard, or None"""
    w = None
    try:
        r, w = await asyncio.wait_for(asyncio.open_connection(ip, port), wait)
        if await asyncio.wait_for(r.read(1), wait):
            return r, w
    except (OSError, asyncio.TimeoutError):
        pass
    if w:
        w.close()
    return None


async def hold(n, ip, port, stop):
    got = []
    for i in range(0, n, 200):
        got += [c for c in await asyncio.gather(*(connect(ip, port) for _ in range(min(200, n - i)))) if c]
    print("opened=%d of %d" % (len(got), n), flush=True)
    tick = stop + ".tick"
    while not os.path.exists(stop):
        await asyncio.sleep(0.2)
        if tick and os.path.exists(tick):
            tick = ""
            for _, w in got:
                w.write(b".")
    dead = sum(1 for r, w in got if r.at_eof() or w.is_closing())
    print("still-open=%d" % (len(got) - dead))


async def short(rate, seconds, ip, port):
    done = [0, 0]

    async def one():
        c = await connect(ip, port, 3)
        done[0 if c else 1] += 1
        if c:
            c[1].close()

    tasks, end = [], time.time() + seconds
    while time.time() < end:
        tasks += [asyncio.ensure_future(one()) for _ in range(rate // 10)]
        await asyncio.sleep(0.1)
    await asyncio.gather(*tasks)
    print("ok=%d refused=%d" % tuple(done))


def udp(n, ip, port):
    socks = []
    for i in range(n):
        s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
        s.setblocking(False)
        s.sendto(b"u", (ip, port))
        socks.append(s)
        if i % 50 == 49:
            time.sleep(0.01)
    time.sleep(1)
    got = 0
    for s in socks:
        try:
            got += bool(s.recv(10))
        except OSError:
            pass
    print("sent=%d answered=%d" % (n, got))


def probe(stop, to):
    n = bad = slow = 0
    while not os.path.exists(stop):
        t = time.time()
        if ":" in to:
            ip, port = to.split(":")
            try:
                s = socket.create_connection((ip, int(port)), 5)
                s.settimeout(5)
                ok = bool(s.recv(1))
                s.close()
            except OSError:
                ok = False
        else:
            ok = "exit=" in eng.get(to, 8099)
        n += 1
        bad += not ok
        slow = max(slow, time.time() - t)
        time.sleep(0.25)
    print("new=%d failed=%d slowest=%dms" % (n, bad, slow * 1000))


if __name__ == "__main__":
    a = sys.argv[1:]
    if a[0] == "serve":
        asyncio.run(serve(int(a[1])))
    elif a[0] == "hold":
        asyncio.run(hold(int(a[1]), a[2], int(a[3]), a[4]))
    elif a[0] == "short":
        asyncio.run(short(int(a[1]), int(a[2]), a[3], int(a[4])))
    elif a[0] == "udp":
        udp(int(a[1]), a[2], int(a[3]))
    else:
        probe(a[1], a[2])
