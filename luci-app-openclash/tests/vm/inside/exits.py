#!/usr/bin/env python3
"""Test exits for the OpenClash VM test (TXE-12019, TXE-12963): in the test container only, no
credentials. The VM reaches them through qemu's user network at 10.0.2.2.

- echo server on 127.0.0.1:8099: answers "exit=<peer ip>" so a client can see which exit it used
- slow stream on 127.0.0.1:8098: "tick <n> exit=<peer ip>" every 0.5 s for 3 hours (continuity test)
- UDP echo on 127.0.0.1:8097: answers "exit=<peer ip> <data>" (SOCKS5 UDP ASSOCIATE, continuity test)
- SOCKS5 "exit-A" on 127.0.0.1:10801, connects out from 127.0.0.2
- SOCKS5 "exit-B" on 127.0.0.1:10802, connects out from 127.0.0.3
- SOCKS5 exits 127.0.0.1:(10900+N), N = 10..41, connect out from 127.0.1.N (an exit per instance)
The names whoami.test and 192.0.2.97 (TEST-NET, for UDP: mihomo resolves a name itself before it
sends UDP through SOCKS5) map to 127.0.0.1 inside the SOCKS servers; anything else is refused,
so nothing leaves the container.
"""
import socket
import struct
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer


class Echo(BaseHTTPRequestHandler):
    def do_GET(self):
        body = ("exit=%s path=%s\n" % (self.client_address[0], self.path)).encode()
        self.send_response(200)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, *a):
        pass


def pipe(a, b):
    try:
        while True:
            d = a.recv(65536)
            if not d:
                break
            b.sendall(d)
    except OSError:
        pass
    finally:
        for s in (a, b):
            try:
                s.shutdown(socket.SHUT_RDWR)
            except OSError:
                pass


def recvn(c, n):
    buf = b""
    while len(buf) < n:
        d = c.recv(n - len(buf))
        if not d:
            raise OSError("eof")
        buf += d
    return buf


def handle(c, src):
    try:
        ver, nm = recvn(c, 2)
        recvn(c, nm)
        c.sendall(b"\x05\x00")
        ver, cmd, _, atyp = recvn(c, 4)
        if atyp == 1:
            host = socket.inet_ntoa(recvn(c, 4))
        elif atyp == 3:
            host = recvn(c, recvn(c, 1)[0]).decode()
        else:
            host = socket.inet_ntop(socket.AF_INET6, recvn(c, 16))
        port = struct.unpack("!H", recvn(c, 2))[0]
        if host == "whoami.test":
            host = "127.0.0.1"
        if cmd == 3:
            udp_assoc(c, src)
            return
        if cmd != 1 or host != "127.0.0.1" or port not in (8098, 8099):
            c.sendall(b"\x05\x02\x00\x01" + b"\x00" * 6)
            c.close()
            return
        u = socket.socket()
        u.bind((src, 0))
        u.connect((host, port))
        c.sendall(b"\x05\x00\x00\x01" + socket.inet_aton("0.0.0.0") + b"\x00\x00")
        threading.Thread(target=pipe, args=(c, u), daemon=True).start()
        pipe(u, c)
    except OSError:
        c.close()


def udp_assoc(c, src):
    # client side reachable through slirp at 10.0.2.2:<port> = host 127.0.0.1:<port>
    cs = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    cs.bind(("127.0.0.1", 0))
    out = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    out.bind((src, 0))
    c.sendall(b"\x05\x00\x00\x01" + socket.inet_aton("0.0.0.0") + struct.pack("!H", cs.getsockname()[1]))
    state = {"peer": None, "hdr": b""}

    def up():
        while True:
            try:
                d, peer = cs.recvfrom(65536)
            except OSError:
                return
            if len(d) < 4 or d[2] != 0:
                continue
            atyp = d[3]
            if atyp == 1:
                host, i = socket.inet_ntoa(d[4:8]), 8
            elif atyp == 3:
                ln = d[4]
                host, i = d[5:5 + ln].decode(), 5 + ln
            else:
                continue
            port = struct.unpack("!H", d[i:i + 2])[0]
            if host in ("whoami.test", "192.0.2.97"):
                host = "127.0.0.1"
            if host != "127.0.0.1" or port != 8097:
                continue
            state["peer"], state["hdr"] = peer, d[:i + 2]
            out.sendto(d[i + 2:], ("127.0.0.1", 8097))

    def down():
        while True:
            try:
                d, _ = out.recvfrom(65536)
            except OSError:
                return
            if state["peer"]:
                cs.sendto(state["hdr"] + d, state["peer"])

    threading.Thread(target=up, daemon=True).start()
    threading.Thread(target=down, daemon=True).start()
    try:
        while c.recv(1024):
            pass
    except OSError:
        pass
    for s_ in (cs, out, c):
        try:
            s_.close()
        except OSError:
            pass


def slow(port):
    s = socket.socket()
    s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
    s.bind(("127.0.0.1", port))
    s.listen(64)

    def serve(c, peer):
        try:
            for n in range(21600):
                c.sendall(("tick %d exit=%s\n" % (n, peer[0])).encode())
                time.sleep(0.5)
        except OSError:
            pass
        finally:
            c.close()

    while True:
        c, peer = s.accept()
        threading.Thread(target=serve, args=(c, peer), daemon=True).start()


def udp_echo(port):
    u = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    u.bind(("127.0.0.1", port))
    while True:
        d, peer = u.recvfrom(65536)
        u.sendto(("exit=%s " % peer[0]).encode() + d, peer)


def socks(port, src):
    s = socket.socket()
    s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
    s.bind(("127.0.0.1", port))
    s.listen(64)
    while True:
        c, _ = s.accept()
        threading.Thread(target=handle, args=(c, src), daemon=True).start()


if __name__ == "__main__":
    threading.Thread(target=socks, args=(10801, "127.0.0.2"), daemon=True).start()
    threading.Thread(target=socks, args=(10802, "127.0.0.3"), daemon=True).start()
    for n in range(10, 42):
        threading.Thread(target=socks, args=(10900 + n, "127.0.1.%d" % n), daemon=True).start()
    threading.Thread(target=slow, args=(8098,), daemon=True).start()
    threading.Thread(target=udp_echo, args=(8097,), daemon=True).start()
    ThreadingHTTPServer(("127.0.0.1", 8099), Echo).serve_forever()

