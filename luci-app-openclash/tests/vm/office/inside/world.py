#!/usr/bin/env python3
"""The internet of the made-up office (TXE-13741): in the test container only, no credentials.

On the container's loopback, which the VM reaches through qemu's user network (office/inside/net-up.sh
adds the addresses):
  203.0.113.200      HTTP :80 answers "exit=<peer address>", TCP echo :7007, UDP echo :7008 answers
                     "exit=<peer address> <data>"
  203.0.113.210-212  DNS :53 (UDP, TCP) for the names in NAMES, NXDOMAIN for the rest
  127.0.0.1:10801/2  SOCKS5 test exits exit-A and exit-B, which leave from 203.0.113.201 and .202
  203.0.113.241      the same services as .200. Only engineers ask for it, by address or as
                     eng<slot>.eng.test, so a packet to it on the router's WAN port is a leak (leaks.py)
  203.0.113.194      the engineers' proxy server: SOCKS5 on port 10910 + slot, which leaves from
                     203.0.113.(160 + slot)
A direct connection (past Clash) leaves from 203.0.113.193. The exits connect to 203.0.113.200 and .241
only, and the container has no default route, so nothing leaves it.

WORLD_WORKERS=<n>: so many processes of it, among which the kernel shares the connections out. One is enough for the
probes; under load (router/load.sh) one would be slower than the router, and its delay would be measured.
"""
import os
import socket
import struct
import sys
import threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), "../../inside"))
from exits import pipe, recvn  # noqa: E402

ORIGIN, RESOLVERS = "203.0.113.200", ("203.0.113.210", "203.0.113.211", "203.0.113.212")
CANARY, PROXY, SLOTS = "203.0.113.241", "203.0.113.194", range(1, 32)
NAMES = {"whoami.test": ("203.0.113.200", "2001:db8:ffff::200"), "stream.test": ("203.0.113.200", None)}
NAMES.update(("eng%d.eng.test" % n, (CANARY, None)) for n in SLOTS)


class Echo(BaseHTTPRequestHandler):
    def do_GET(self):
        body = ("exit=%s\n" % self.client_address[0]).encode()
        self.send_response(200)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, *a):
        pass


WORKERS = int(os.environ.get("WORLD_WORKERS", "1"))


def share(s):
    if WORKERS > 1:
        s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEPORT, 1)


class Web(ThreadingHTTPServer):
    # the default queue of 5 loses a connection now and then when many new ones come at once
    request_queue_size = 256

    def server_bind(self):
        share(self.socket)
        super().server_bind()


def listen(addr, port):
    s = socket.socket()
    s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
    share(s)
    s.bind((addr, port))
    s.listen(256)
    return s


def serve(sock, fn, *args):
    while True:
        c, peer = sock.accept()
        c.setsockopt(socket.IPPROTO_TCP, socket.TCP_NODELAY, 1)
        threading.Thread(target=fn, args=(c, peer) if fn is say_exit else (c,) + args, daemon=True).start()


def echo(c):
    try:
        while True:
            d = c.recv(4096)
            if not d:
                break
            c.sendall(d)
    except OSError:
        pass
    finally:
        c.close()


def say_exit(c, peer):
    """the exit, and then it waits for the client to close. Were this side the first to close, as a web
    server is, the connection's ports would stay taken here for a minute, and with 20 new connections a
    second one of them now and then has to try again after a second"""
    try:
        c.sendall(("exit=%s\n" % peer[0]).encode())
        c.recv(1)
    except OSError:
        pass
    finally:
        c.close()


def udp_echo(addr, port):
    u = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    share(u)
    u.bind((addr, port))
    while True:
        d, peer = u.recvfrom(65536)
        u.sendto(("exit=%s " % peer[0]).encode() + d, peer)


def dns_answer(q):
    i, labels = 12, []
    while q[i]:
        labels.append(q[i + 1:i + 1 + q[i]].decode("latin1").lower())
        i += q[i] + 1
    qtype, name = struct.unpack("!H", q[i + 1:i + 3])[0], ".".join(labels)
    question, v = q[12:i + 5], NAMES.get(name)
    data = b""
    if v and qtype == 1:
        data = socket.inet_aton(v[0])
    elif v and qtype == 28 and v[1]:
        data = socket.inet_pton(socket.AF_INET6, v[1])
    rr = b"\xc0\x0c" + struct.pack("!HHIH", qtype, 1, 60, len(data)) + data if data else b""
    return q[:2] + struct.pack("!HHHHH", 0x8580 if v else 0x8583, 1, 1 if rr else 0, 0, 0) + question + rr


