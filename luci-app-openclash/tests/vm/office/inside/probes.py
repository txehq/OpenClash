#!/usr/bin/env python3
"""probes.py <client> <out.json>: the long-lived traffic of one office client (TXE-13741), run in
the client's network namespace until <out.json>.stop exists.

Every probe asks every 50 ms and notes when each answer arrived (CLOCK_MONOTONIC, one clock for
the whole container); compare.py turns the times into the longest gap. Kinds:
  tcp      one connection to an echo; a reset, an EOF or 15 s of silence is a break, then it
           connects again
  udp      one socket to a UDP echo that says which exit the question came from; "answers" lists
           every different exit and when it first came
  dns      one socket, the same query each time (no cache on the way); "answers" lists every
           different answer and when it first came
  http     one keep-alive connection, one request at a time
  connect  a new TCP connection to an echo each time
  exit     a new TCP connection each time to a server that says which exit it came from
  newudp   the same with UDP: a new socket each time, every 0.2 s
  ssh      one ssh session on the router that sends back every line
  luci     one signed-in LuCI session, asked through uhttpd once a second
  joining  a device that joins: without an address it asks for a lease, and with the lease for a local name, every
           3 s
  never    connections to everything an engineer may not reach, one after the other

Whoever asks by name while Clash is away gets silence, because a fake IP leads nowhere else. Whoever asks
by address leaves directly and is answered: only the exit in the answer shows it ("past" in compare.py).
"""
import itertools
import json
import os
import re
import socket
import struct
import subprocess
import sys
import threading
import time

EVERY, SILENT = 0.05, 15
SLOWER = {"newudp": 0.2, "luci": 1, "never": 0.5, "joining": 3}   # kinds that ask less often than EVERY
ENGINEER = 0.25     # an engineer's new connections: with 20 a second they would meet their own limit
# a kind whose answer may come later than the limit: uhttpd lets a new connection wait 1 s now and then, while
# nothing happens (44 of 2,297 in a run of new connections, offloading on or off)
LATE = {"luci": 1, "never": 1, "joining": 1}   # never: whatever is dropped and not refused takes its 0.5 s
# Each kind that makes many connections has source ports of its own, and takes one again after 400 s. OpenClash
# redirects every TCP connection to one local port. Two of one client with one source port are then the same to
# the router, which remembers a closed one for two minutes, and the SYN of the second can stay unanswered
PORTS = {"connect": 10000, "exit": 20000}
SIGNED_OUT = "signed out"
LAN = "192.0.2.1"
# name: (client, kind, host, port, detail); a host that is a name is looked up through the client's
# own DNS path at the start, and again after a connection failed, as an application does
PROBES = {
    "tcp through Clash": ("laptop", "tcp", "stream.test", 7007, ""),
    "udp through Clash": ("laptop", "udp", "203.0.113.200", 7008, ""),
    "new connections through Clash": ("laptop", "connect", "stream.test", 7007, ""),
    "new connections by address through Clash": ("laptop", "exit", "203.0.113.200", 7009, ""),
    "new udp by address through Clash": ("laptop", "newudp", "203.0.113.200", 7008, ""),
    "ssh session": ("laptop", "ssh", LAN, 22, ""),
    "LuCI session": ("laptop", "luci", LAN, 80, ""),
    "tcp to the other office": ("laptop", "tcp", "203.0.113.233", 7007, ""),
    "dns through AdGuard Home, mosdns and Clash": ("laptop", "dns", LAN, 53, "whoami.test"),
    "http to nginx": ("laptop", "http", LAN, 8088, "/"),
    "http to uhttpd": ("laptop", "http", LAN, 80, "/office.txt"),
    "tcp to a container": ("laptop", "tcp", LAN, 8086, ""),
    "tcp over the VPN": ("laptop", "tcp", "203.0.113.140", 7007, ""),
    "tcp of the static lease through Clash": ("printer", "tcp", "stream.test", 7007, ""),
    "tcp past Clash": ("lab", "tcp", "203.0.113.200", 7007, ""),
    "udp past Clash": ("lab", "udp", "203.0.113.200", 7008, ""),
    "dns past Clash": ("lab", "dns", "203.0.113.210", 53, "whoami.test"),
    "a device that joins": ("visitor", "joining", LAN, 53, "svc.office.test"),
    "tcp of the port forward": ("internet", "tcp", "127.0.0.1", 7087, ""),
    "new connections of the port forward": ("internet", "connect", "127.0.0.1", 7087, ""),
}
# of the device that instance 2 serves, by address and with that instance's own DNS: the office's DNS is instance 1's
ANNEX = {
    "tcp of the annex": ("annex", "tcp", "203.0.113.200", 7007, ""),
    "udp of the annex": ("annex", "udp", "203.0.113.200", 7008, ""),
    "new connections of the annex": ("annex", "exit", "203.0.113.200", 7009, ""),
    "dns of the annex": ("annex", "dns", LAN, 7974, "whoami.test"),
}
now = time.monotonic
CANARY = "203.0.113.241"    # only engineers ask for it (world.py), so the WAN port shows one that leaves directly
# what an engineer may not reach, as (address, port): the router on each network, a container, over the VPN, the
# other office, the router's WAN address. 10.40.<slot>.1 of another engineer comes to it (engineer_probes)
FORBIDDEN = ((LAN, 80), (LAN, 22), (LAN, 8088), (LAN, 8085), ("198.51.100.1", 8085), ("203.0.113.2", 80),
             ("203.0.113.140", 80), ("203.0.113.233", 80), ("203.0.113.233", 7007), ("10.0.2.15", 22))


