#!/usr/bin/env python3
"""clients.py <out.json>: what the office's clients see (TXE-13741): leases, router
advertisements, DNS answers, exits, the bypass, internal services. Run in the test container.

Each check is {category: {item: outcome}}. An outcome can be a failure the client sees ("no
connection", "no answer"): that is a fact about the network and is compared. A check whose tool
could not run is put in "unread", which compare.py fails.
"""
import concurrent.futures
import json
import os
import re
import subprocess
import sys

HERE = os.path.dirname(os.path.abspath(__file__))
LAN, LAN6, DOCKER, VPN, OTHER = "192.0.2.1", "2001:db8:10::1", "203.0.113.2", "203.0.113.140", "203.0.113.233"
ORIGIN, RESOLVER, CANARY = "203.0.113.200", "203.0.113.210", "203.0.113.241"


class Unread(Exception):
    pass


def run(cmd, timeout=40):
    try:
        p = subprocess.run(cmd, capture_output=True, text=True, timeout=timeout)
    except (OSError, subprocess.TimeoutExpired) as e:
        raise Unread("%s: %s" % (cmd[0], e))
    return p.returncode, p.stdout, p.stderr


def ns(client, *cmd):
    return run(["ip", "netns", "exec", client] + list(cmd))


def vm(cmd):
    rc, out, err = run([os.path.join(HERE, "../../inside/vmssh"), cmd])
    if rc == 255:
        raise Unread("ssh to the router: %s" % err.strip())
    return rc, out, err


def lease(client):
    rc, out, err = run([os.path.join(HERE, "dhcp.sh"), client], 60)
    if rc not in (0, 1):
        raise Unread("dhcp.sh rc=%s %s" % (rc, err.strip()))
    return out.strip() or "no lease"


def ra(client):
    rc, out, err = ns(client, "rdisc6", "-1", "-r", "4", "-w", "2000", "eth0")
    if rc not in (0, 2):
        raise Unread("rdisc6 rc=%s %s" % (rc, err.strip()))
    if rc == 2:
        return "no advertisement"
    # the hop-by-hop text without its own progress lines and the lifetimes that count down
    keep = [" ".join(l.split()) for l in out.splitlines() if ":" in l or l.startswith(" from")]
    keep = [l for l in keep if not re.match(r"(Soliciting|Valid time|Pref\. time|DNS servers? lifetime)", l)]
    return "; ".join(keep)


def dns(client, server, name, qtype="A", tcp=False, port=53):
    rc, out, err = ns(client, "dig", "@" + server, "-p", str(port), "+time=3", "+tries=2", "+noall", "+answer", "+comments",
                      "+tcp" if tcp else "+notcp", name, qtype)
    if rc == 9:
        return "no answer"
    if rc:
        raise Unread("dig rc=%s %s" % (rc, err.strip()))
    st = re.search(r"status: (\w+)", out)
    if not st:
        raise Unread("dig printed no status: %r" % out[:200])
    recs = sorted(" ".join(l.split()[3:]) for l in out.splitlines() if l and not l.startswith(";"))
    return st.group(1) + (" " + ", ".join(recs) if recs else "")


CURL = {6: "no address", 7: "no connection", 28: "no connection", 52: "empty answer", 56: "connection broke"}


def curl_result(rc, out, err):
    # refused, rejected and timed out are one outcome, "no connection": which of them a client
    # sees depends on timing
    if rc in CURL:
        return CURL[rc]
    if rc:
        raise Unread("curl rc=%s %s" % (rc, err.strip()))
    body, code = out.rsplit("\n", 1)
    return "%s %s" % (code, body.strip().splitlines()[0][:80] if body.strip() else "")


def http(client, url, *opts):
    return curl_result(*ns(client, "curl", "-sS", "-m", "8", "-w", "\n%{http_code}", *opts, url))


def status(client, url):
    return http(client, url, "-o", "/dev/null").strip()


def by_name(client, server, name="whoami.test"):
    """resolve as the client does, then fetch: the exit a client's browser gets"""
    a = dns(client, server, name)
    ip = a.split()[-1]
    if not re.match(r"[\d.]+$", ip):
        return "no address (%s)" % a
    return http(client, "http://%s/" % name, "--resolve", "%s:80:%s" % (name, ip))


