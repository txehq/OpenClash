#!/usr/bin/env python3
"""reach.py tcp|dns <address, IPv6 too> <port>: one attempt: open | refused | reset | timeout"""
import socket
import sys

kind, host, port = sys.argv[1], sys.argv[2], int(sys.argv[3])
family = socket.AF_INET6 if ":" in host else socket.AF_INET
s = socket.socket(family, socket.SOCK_DGRAM if kind == "dns" else socket.SOCK_STREAM)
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
