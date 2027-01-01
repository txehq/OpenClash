#!/usr/bin/env python3
"""ticker.py <ip> <port>: TCP server, each client gets a line every 0.1 s and is echoed.
ticker.py client <ip> <port> <seconds>: prints how many lines came and when the last one did."""
import socket
import sys
import threading
import time


def serve(c):
    try:
        while True:
            c.sendall(b"tick\n")
            time.sleep(0.1)
    except OSError:
        pass


if sys.argv[1] != "client":
    s = socket.socket()
    s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
    s.bind((sys.argv[1], int(sys.argv[2])))
    s.listen(8)
    while True:
        threading.Thread(target=serve, args=(s.accept()[0],), daemon=True).start()
s = socket.create_connection((sys.argv[2], int(sys.argv[3])), 3)
s.settimeout(0.5)
end, n, last, why = time.time() + float(sys.argv[4]), 0, 0, "open"
while time.time() < end:
    try:
        b = s.recv(4096)
        if not b:
            why = "eof"
            break
        n, last = n + b.count(b"tick"), time.time()
    except socket.timeout:
        pass
    except OSError as e:
        why = type(e).__name__
        break
print("ticks=%d last=%.1f end=%s" % (n, last, why))
