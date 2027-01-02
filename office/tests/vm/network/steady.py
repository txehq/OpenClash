#!/usr/bin/env python3
"""steady.py: UDP that never pauses, as in a call; run inside a network namespace.
  steady.py send <log> <stop> <word=ip:port>...   a packet every 5 ms to each from one port, or every 20 ms when
                                             the word is load, until the file exists; the log
                                             gets the time and the word for each answer. To port 53 it is a question,
                                             and to port 67 it is sent from port 68
  steady.py serve <log> <ip:port>            answers, and the log gets the time and the sender of each packet
  steady.py push <log> <ip:port>             the same, and it goes on sending to everybody who ever asked
  steady.py gap <log> <what> <from> <to>     how many lines with this word, and the longest time without one, in seconds,
                                             and when that began
"""
import os
import selectors
import socket
import sys
import time


def send(log, stop, *targets):
    sel, socks = selectors.DefaultSelector(), []
    ask = b"\1\1\1\0\0\1\0\0\0\0\0\0\6whoami\4test\0\0\1\0\1"
    for t in targets:
        word, to = t.split("=")
        ip, port = to.split(":")
        s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
        s.setblocking(False)
        s.bind(("", 68 if port == "67" else 0))
        sel.register(s, selectors.EVENT_READ, word)
        socks.append((s, (ip, int(port)), ask if port == "53" else b"steady packet", 4 if word == "load" else 1))
    nxt, turn = time.time(), 0
    with open(log, "w", buffering=1) as out:
        while not os.path.exists(stop):
            turn += 1
            for i, (s, to, what, often) in enumerate(socks):
                if (turn + i) % often:
                    continue
                try:
                    s.sendto(what, to)
                except OSError:
                    pass
            nxt = max(nxt + 0.005, time.time() - 0.05)
            while True:
                for key, _ in sel.select(max(0, nxt - time.time())):
                    try:
                        key.fileobj.recv(2000)
                        out.write("%.3f %s\n" % (time.time(), key.data))
                    except OSError:
                        pass
                if time.time() >= nxt:
                    break


def serve(log, at, every=None):
    ip, port = at.split(":")
    s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    s.bind((ip, int(port)))
    s.settimeout(every)
    known, nxt = set(), time.time()
    with open(log, "w", buffering=1) as out:
        while True:
            try:
                d, a = s.recvfrom(2000)
                out.write("%.3f %s\n" % (time.time(), a[0]))
                known.add(a)
                s.sendto(d, a)
            except OSError:
                pass
            if every and time.time() >= nxt:
                nxt = time.time() + every
                for a in known:
                    s.sendto(b"without being asked", a)


def gap(log, what, begin, end):
    begin, end = float(begin), float(end)
    at = [t for t, w in ((float(x.split()[0]), x.split()[1]) for x in open(log) if x.endswith("\n")) if w == what and begin <= t <= end]
    long, when = max((b - a, a) for a, b in zip([begin] + at, at + [end]))
    print("n=%d gap=%.2f after %.1f s" % (len(at), long, when - begin))


if __name__ == "__main__":
    {"send": send, "serve": serve, "push": lambda log, at: serve(log, at, 0.01), "gap": gap}[sys.argv[1]](*sys.argv[2:])