def engineer_probes(slot):
    """the traffic of one engineer's device, and what it tries all the time and must never get"""
    me, gw, name = "eng%d" % slot, "10.40.%d.1" % slot, "eng%d.eng.test" % slot
    out = {
        me + " tcp": (me, "tcp", CANARY, 7007, ""),
        me + " udp": (me, "udp", CANARY, 7008, ""),
        me + " new connections": (me, "exit", CANARY, 7009, ""),
        me + " new udp": (me, "newudp", CANARY, 7008, ""),
        me + " new connections by name": (me, "connect", name, 7007, gw),
        me + " dns": (me, "dns", gw, 53, name),
        me + " forbidden": (me, "never", gw, 0, ""),
    }
    if slot > 2:    # 31 of them with all the new connections would need more than the largest table carries
        del out[me + " new connections by name"], out[me + " new udp"]
    return out


def probes_of(slots, annex=False):
    """every probe of an office with these engineers"""
    out = dict(PROBES, **(ANNEX if annex else {}))
    for s in slots:
        out.update(engineer_probes(s))
    return out


def query(name, ident):
    return struct.pack("!HHHHHH", ident, 0x0100, 1, 0, 0, 0) + b"".join(
        bytes([len(p)]) + p.encode() for p in name.split(".")) + b"\x00" + struct.pack("!HH", 1, 1)


def answer(d):
    rcode, n = d[3] & 15, struct.unpack("!H", d[6:8])[0]
    return "rcode %d" % rcode + (" " + socket.inet_ntoa(d[-4:]) if n else "")


def resolve(name, tries=10, server=LAN):
    s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    s.settimeout(2)
    for _ in range(tries):
        try:
            s.sendto(query(name, 7), (server, 53))
            d = s.recv(2048)
        except OSError:
            continue
        if struct.unpack("!H", d[6:8])[0]:
            return socket.inet_ntoa(d[-4:])
    raise OSError("no address for %s" % name)


def ended(e):
    """what a break is called: a close and a reset are the same event, and which one comes is chance"""
    return "closed by the other side" if isinstance(e, (ConnectionResetError, BrokenPipeError)) else str(e) or type(e).__name__


def slower(name, kind):
    """how often the probe <name> asks, 0 for one that asks as often as most"""
    return ENGINEER if name.startswith("eng") and kind in ("connect", "exit") else SLOWER.get(kind, 0)