def udp_exit(client, to=ORIGIN):
    code = ("import socket\ns=socket.socket(socket.AF_INET,socket.SOCK_DGRAM)\ns.settimeout(2)\n"
            "for i in range(3):\n  s.sendto(b'x',('%s',7008))\n  try:\n    print(s.recv(99).decode()); break\n"
            "  except OSError: pass\nelse: print('no answer')") % to
    rc, out, err = ns(client, "python3", "-c", code)
    if rc:
        raise Unread("udp probe: %s" % err.strip()[-200:])
    return out.strip()


def banner(client, addr, port):
    code = ("import socket\ntry:\n  s=socket.create_connection(('%s',%d),4); s.settimeout(4); print(s.recv(40).decode('latin1').split('\\r')[0].strip())\n"
            "except OSError: print('no connection')") % (addr, port)
    rc, out, err = ns(client, "python3", "-c", code)
    if rc:
        raise Unread("tcp probe: %s" % err.strip()[-200:])
    return out.strip()


def forwarded():
    """from the test internet, through the router's WAN port, to the printer, which sends back what it gets"""
    rc, out, err = run(["bash", "-c", "exec 3<>/dev/tcp/127.0.0.1/7087 && echo the printer >&3 && timeout 4 head -n 1 <&3"])
    return out.strip() or "no connection"


def tagged():
    """a device at an ordinary port of the switch, with the first engineer's VLAN on its frames"""
    rc, out, err = ns("laptop", "udhcpc", "-i", "tag401", "-n", "-q", "-f", "-t", "3", "-T", "1", "-A", "0", "-s", "/bin/true")
    if rc not in (0, 1):
        raise Unread("udhcpc rc=%s %s" % (rc, err.strip()))
    return "no lease" if rc else "a lease"


def vm_http(where, url):
    rc, out, err = vm("%scurl -sS -m 8 -w '\\n%%{http_code}' %s" % (where, url))
    return curl_result(rc, out, err)


CHECKS = {
    "dns": {
        "laptop whoami.test A": lambda: dns("laptop", LAN, "whoami.test"),
        "laptop whoami.test A over TCP": lambda: dns("laptop", LAN, "whoami.test", tcp=True),
        "laptop whoami.test AAAA": lambda: dns("laptop", LAN, "whoami.test", "AAAA"),
        "laptop svc.office.test A (dnsmasq)": lambda: dns("laptop", LAN, "svc.office.test"),
        "laptop printer.office.test A (dnsmasq)": lambda: dns("laptop", LAN, "printer.office.test"),
        "laptop ads.test A (blocked by AdGuard Home)": lambda: dns("laptop", LAN, "ads.test"),
        "laptop mosdns.test A (answered by mosdns)": lambda: dns("laptop", LAN, "mosdns.test"),
        "printer whoami.test A": lambda: dns("printer", LAN, "whoami.test"),
        "lab whoami.test A (bypass)": lambda: dns("lab", RESOLVER, "whoami.test"),
    },
    "exit": {
        "laptop by name": lambda: by_name("laptop", LAN),
        "laptop by address": lambda: http("laptop", "http://%s/" % ORIGIN),
        "laptop UDP": lambda: udp_exit("laptop"),
        "printer by name": lambda: by_name("printer", LAN),
        "container web": lambda: vm_http("ip netns exec ctweb ", "http://%s/" % ORIGIN),
        "container dev": lambda: vm_http("ip netns exec ctdev ", "http://%s/" % ORIGIN),
        "router itself": lambda: vm_http("", "http://%s/" % ORIGIN),
        "laptop over the VPN": lambda: http("laptop", "http://%s/" % VPN),
        "laptop to the other office": lambda: http("laptop", "http://%s/" % OTHER),
    },
    "bypass": {
        "lab by name": lambda: by_name("lab", RESOLVER),
        "lab by address": lambda: http("lab", "http://%s/" % ORIGIN),
        "lab UDP": lambda: udp_exit("lab"),
    },
    "internal": {
        "laptop nginx :8088": lambda: http("laptop", "http://%s:8088/" % LAN),
        "laptop nginx :8088 over IPv6": lambda: http("laptop", "http://[%s]:8088/" % LAN6),
        "laptop uhttpd :80": lambda: http("laptop", "http://%s/office.txt" % LAN),
        "laptop LuCI login page": lambda: status("laptop", "http://%s/cgi-bin/luci/" % LAN),
        "laptop ssh :22": lambda: banner("laptop", LAN, 22),
        "laptop published container :8085": lambda: http("laptop", "http://%s:8085/" % LAN),
        "the internet to the port forward": lambda: forwarded(),
        "laptop container by address": lambda: http("laptop", "http://%s/" % DOCKER),
        "lab published container :8085": lambda: http("lab", "http://198.51.100.1:8085/"),
        "lab to the router's ssh (refused)": lambda: banner("lab", "198.51.100.1", 22),
        "lab to nginx on the LAN address (refused)": lambda: http("lab", "http://%s:8088/" % LAN),
        "lab to the VPN (refused)": lambda: http("lab", "http://%s/" % VPN),
        "lab to the other office (refused)": lambda: http("lab", "http://%s/" % OTHER),
    },
}


