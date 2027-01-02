#!/usr/bin/env python3
"""load.py <address> <seconds> <connections/s> <Mbit/s> <out>: one client's load, in its network namespace. New connections to
port 80 of the address, each a small request, at a fixed rate whatever the answers do, and downloads paced
to the rate. Writes what came back: the seconds to the first byte of each, the failures, the bytes."""
import json
import socket
import sys
import threading
import time

dst, seconds, rate, mbit, out = sys.argv[1], float(sys.argv[2]), float(sys.argv[3]), float(sys.argv[4]), sys.argv[5]
first, failed, got, lock = [], [], [0], threading.Lock()
end = time.monotonic() + seconds


def ask():
    t = time.monotonic()
    try:
        with socket.create_connection((dst, 80), 5) as s:
            s.sendall(b"GET / HTTP/1.0\r\n\r\n")
            if not s.recv(100):
                raise OSError("closed without an answer")
        with lock:
            first.append(time.monotonic() - t)
    except OSError as e:
        with lock:
            failed.append(str(e))


def asks():
    t = time.monotonic()
    while rate and time.monotonic() < end:
        threading.Thread(target=ask, daemon=True).start()
        t += 1 / rate
        time.sleep(max(0, t - time.monotonic()))


def download():
    """the echo server sends back what it gets: as much down as up. 0 Mbit/s: none; below 0: as fast as it goes"""
    if not mbit:
        return
    chunk, t = b"x" * 16384, time.monotonic()
    try:
        with socket.create_connection((dst, 7007), 5) as s:
            s.settimeout(10)

            def send():
                nonlocal t
                try:
                    while time.monotonic() < end:
                        s.sendall(chunk)
                        if mbit > 0:
                            t += len(chunk) * 8 / mbit / 1e6
                            time.sleep(max(0, t - time.monotonic()))
                    s.shutdown(socket.SHUT_WR)
                except OSError as e:
                    failed.append("upload: %s" % e)
            threading.Thread(target=send, daemon=True).start()
            while True:
                d = s.recv(262144)
                if not d:
                    break
                got[0] += len(d)
    except OSError as e:
        failed.append("download: %s" % e)


ts = [threading.Thread(target=f) for f in (asks, download)]
for x in ts:
    x.start()
for x in ts:
    x.join()
time.sleep(5)
with lock:
    json.dump({"first": first, "failed": failed, "bytes": got[0], "seconds": seconds}, open(out, "w"))
