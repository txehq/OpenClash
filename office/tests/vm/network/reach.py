#!/usr/bin/env python3
"""reach.py tcp|dns <address, IPv6 too> <port>: one attempt: open | refused | reset | timeout
reach.py keep <address> <port> <seconds>: a datagram every 0.1 s from one port: answers, and when the last one came
reach.py send <address> <port> [<own port>]: three datagrams: answered | refused | nothing
reach.py echo <address> <port>: answers datagrams"""
import socket
import sys
import time

kind, host, port = sys.argv[1], sys.argv[2], int(sys.argv[3])
family = socket.AF_INET6 if ":" in host else socket.AF_INET
s = socket.socket(family, socket.SOCK_DGRAM if kind == "dns" else socket.SOCK_STREAM)
if kind == "echo":
    s = socket.socket(family, socket.SOCK_DGRAM)
    s.bind((host, port))
    while True:
        s.sendto(*s.recvfrom(500))
if kind == "send":
    s = socket.socket(family, socket.SOCK_DGRAM)
    s.settimeout(0.5)
    s.bind(("", int(sys.argv[4]) if len(sys.argv) > 4 else 0))
    s.connect((host, port))
    out = "nothing"
    for _ in range(3):
        try:
            s.send(b"x")
            s.recv(500)
            out = "answered"
            break
        except ConnectionRefusedError:
            out = "refused"
        except OSError:
            pass
    print(out)
    sys.exit()
if kind == "keep":
    s = socket.socket(family, socket.SOCK_DGRAM)
    s.settimeout(0.1)
    s.connect((host, port))
    end, n, last = time.time() + float(sys.argv[4]), 0, 0
    while time.time() < end:
        try:
            s.send(b"x")
            s.recv(500)
            n, last = n + 1, time.time()
            time.sleep(0.1)
        except OSError:
            time.sleep(0.02)
    print("answers=%d last=%.1f" % (n, last))
    sys.exit()
s.settimeout(2)
try:
    s.connect((host, port))
    if kind == "dns":
        s.send(b"\0\7\1\0\0\1\0\0\0\0\0\0\6whoami\4test\0\0\1\0\1")
        s.recv(500)
    print("open")
except ConnectionRefusedError:
    print("refused")
except ConnectionResetError:
    print("reset")
except OSError as e:
    print("timeout" if isinstance(e, socket.timeout) else e)