# the device that instance 2 serves, when it is there
ANNEX = {
    "dns": {"annex whoami.test A (instance 2)": lambda: dns("annex", LAN, "whoami.test", port=7974)},
    "exit": {"annex by address": lambda: http("annex", "http://%s/" % ORIGIN), "annex UDP": lambda: udp_exit("annex")},
}


def refused(outcome):
    """an engineer's core accepts a connection before it knows whether it can make it, so a refusal has
    several faces; each is one without an answer"""
    return "refused" if outcome in CURL.values() else outcome


def engineer_checks(slot):
    """what one engineer's device sees (TXE-13765)"""
    me, gw = "eng%d" % slot, "10.40.%d.1" % slot
    to = lambda url: (lambda: refused(http(me, url)))
    other = 2 if slot == 1 else 1
    return {
        "dns": {me + " own name": lambda: dns(me, gw, me + ".eng.test"),
                me + " own name, asked of a foreign server": lambda: dns(me, CANARY, me + ".eng.test")},
        "exit": {me + " by name": lambda: by_name(me, gw, me + ".eng.test"),
                 me + " by address": lambda: http(me, "http://%s/" % CANARY),
                 me + " UDP": lambda: udp_exit(me, CANARY)},
        "internal": {
            me + " to LuCI (refused)": to("http://%s/office.txt" % LAN),
            me + " to nginx (refused)": to("http://%s:8088/" % LAN),
            me + " to the published container (refused)": to("http://%s:8085/" % LAN),
            me + " to a container (refused)": to("http://%s/" % DOCKER),
            me + " to the VPN (refused)": to("http://%s/" % VPN),
            me + " to the other office (refused)": to("http://%s/" % OTHER),
            me + " to another engineer's router address (refused)": to("http://10.40.%d.1/office.txt" % other),
            **({"laptop with the VLAN tag of eng1 (refused)": tagged} if slot == 1 else {}),
        },
    }


def engineers():
    """the slots in use, from engineers.sh"""
    try:
        with open("/run/office/engineers") as f:
            return [int(x) for x in f.read().split()]
    except FileNotFoundError:
        return []


def main(out):
    res, unread = {}, []
    slots = engineers()
    checks = {c: dict(items) for c, items in CHECKS.items()}
    annex = os.path.exists("/run/netns/annex")
    for more in [engineer_checks(s) for s in slots] + [ANNEX] * annex:
        for c, items in more.items():
            checks[c].update(items)

    def guard(cat, item, fn):
        try:
            v = fn()
        except Unread as e:
            unread.append("%s %s: %s" % (cat, item, e))
        else:
            if cat == "internal":   # the client's own address is the lease's business
                v = re.sub(r" exit=\S+", "", v)
            res.setdefault(cat, {})[item] = v

    # leases first: a client without an address can check nothing
    for c in ["printer", "laptop", "lab", "visitor"] + ["annex"] * annex:
        guard("lease", "client %s" % c, lambda c=c: lease(c))
    for c in ("laptop", "lab"):
        guard("ra", c, lambda: ra(c))
    with concurrent.futures.ThreadPoolExecutor(8) as ex:
        list(ex.map(lambda s: guard("lease", "client eng%d" % s, lambda: lease("eng%d" % s)), slots))
        list(ex.map(lambda s: guard("ra", "eng%d" % s, lambda: ra("eng%d" % s)), slots))
        list(ex.map(lambda a: guard(*a), [(c, i, f) for c, items in checks.items() for i, f in items.items()]))
    with open(out, "w") as f:
        json.dump({"results": res, "unread": sorted(unread)}, f, indent=1, sort_keys=True)


if __name__ == "__main__":
    main(sys.argv[1])