def dns_udp(addr):
    u = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    share(u)
    u.bind((addr, 53))
    while True:
        q, peer = u.recvfrom(4096)
        try:
            u.sendto(dns_answer(q), peer)
        except (IndexError, struct.error):
            pass


def dns_tcp(c):
    try:
        while True:
            a = dns_answer(recvn(c, struct.unpack("!H", recvn(c, 2))[0]))
            c.sendall(struct.pack("!H", len(a)) + a)
    except (OSError, IndexError, struct.error):
        c.close()


def socks(c, src):
    try:
        _, nm = recvn(c, 2)
        recvn(c, nm)
        c.sendall(b"\x05\x00")
        _, cmd, _, atyp = recvn(c, 4)
        host = {1: lambda: socket.inet_ntoa(recvn(c, 4)),
                3: lambda: recvn(c, recvn(c, 1)[0]).decode(),
                4: lambda: socket.inet_ntop(socket.AF_INET6, recvn(c, 16))}[atyp]()
        port = struct.unpack("!H", recvn(c, 2))[0]
        host = NAMES.get(host, (host,))[0]
        if cmd == 3:
            return socks_udp(c, src)
        if cmd != 1 or host not in (ORIGIN, CANARY):
            c.sendall(b"\x05\x02\x00\x01" + b"\x00" * 6)
            return c.close()
        u = socket.socket()
        u.setsockopt(socket.IPPROTO_TCP, socket.TCP_NODELAY, 1)
        u.bind((src, 0))
        u.connect((host, port))
        c.sendall(b"\x05\x00\x00\x01" + b"\x00" * 6)
        threading.Thread(target=pipe, args=(c, u), daemon=True).start()
        pipe(u, c)
    except (OSError, KeyError):
        pass
    c.close()


def socks_udp(c, src):
    near = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)   # slirp maps 10.0.2.2 to 127.0.0.1
    near.bind((c.getsockname()[0], 0))
    far = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    far.bind((src, 0))
    c.sendall(b"\x05\x00\x00\x01" + b"\x00" * 4 + struct.pack("!H", near.getsockname()[1]))
    st = {}

    def up():
        while True:
            try:
                d, st["peer"] = near.recvfrom(65536)
            except OSError:
                return
            if len(d) < 10 or d[2]:
                continue
            if d[3] == 1:
                host, i = socket.inet_ntoa(d[4:8]), 8
            elif d[3] == 3:
                host, i = d[5:5 + d[4]].decode(), 5 + d[4]
            else:
                continue
            host = NAMES.get(host, (host,))[0]
            if host in (ORIGIN, CANARY):
                st["head"] = d[:i + 2]
                far.sendto(d[i + 2:], (host, struct.unpack("!H", d[i:i + 2])[0]))

    def down():
        while True:
            try:
                d, _ = far.recvfrom(65536)
                near.sendto(st["head"] + d, st["peer"])
            except OSError:
                return

    for f in (up, down):
        threading.Thread(target=f, daemon=True).start()
    try:
        while c.recv(1024):
            pass
    except OSError:
        pass
    for s in (near, far, c):
        # shutdown wakes the thread blocked in recvfrom; close alone does not
        try:
            s.shutdown(socket.SHUT_RDWR)
        except OSError:
            pass
        s.close()


if __name__ == "__main__":
    for _ in range(WORKERS - 1):
        if os.fork() == 0:
            break
    jobs = [(serve, listen("127.0.0.1", 10801), socks, "203.0.113.201"),
            (serve, listen("127.0.0.1", 10802), socks, "203.0.113.202")]
    for n in SLOTS:
        jobs.append((serve, listen(PROXY, 10910 + n), socks, "203.0.113.%d" % (160 + n)))
    for a in (ORIGIN, CANARY):
        jobs += [(serve, listen(a, 7007), echo), (udp_echo, a, 7008), (serve, listen(a, 7009), say_exit)]
    for a in RESOLVERS:
        jobs += [(dns_udp, a), (serve, listen(a, 53), dns_tcp)]
    for fn, *args in jobs:
        threading.Thread(target=fn, args=args, daemon=True).start()
    threading.Thread(target=Web((CANARY, 80), Echo).serve_forever, daemon=True).start()
    Web((ORIGIN, 80), Echo).serve_forever()