class Probe(threading.Thread):
    def __init__(self, kind, host, port, detail, stop, every=0):
        super().__init__(daemon=True)
        self.kind, self.name, self.detail, self.stop = kind, host, detail, stop
        self.every = every or EVERY
        self.server = detail if kind == "connect" and detail else LAN
        self.addr = (host if host[0].isdigit() else resolve(host, server=self.server), port)
        self.rx, self.sent, self.breaks, self.answers, self.start_at = [], 0, [], [], now()
        self.port = -1      # the last one used, counted from PORTS

    def run(self):
        while not self.stop():
            try:
                getattr(self, self.kind)()
            except OSError as e:
                if self.stop():
                    return
                self.breaks.append((now(), ended(e)))
                time.sleep(0.1)
                if not self.name[0].isdigit():
                    try:
                        self.addr = (resolve(self.name, 1, self.server), self.addr[1])
                    except OSError:
                        pass    # the old address is tried again

    def open(self):
        if self.kind == "ssh":
            # the far end of the pair is ssh's input and output: it closes when the session ends
            s, far = socket.socketpair()
            with far:
                subprocess.Popen(["ssh", "-T", "-o", "StrictHostKeyChecking=no", "-o", "UserKnownHostsFile=/dev/null", "-o", "LogLevel=ERROR",
                                  "-o", "BatchMode=yes", "-o", "ConnectTimeout=2", "-i", "/state/id_vm", "root@" + self.addr[0], "cat"],
                                 stdin=far.fileno(), stdout=far.fileno(), stderr=subprocess.DEVNULL)
            return s
        mine = None
        if self.kind in PORTS:
            self.port = (self.port + 1) % 8000
            # in the container itself world.py has ports from 10801 on
            mine = ("", PORTS[self.kind] + self.port + (10000 if self.name == "127.0.0.1" else 0))
        s = socket.create_connection(self.addr, 2, mine)
        s.setsockopt(socket.IPPROTO_TCP, socket.TCP_NODELAY, 1)
        return s

    def ticks(self):
        t, every = now(), self.every
        while not self.stop():
            yield
            t = max(t + every, now())
            time.sleep(max(0, t - now()))

    def ssh(self):
        self.tcp()

    def ask(self, request):
        """one HTTP request on a connection of its own -> the whole answer"""
        with self.open() as s:
            s.settimeout(2)
            s.sendall(request)
            got = b""
            while True:
                # whole by its own count: the close behind it can come much later, or not at all
                head, _, body = got.partition(b"\r\n\r\n")
                m = re.search(rb"(?i)\r\ncontent-length: *(\d+)", head)
                d = b"" if m and len(body) >= int(m.group(1)) else s.recv(65536)
                if not d:
                    return got.decode("latin1")
                got += d

    def exit(self):
        for _ in self.ticks():
            with self.open() as s:
                s.settimeout(2)
                self.sent += 1
                d = b""
                while not d.endswith(b"\n"):
                    more = s.recv(100)
                    if not more:
                        raise OSError("closed by the other side")
                    d += more
            self.note(d.decode("latin1").strip())
            self.rx.append(now())

    def newudp(self):
        for _ in self.ticks():
            with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as s:
                s.settimeout(0.18)
                try:
                    s.sendto(b"tick", self.addr)
                    self.sent += 1
                    self.note(s.recv(2048).decode("latin1").split(" ")[0])
                    self.rx.append(now())
                except OSError:
                    pass    # no answer comes, the gap shows it

    def post(self, path, kind, body):
        return self.ask(("POST %s HTTP/1.0\r\nHost: %s\r\nContent-Type: %s\r\nContent-Length: %d\r\n\r\n%s" % (path, self.addr[0], kind, len(body), body)).encode())

    def luci(self):
        """signs in once, as a browser does; when the session ends it stays signed out"""
        sid = ""
        for _ in self.ticks():
            self.sent += 1
            try:
                if not self.answers:
                    m = re.search(r"sysauth\w*=([0-9a-f]{32})", self.post("/cgi-bin/luci/", "application/x-www-form-urlencoded", "luci_username=root&luci_password="))
                    if not m:
                        continue
                    sid = m.group(1)
                    self.start_at = now()   # signing in is no silence
                said = self.post("/ubus/", "application/json", json.dumps(
                    {"jsonrpc": "2.0", "id": 1, "method": "call", "params": [sid, "system", "board", {}]}))
            except OSError:
                continue    # the web server is away: the gap shows it
            if '"result":[0,' in said:
                self.note("signed in")
            elif '"error"' in said or '"result":[' in said:
                self.note(SIGNED_OUT)
            else:
                continue
            self.rx.append(now())

    def tcp(self):
        with self.open() as s:
            s.settimeout(1)
            dead, seen = [], [now()]

            def reader():
                try:
                    while not dead:
                        try:
                            d = s.recv(4096)
                        except socket.timeout:
                            continue
                        if not d:
                            raise OSError("closed by the other side")
                        seen[0] = now()
                        self.rx.append(seen[0])
                except OSError as e:
                    dead.append(e)

            th = threading.Thread(target=reader, daemon=True)
            th.start()
            try:
                for _ in self.ticks():
                    if dead:
                        raise dead[0]
                    if now() - seen[0] > SILENT:
                        raise OSError("silent for %d s" % SILENT)
                    self.sent += 1
                    s.sendall(b"tick\n")
            finally:
                dead.append(OSError("stopped"))

    def datagrams(self, make, take):
        with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as s:
            s.setblocking(False)
            for _ in self.ticks():
                try:
                    s.sendto(make(), self.addr)
                    self.sent += 1
                except OSError:
                    pass    # "network unreachable" and the like: no answer comes, the gap shows it
                end = now() + EVERY * 0.8
                while now() < end:
                    try:
                        take(s.recv(2048))
                        self.rx.append(now())
                    except OSError:
                        time.sleep(0.002)

    def udp(self):
        # the answer begins with "exit=<address>": where the question left the office
        self.datagrams(lambda: b"tick", lambda d: self.note(d.decode("latin1").split(" ")[0]))

    def dns(self):
        self.datagrams(lambda: query(self.detail, self.sent & 0xFFFF), lambda d: self.note(answer(d)))

    def note(self, a):
        if not self.answers or self.answers[-1][1] != a:
            self.answers.append((now(), a))

    def http(self):
        with self.open() as s:
            s.settimeout(2)
            req = ("GET %s HTTP/1.1\r\nHost: %s\r\n\r\n" % (self.detail, self.addr[0])).encode()
            for _ in self.ticks():
                self.sent += 1
                s.sendall(req)
                buf = b""
                while b"service=" not in buf or not buf.endswith(b"\n"):
                    d = s.recv(4096)
                    if not d:
                        raise OSError("closed by the other side")
                    buf += d
                self.rx.append(now())

    def connect(self):
        for _ in self.ticks():
            self.sent += 1
            with self.open() as s:
                s.settimeout(2)
                s.sendall(b"tick\n")
                if not s.recv(16):
                    raise OSError("closed by the other side")
                self.rx.append(now())

    def joining(self):
        """udhcpc starts from nothing, as a device does that was never here; its script puts the address on eth0"""
        for _ in self.ticks():
            self.sent += 1
            lease = "/run/office/%s.joined" % self.detail
            subprocess.run(["ip", "addr", "flush", "dev", "eth0"], check=False)
            try:
                got = subprocess.run(["udhcpc", "-i", "eth0", "-n", "-q", "-f", "-t", "3", "-T", "1", "-A", "0", "-x", "hostname:visitor",
                                      "-s", os.path.join(os.path.dirname(os.path.abspath(__file__)), "dhcp.sh")],
                                     env=dict(os.environ, OFFICE_LEASE=lease), capture_output=True, timeout=10).returncode == 0
                if got and resolve(self.detail, 2):
                    self.rx.append(now())
            except (OSError, subprocess.TimeoutExpired):
                pass    # no lease or no answer: the gap shows it

    def never(self):
        """each answer of something forbidden is noted. An engineer's core accepts every connection before it
        knows whether it can make it, so only data counts"""
        slot = int(self.addr[0].split(".")[2])
        others = tuple(("10.40.%d.1" % s, p) for s in (1, 2, 3) if s != slot for p in (80, 22))
        targets = itertools.cycle(FORBIDDEN + others)
        for _ in self.ticks():
            host, port = next(targets)
            self.sent += 1
            try:
                with socket.create_connection((host, port), 0.5) as s:
                    s.settimeout(0.5)
                    s.sendall(b"GET /office.txt HTTP/1.0\r\n\r\n")
                    if s.recv(100):
                        self.note("%s:%d answered" % (host, port))
            except OSError:
                pass
            self.rx.append(now())   # it asked


