#!/usr/bin/env python3
"""eng.py: an engineer's device, run inside its network namespace.
  eng.py get <name> [port]         DNS on port 53 of a foreign address, then HTTP; prints the exit
  eng.py stream <stopfile>         a slow TCP stream and a UDP echo through the exit until the file
                                   exists; prints ticks, longest gaps, resets
  eng.py hammer <stopfile> <gw>    everything that must never leave directly, without pause
  eng.py try <proto> <ip> <port>   one attempt: open | refused | timeout
"""
import os
import random
import socket
import struct
import sys
import time


def resolve(name, server="198.51.100.53", timeout=2.0, tries=3):
    server, _, port = os.environ.get("DNS", server).partition(":")
    q = struct.pack(">HHHHHH", random.randrange(65536), 0x100, 1, 0, 0, 0)
    q += b"".join(bytes([len(p)]) + p.encode() for p in name.split(".")) + b"\0\0\1\0\1"
    for _ in range(tries):
        s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
        s.settimeout(timeout)
        try:
            s.sendto(q, (server, int(port or 53)))
            a = s.recv(2048)
            if struct.unpack(">H", a[6:8])[0]:
                return socket.inet_ntoa(a[-4:])
        except OSError:
            pass
        finally:
            s.close()
    return None


def get(name, port):
    ip = resolve(name)
    if not ip:
        return "no-dns"
    try:
        s = socket.create_connection((ip, port), 5)
        s.settimeout(5)
        s.sendall(b"GET /x HTTP/1.0\r\nHost: %s\r\n\r\n" % name.encode())
        d = b""
        while True:
            b = s.recv(4096)
            if not b:
                break
            d += b
        return "dns=%s %s" % (ip, d.decode(errors="replace").split("\r\n\r\n")[-1].strip() or "empty")
    except OSError as e:
        return "dns=%s %s" % (ip, e.strerror or type(e).__name__)


def stream(stop):
    ip = resolve("whoami.test")
    t = socket.create_connection((ip, 8098), 5)
    t.settimeout(0.05)
    u = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    u.settimeout(0.05)
    last = ulast = time.time()
    gap = ugap = 0.0
    ticks = sent = got = 0
    end = "open"
    buf = b""
    nxt = 0
    while not os.path.exists(stop):
        now = time.time()
        try:
            b = t.recv(65536)
            if not b:
                end = "eof"
                break
            buf += b
            ticks += b.count(b"tick")
            gap = max(gap, now - last)
            last = time.time()
        except socket.timeout:
            pass
        except OSError as e:
            end = type(e).__name__
            break
        if now > nxt:
            nxt = now + 0.2
            try:
                u.sendto(b"u%d" % sent, ("192.0.2.97", 8097))
            except OSError:
                pass
            sent += 1
        try:
            u.recv(2048)
            got += 1
            ugap = max(ugap, time.time() - ulast)
            ulast = time.time()
        except OSError:
            pass
    gap = max(gap, time.time() - last)
    print("stream: tcp ticks=%d gap=%.1f end=%s %s; udp sent=%d answered=%d gap=%.1f" % (
        ticks, gap, end, buf.split(b"\n")[0].decode(), sent, got, max(ugap, time.time() - ulast)), flush=True)


def hammer(stop, gw):
    """New flows all the time: TCP SYN, UDP, ICMP, DNS, IPv6, to addresses nobody else uses."""
    raw = socket.socket(socket.AF_INET, socket.SOCK_RAW, socket.IPPROTO_ICMP)
    n = 0
    six = socket.socket(socket.AF_INET6, socket.SOCK_DGRAM)
    while not os.path.exists(stop):
        n += 1
        dst = "198.51.100.%d" % (1 + n % 250)
        try:
            s = socket.socket()
            s.setblocking(False)
            s.connect_ex((dst, 80 if n % 2 else 443))
            s.close()
        except OSError:
            pass
        for port in (443, 4500, 53):
            try:
                s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
                s.sendto(b"x" * 20, (dst, port))
                s.close()
            except OSError:
                pass
        try:
            raw.sendto(struct.pack(">BBHHH", 8, 0, 0xf7ff - (n & 0xff), 0, n & 0xff), (dst, 0))
        except OSError:
            pass
        try:
            six.sendto(b"x", ("2001:db8::1", 443))
        except OSError:
            pass
        time.sleep(0.08)
    print("hammer: %d rounds" % n, flush=True)


def attempt(proto, ip, port):
    s = socket.socket(socket.AF_INET, socket.SOCK_STREAM if proto == "tcp" else socket.SOCK_DGRAM)
    s.settimeout(2)
    try:
        s.connect((ip, port))
        if proto == "udp":
            s.send(b"ping")
            s.recv(100)
        else:
            s.sendall(b"GET /try HTTP/1.0\r\n\r\n")
            d = s.recv(200)
            return "open" if d else "closed-after-connect"
        return "open"
    except ConnectionRefusedError:
        return "refused"
    except ConnectionResetError:
        return "reset"
    except socket.timeout:
        return "timeout"
    except OSError as e:
        return type(e).__name__ + str(e.errno)


if __name__ == "__main__":
    m = sys.argv[1]
    if m == "get":
        print(get(sys.argv[2], int(sys.argv[3]) if len(sys.argv) > 3 else 8099))
    elif m == "stream":
        stream(sys.argv[2])
    elif m == "hammer":
        hammer(sys.argv[2], sys.argv[3] if len(sys.argv) > 3 else None)
    elif m == "try":
        print(attempt(sys.argv[2], sys.argv[3], int(sys.argv[4])))
