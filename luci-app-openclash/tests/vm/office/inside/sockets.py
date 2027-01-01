#!/usr/bin/env python3
"""sockets.py <snapshot dir> [seconds]: which UDP sockets of a snapshot are services? (TXE-13741)

A query under way (a DNS forward, a connection through Clash) has an unconnected UDP socket on a port
of the kernel's own range, and looks like a service that listens there, of the same process too. They
differ in what they do: a query's socket goes away by itself (Clash keeps one for 60 s after the last
packet), a service's stays. This watches every such port of <dir>/router.txt until it
is free or the time is up (default 100 s), and writes one line for each port to <dir>/sockets: "<port>
passing" or "<port> stays". When the router cannot be asked it writes nothing, and compare.py
takes the sockets as unread.
"""
import os
import re
import subprocess
import sys
import time


def taken(ports):
    """the ports of the unconnected UDP sockets in /proc/net/udp and udp6"""
    out = set()
    for l in ports.split("\n"):
        f = l.split()
        if len(f) > 9 and re.match(r"\d+:$", f[0]) and f[2].endswith(":0000"):
            out.add(str(int(f[1].rsplit(":", 1)[1], 16)))
    return out


def query_ports(listen, ports):
    """the listed UDP ports that the kernel may have handed out"""
    lo, hi = (int(x) for x in ports.split("\n")[0].split())
    out = set()
    for l in listen.split("\n"):
        f = l.split()
        if f and f[0].startswith("udp") and len(f) > 3:
            port = f[3].rsplit(":", 1)[1]
            if port.isdigit() and lo <= int(port) <= hi:
                out.add(port)
    return out


def watch(listen, ports, ask, seconds, pause=3, clock=time.monotonic):
    """-> {port: "passing" or "stays"}; ask() returns what `ports` is now"""
    left = query_ports(listen, ports)
    out, end = {p: "passing" for p in left}, clock() + seconds
    left &= taken(ports)
    while left:
        if clock() >= end:
            return dict(out, **{p: "stays" for p in left})
        time.sleep(pause)
        left &= taken(ask())
    return out


def main(d, seconds):
    from compare import section, sections
    with open(os.path.join(d, "router.txt"), errors="replace") as f:
        secs = sections(f.read())

    def ask():
        for _ in range(5):
            p = subprocess.run([os.path.join(os.path.dirname(os.path.abspath(__file__)), "../../inside/vmssh"),
                                "cat /proc/net/udp /proc/net/udp6 && echo read"], capture_output=True, text=True)
            if p.returncode == 0 and p.stdout.endswith("read\n"):
                return p.stdout
            time.sleep(1)
        raise OSError("the router does not answer")

    got = watch(section(secs, "listen"), section(secs, "ports"), ask, seconds)
    with open(os.path.join(d, "sockets"), "w") as f:
        f.writelines("%s %s\n" % x for x in sorted(got.items()))


if __name__ == "__main__":
    main(sys.argv[1], float(sys.argv[2]) if len(sys.argv) > 2 else 100)