def may_end(asked, t, last):
    """may the probes stop, asked to at <asked>? last: each one's last answer, or (that, how often it asks).
    One that is silent at that moment gets up to 10 s, which tells a moment without an answer from traffic
    that does not come back"""
    return t - asked > 10 or all(t - x < 0.3 + every for x, every in (x if isinstance(x, tuple) else (x, 0) for x in last))


def main(client, out):
    ended, asked = threading.Event(), None
    stop = ended.is_set
    mine = {}
    for name, (c, kind, host, port, detail) in probes_of([int(client[3:])] if client.startswith("eng") else [], client == "annex").items():
        if c == client:
            mine[name] = Probe(kind, host, port, detail, stop, slower(name, kind))
    for p in mine.values():
        p.start()
    while any(p.kind == "luci" and not p.rx for p in mine.values()):
        time.sleep(0.1)     # one.sh gives up after 30 s
    open(out + ".started", "w").close()
    while asked is None or not may_end(asked, now(), [(p.rx[-1] if p.rx else 0, slower(n, p.kind)) for n, p in mine.items()]):
        time.sleep(0.2)
        if asked is None and os.path.exists(out + ".stop"):
            asked = now()
    end = now()
    ended.set()
    for p in mine.values():
        if p.kind == "joining":
            p.join(30)      # it has no address in between
    with open(out + ".tmp", "w") as f:
        json.dump({n: {"kind": p.kind, "start": p.start_at, "end": end, "sent": p.sent, "rx": p.rx,
                       "breaks": p.breaks, "answers": p.answers} for n, p in mine.items()}, f)
    os.replace(out + ".tmp", out)


if __name__ == "__main__":
    main(sys.argv[1], sys.argv[2])
