#!/usr/bin/env python3
"""load.py: many connections, run inside a network namespace.
  load.py serve <port>                        TCP that holds every connection and UDP echo, on every address
  load.py hold <n> <ip> <port> <stop>         open n TCP connections at once and keep what opens, until the
                                              file exists; then say how many are still open. <stop>.tick: one byte through each
  load.py udp <n> <ip> <port> [<rate>]        n datagrams from n ports; how many were answered
  load.py short <rate> <seconds> <ip> <port>  open and close at this rate; a line for each minute when it is longer.
                                              <ip> 192.0.2.*: to 200 addresses in turn
  load.py socks <ip> <port>                   a SOCKS5 server for UDP only, which answers each datagram itself
  load.py probe <stop> <name|ip:port>         a new connection 4 times a second: how many failed, the slowest
"""
import asyncio
import itertools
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


async def socks(ip, port):
    class Answer(asyncio.DatagramProtocol):
        def connection_made(self, t):
            self.t = t

        def datagram_received(self, d, a):
            self.t.sendto(d, a)

    async def one(r, w):
        t = None
        try:
            await r.readexactly((await r.readexactly(2))[1])
            w.write(b"\x05\x00")
            await r.readexactly(3)
            n = {1: 4, 4: 16}.get((await r.readexactly(1))[0]) or (await r.readexactly(1))[0]
            await r.readexactly(n + 2)
            t, _ = await asyncio.get_running_loop().create_datagram_endpoint(Answer, (ip, 0))
            w.write(b"\x05\x00\x00\x01" + socket.inet_aton(ip) + t.get_extra_info("sockname")[1].to_bytes(2, "big"))
            await r.read()
        except (OSError, asyncio.IncompleteReadError):
            pass
        if t:
            t.close()
        w.close()

    async with await asyncio.start_server(one, ip, port, backlog=4096) as s:
        await s.serve_forever()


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
    done, turn = [0, 0], itertools.cycle(range(1, 201))

    async def one():
        c = await connect(ip.replace("*", str(next(turn))), port, 3)
        done[0 if c else 1] += 1
        if c:
            c[1].close()

    tasks, begin, minute, last = [], time.time(), 1, (0, 0)
    while time.time() < begin + seconds:
        if seconds > 60 and time.time() >= begin + 60 * minute:
            print("minute %d: ok=%d refused=%d" % (minute, done[0] - last[0], done[1] - last[1]), flush=True)
            minute, last = minute + 1, tuple(done)
        tasks += [asyncio.ensure_future(one()) for _ in range(rate // 10)]
        await asyncio.sleep(0.1)
    await asyncio.gather(*tasks)
    print("ok=%d refused=%d" % tuple(done))


def udp(n, ip, port, rate=5000):
    socks = []
    for i in range(n):
        s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
        s.setblocking(False)
        s.sendto(b"u", (ip, port))
        socks.append(s)
        if i % 50 == 49:
            time.sleep(50 / rate)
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
    why, begin = "", time.time()
    while not os.path.exists(stop):
        t = time.time()
        if ":" in to:
            ip, port = to.split(":")
            try:
                s = socket.create_connection((ip, int(port)), 5)
                s.settimeout(5)
                ok = bool(s.recv(1))
                s.close()
                got = "closed"
            except OSError as e:
                ok, got = False, repr(e)
        else:
            got = eng.get(to, 8099)
            ok = "exit=" in got
        n += 1
        if not ok:
            why += " [%.1f s: %s, after %d ms]" % (t - begin, got, (time.time() - t) * 1000)
        bad += not ok
        slow = max(slow, time.time() - t)
        time.sleep(0.25)
    print("new=%d failed=%d slowest=%dms%s" % (n, bad, slow * 1000, why[:400]))


if __name__ == "__main__":
    a = sys.argv[1:]
    if a[0] == "serve":
        asyncio.run(serve(int(a[1])))
    elif a[0] == "socks":
        asyncio.run(socks(a[1], int(a[2])))
    elif a[0] == "hold":
        asyncio.run(hold(int(a[1]), a[2], int(a[3]), a[4]))
    elif a[0] == "short":
        asyncio.run(short(int(a[1]), int(a[2]), a[3], int(a[4])))
    elif a[0] == "udp":
        udp(int(a[1]), a[2], int(a[3]), *map(int, a[4:]))
    else:
        probe(a[1], a[2])
