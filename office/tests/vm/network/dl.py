#!/usr/bin/env python3
"""dl.py <ip> <port> <seconds>: downloads; how much came, when the last byte did, how it ended."""
import socket, sys, threading, time
if sys.argv[1] == "serve":
    def give(c):
        try:
            while True: c.sendall(bytes(1 << 16))
        except OSError: pass
    l = socket.socket(); l.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1); l.bind((sys.argv[2], int(sys.argv[3]))); l.listen(8)
    while True: threading.Thread(target=give, args=(l.accept()[0],), daemon=True).start()
s = socket.create_connection((sys.argv[1], int(sys.argv[2])), 3)
s.settimeout(0.5)
end, n, last, why = time.time() + float(sys.argv[3]), 0, 0, "open"
ka = 0
while time.time() < end:
    try:
        b = s.recv(1 << 18)
        if not b:
            why = "Eof"; break
        n += len(b); last = time.time()
    except socket.timeout:
        if time.time() - ka > 1:  # like a client that still wants something
            ka = time.time()
            try: s.send(b"x")
            except OSError as e: why = type(e).__name__; break
    except OSError as e:
        why = type(e).__name__; break
print("MiB=%d last=%.1f end=%s" % (n >> 20, last, why))
