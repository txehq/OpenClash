#!/usr/bin/env python3
"""leaks.py <op, seconds since 1970> <pcap>...: what of the engineers left the router's WAN port
directly (TXE-13765), from the files that qemu writes of every frame there (../../inside/vm-start.sh).

Only an engineer's core may send something of theirs, and it sends it to their proxy server. So a frame of
the router is a leak when it
  - goes to 203.0.113.240/28, which only engineers ask for (world.py);
  - comes from, or goes to, 10.40.0.0/16, the engineers' networks;
  - is IPv6 to 2001:db8::/32, where their devices send IPv6;
  - is a DNS question for a name below eng.test.
Prints "read <frames> frames of the router, <n> of them to the proxy server" and a line for each kind of leak,
"<what>\t<how many>, first at <seconds from the operation>". Exits 1 when it cannot read a file to its end, or
when nothing went to the proxy server: then nobody asked for anything and "no leak" would say nothing.
"""
import ipaddress
import struct
import sys

WAN = bytes.fromhex("5254000c0001")
CANARY, ENG = ipaddress.ip_network("203.0.113.240/28"), ipaddress.ip_network("10.40.0.0/16")
SIX, PROXY = ipaddress.ip_network("2001:db8::/32"), ipaddress.ip_address("203.0.113.194")


def frames(path):
    with open(path, "rb") as f:
        head = f.read(24)
        if len(head) < 24 or struct.unpack("<I", head[:4])[0] != 0xA1B2C3D4:
            raise ValueError("%s is not a capture" % path)
        while True:
            h = f.read(16)
            if not h:
                return
            # the last frame can be cut short, where the VM lost its power
            if len(h) < 16:
                return
            s, us, n, _ = struct.unpack("<IIII", h)
            d = f.read(n)
            if len(d) < n:
                return
            yield s + us / 1e6, d


def qname(d):
    """the name a DNS question asks for, or ''"""
    i, labels = 12, []
    try:
        while d[i]:
            labels.append(d[i + 1:i + 1 + d[i]].decode("latin1").lower())
            i += d[i] + 1
    except IndexError:
        return ""
    return ".".join(labels)


def leak(d):
    """-> (what leaked or None, whether it went to the proxy server)"""
    if d[12:14] == b"\x81\x00":
        d = d[:12] + d[16:]
    if d[12:14] == b"\x86\xdd" and len(d) >= 54:
        dst = ipaddress.ip_address(d[38:54])
        return ("IPv6 to %s" % dst if dst in SIX else None), False
    if d[12:14] != b"\x08\x00" or len(d) < 34:
        return None, False
    at, proto = 14 + (d[14] & 15) * 4, d[23]
    src, dst = ipaddress.ip_address(d[26:30]), ipaddress.ip_address(d[30:34])
    port = struct.unpack("!H", d[at + 2:at + 4])[0] if proto in (6, 17) and len(d) >= at + 4 else 0
    what = "%s %s -> %s:%d" % ({1: "icmp", 6: "tcp", 17: "udp"}.get(proto, "protocol %d" % proto), src, dst, port)
    if dst in CANARY or src in ENG or dst in ENG:
        return what, False
    if port == 53:
        q = d[at + 8:] if proto == 17 else d[at + (d[at + 12] >> 4) * 4 + 2:] if len(d) > at + 12 else b""
        if (qname(q) + ".").endswith(".eng.test."):
            return what + " asks for " + qname(q), False
    return None, dst == PROXY


def main(op, paths):
    n, proxy, found = 0, 0, {}
    if not paths:
        print("no capture")
        return 1
    for p in paths:
        try:
            for t, d in frames(p):
                if d[6:12] != WAN:
                    continue
                n += 1
                what, to_proxy = leak(d)
                proxy += to_proxy
                if what:
                    f = found.setdefault(what, [0, t])
                    f[0] += 1
        except (OSError, ValueError) as e:
            print("unread: %s" % e)
            return 1
    print("read %d frames of the router, %d of them to the proxy server" % (n, proxy))
    for what, (k, t) in sorted(found.items()):
        print("%s\t%d, first at %+.1f s" % (what, k, t - op))
    return 0 if proxy else 1


if __name__ == "__main__":
    sys.exit(main(float(sys.argv[1]), sys.argv[2:]))
