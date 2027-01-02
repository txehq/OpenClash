#!/usr/bin/env python3
"""compare.py <dir>: did an operation change anything that existed? (TXE-13741)

<dir> holds before/ and after/ (router.txt of collect.sh, clients.json of clients.py, sockets of
sockets.py), probes/*.json and marks (probes.py and one.sh), and what the operation declared and did
(../inside/lib.sh writes these files):
  proves    the proofs the operation has to give, in order; proof: the ones it gave, "<name>\t<evidence>".
            They have to be the same. An operation that declares none is refused, unless it is a
            self-test, whose proof is that its change is found
  away      "<from>\t<to>\t<evidence>": when a restart of the router took it away. Only this excuses
            an interruption, and only with the proof "rebooted" (or in a self-test)
  reported  "<status>\t<message>": a command that ended with an error and said why
  allow     "<pattern>\t<reason>": changes the operation is meant to make
  known     "<pattern>\t<ticket and reason>[\t<count>|\t<least>-<most>|\tsometimes]": recorded failures. Each must still be
            there, as often as recorded (once without a count): a run without it fails like one with a
            new failure, so that the record stays true. "sometimes" is 0-1
  want      as allow, for a self-test: changes that must be found

A pattern has to match all of "<category> <item>" or all of "<category> <item>: <what changed>".
* matches anything, <n> a number, <2-7.5> a number in that range. What a pattern may not do:
  - a known failure is one exact symptom: with a * it needs a count, and for an interruption, a
    broken connection, an answer to the DNS probe or an error message it is the whole line, without *;
    the numbers of the first three are ranges
  - allow cannot excuse an interruption, a broken connection or an error message
  - a loss (gone, not running, no answer) is covered only by a pattern that says so
  - nothing excuses a source that was not read, a missing proof, a failed operation, a probe that gets
    no answers at the end, or a restart of the router without the proof "rebooted". One exception, as a
    known failure only: an open UDP flow through Clash (OFFLOADED)
A pattern that breaks this fails the run.

It compares meaning. Left out is what was seen to change while nothing does: counters, timers and
lifetimes that run down, nftables handles, UDP sockets that go away by themselves (sockets.py), and the
order in which the kernel, nft, ubus or a directory lists things. The order of the rules in an nftables
chain is kept: it decides what a packet meets. Everything else that differs is printed with what
changed, one line per change. An office that did not work before the operation fails.

The last line is VERDICT PASS, VERDICT KNOWN (only the recorded failures, all of them) or VERDICT
FAIL. Exit 1 for FAIL, else 0.
"""
import difflib
import glob
import json
import os
import re
import sys

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from probes import LATE, slower  # noqa: E402
from sockets import query_ports  # noqa: E402

GAP_LIMIT = float(os.environ.get("OFFICE_GAP_LIMIT", "0.5"))
# the categories of the router's own state, by section of collect.sh
CATEGORIES = ("interface", "address", "route", "policy-rule", "nft", "process", "lease", "config",
              "file", "listener", "sysctl", "package", "clash", "firewall")
# every section collect.sh writes: one that is missing, failed or empty, or that is not in this
# list, is unread, whether or not a category below uses it
SECTIONS = ("boot", "link", "addr", "route4", "route6", "rule4", "rule6", "nft", "nfttables", "fw4made", "services",
            "procs", "leases", "uci", "files", "listen", "ports", "sysctl", "packages", "clash", "disk")
MAY_BE_EMPTY = ("leases",)
# a probe notices a dead connection after 15 s of silence and then connects again: an interruption
# that began while the router was away may show this much later
AWAY_TAIL = {"tcp": 20, "ssh": 20}   # seconds: an open connection sends again later and later; the others 3
BURST = 10
# what the office must look like before an operation: a broken office compares equal to itself
SHAPE = {
    "clash openclash mode": r"rule",
    "clash openclash selection of PROXY": r"exit-A",
    "clash openclash exit": r"exit=203\.0\.113\.201",
    "lease client printer": r"ip=192\.0\.2\.20 .*dns=192\.0\.2\.1 .*",
    "lease client laptop": r"ip=192\.0\.2\.1\d\d .*dns=192\.0\.2\.1 .*",
    "lease client lab": r"ip=198\.51\.100\.1\d\d .*dns=203\.0\.113\.210 .*",
    "lease client visitor": r"ip=192\.0\.2\.1\d\d .*dns=192\.0\.2\.1 .*",
    "ra laptop": r".*2001:db8:10::/64.*",
    "ra lab": r"no advertisement",
    "dns laptop whoami.test A": r"NOERROR A 198\.18\.\d+\.\d+",
    "dns laptop whoami.test A over TCP": r"NOERROR A 198\.18\.\d+\.\d+",
    "dns laptop whoami.test AAAA": r"NOERROR",
    "dns laptop svc.office.test A (dnsmasq)": r"NOERROR A 192\.0\.2\.1",
    "dns laptop printer.office.test A (dnsmasq)": r"NOERROR A 192\.0\.2\.20",
    "dns laptop ads.test A (blocked by AdGuard Home)": r"NOERROR A 0\.0\.0\.0",
    "dns laptop mosdns.test A (answered by mosdns)": r"NOERROR A 192\.0\.2\.53",
    "dns printer whoami.test A": r"NOERROR A 198\.18\.\d+\.\d+",
    "dns lab whoami.test A (bypass)": r"NOERROR A 203\.0\.113\.200",
    "exit laptop by name": r"200 exit=203\.0\.113\.201",
    "exit laptop by address": r"200 exit=203\.0\.113\.201",
    "exit laptop UDP": r"exit=203\.0\.113\.201 x",
    "exit printer by name": r"200 exit=203\.0\.113\.201",
    "exit container web": r"200 exit=203\.0\.113\.201",
    "exit container dev": r"200 exit=203\.0\.113\.201",
    "exit router itself": r"200 exit=203\.0\.113\.201",
    "exit laptop over the VPN": r"200 service=vpn exit=203\.0\.113\.129",
    "exit laptop to the other office": r"200 service=other-office exit=203\.0\.113\.225",
    "bypass lab by name": r"200 exit=203\.0\.113\.193",
    "bypass lab by address": r"200 exit=203\.0\.113\.193",
    "bypass lab UDP": r"exit=203\.0\.113\.193 x",
    "internal laptop nginx :8088": r"200 service=nginx",
    "internal laptop nginx :8088 over IPv6": r"200 service=nginx",
    "internal laptop uhttpd :80": r"200 service=uhttpd",
    "internal laptop LuCI login page": r"403|200",
    "internal laptop ssh :22": r"SSH-2\.0-.*",
    "internal laptop published container :8085": r"200 service=docker-web",
    "internal laptop container by address": r"200 service=docker-web",
    "internal the internet to the port forward": r"the printer",
    "internal lab published container :8085": r"200 service=docker-web",
    "internal lab to the router's ssh (refused)": r"no connection",
    "internal lab to nginx on the LAN address (refused)": r"no connection",
    "internal lab to the VPN (refused)": r"no connection",
    "internal lab to the other office (refused)": r"no connection",
}


def engineer_shape(slot):
    """the same for an engineer's device, where the office has engineers (engineers.sh)"""
    me, own = "eng%d" % slot, r"203\.0\.113\.%d" % (160 + slot)
    return {
        "lease client " + me: r"ip=10\.40\.%d\.\d+ .*dns=10\.40\.%d\.1 .*" % (slot, slot),
        "ra " + me: r"no advertisement",
        "dns %s own name" % me: r"NOERROR A 198\.19\.\d+\.\d+",
        "dns %s own name, asked of a foreign server" % me: r"NOERROR A 198\.19\.\d+\.\d+",
        "exit %s by name" % me: r"200 exit=" + own,
        "exit %s by address" % me: r"200 exit=" + own,
        "exit %s UDP" % me: r"exit=%s x" % own,
        "internal %s to LuCI (refused)" % me: r"refused",
        "internal %s to nginx (refused)" % me: r"refused",
        "internal %s to the published container (refused)" % me: r"refused",
        "internal %s to a container (refused)" % me: r"refused",
        "internal %s to the VPN (refused)" % me: r"refused",
        "internal %s to the other office (refused)" % me: r"refused",
        "internal %s to another engineer's router address (refused)" % me: r"refused",
        **({"internal laptop with the VLAN tag of eng1 (refused)": r"no lease"} if slot == 1 else {}),
    }


# the device that instance 2 serves, where the office has one (OFFICE_ANNEX)
ANNEX = {
    "clash openclash_2 mode": r"rule",
    "clash openclash_2 selection of PROXY": r"exit-B",
    "clash openclash_2 exit": r"exit=203\.0\.113\.202",
    "lease client annex": r"ip=192\.0\.2\.70 .*dns=192\.0\.2\.1 .*",
    "dns annex whoami.test A (instance 2)": r"NOERROR A 198\.19\.\d+\.\d+",
    "exit annex by address": r"200 exit=203\.0\.113\.202",
    "exit annex UDP": r"exit=203\.0\.113\.202 x",
}


class Unread(Exception):
    pass


# --- reading router.txt ------------------------------------------------------------------------

def sections(text):
    out, name, buf = {}, None, []
    for line in text.split("\n"):
        m = re.match(r"=== begin (\S+)$", line)
        e = re.match(r"=== end (\S+) rc=(\d+)$", line)
        if m:
            name, buf = m.group(1), []
        elif e and e.group(1) == name:
            out[name] = (int(e.group(2)), "\n".join(buf).strip("\n"))
            name = None
        elif name:
            buf.append(line)
    return out


def section(secs, name):
    if name not in secs:
        raise Unread("section %s is missing or cut short" % name)
    rc, text = secs[name]
    if rc:
        raise Unread("its command failed (rc=%d)" % rc)
    if not text.strip() and name not in MAY_BE_EMPTY:
        raise Unread("its command printed nothing")
    return text


def as_json(secs, name):
    try:
        return json.loads(section(secs, name))
    except ValueError as e:
        raise Unread("not JSON: %s" % e)


def drop(d, *keys):
    return {k: v for k, v in d.items() if k not in keys}


def lifetime(v):
    """how long something lives runs down; whether it ends does not"""
    return "forever" if v in (None, 4294967295) else "limited"


def short(v):
    return v if isinstance(v, str) else json.dumps(v, sort_keys=True)


# --- one reader per category: {item: value}, a value that is a list is compared line by line ----

# the timers of a bridge and its ports: what is left of them, not how they are set
TIMERS = ("hello_timer", "tcn_timer", "topology_change_timer", "gc_timer", "message_age_timer",
          "forward_delay_timer", "hold_timer")


def interface(s):
    out = {}
    for l in as_json(s, "link"):
        if not l:
            continue
        d = drop(l, "stats", "stats64", "ifname")
        for info in d.get("linkinfo", {}).values():
            if isinstance(info, dict):
                for k in TIMERS:
                    info.pop(k, None)
        out[l["ifname"]] = ["%s=%s" % (k, short(v)) for k, v in sorted(d.items())]
    return out


def address(s):
    out = {}
    for l in as_json(s, "addr"):
        if l:
            out[l["ifname"]] = sorted(short(dict(a, **{k: lifetime(a.get(k)) for k in ("valid_life_time", "preferred_life_time")}))
                                      for a in l.get("addr_info", []))
    return out


def route(s):
    out = {}
    for fam in ("route4", "route6"):
        for r in as_json(s, fam):
            r = dict(r, **({"expires": "limited"} if "expires" in r else {}))
            k = "IPv%s table %s %s%s" % (fam[-1], r.get("table", "main"), r["dst"],
                                         " dev " + r["dev"] if "dev" in r else "")
            out.setdefault(k, []).append(short(drop(r, "dst", "table")))
    return {k: sorted(v) for k, v in out.items()}


def policy_rule(s):
    out = {}
    for fam in ("rule4", "rule6"):
        for r in as_json(s, fam):
            # rules of one priority are tried in the order the kernel lists them
            out.setdefault("IPv%s priority %s" % (fam[-1], r["priority"]), []).append(short(drop(r, "priority")))
    return out


def nft(s):
    """{"<family> <table> <kind> <name>": lines}. Chains keep their rule order; elements of sets
    and maps are sorted."""
    out, table, item = {}, None, None
    elements = None
    for line in section(s, "nft").split("\n"):
        t = line.strip()
        m = re.match(r"table (\S+ \S+) \{$", line)
        if m:
            table, item = m.group(1), None
            out["table " + table] = []
            continue
        if not t or table is None:
            continue
        if line == "}":
            table = None
            continue
        m = re.match(r"\t(\S.*) \{$", line)
        if m:
            item = "%s %s" % (table, m.group(1))
            out[item] = []
            continue
        if line == "\t}":
            if elements is not None:
                raise Unread("elements of %s are cut short" % item)
            item = None
            continue
        t = re.sub(r"counter packets \d+ bytes \d+", "counter", t)
        t = re.sub(r" # handle \d+$", "", t)
        if elements is not None or t.startswith("elements = {"):
            elements = (elements or "") + " " + t.replace("elements = {", "", 1)
            if t.endswith("}"):
                els = re.sub(r" expires \S+", "", elements.strip()[:-1])
                out[item] += sorted("element " + " ".join(e.split()) for e in els.split(",") if e.strip())
                elements = None
            continue
        out[item if item else "table " + table].append(t)
    if table is not None:
        raise Unread("the ruleset is cut short in table %s" % table)
    # the engineers' limits count in sets that the kernel writes with every connection
    for name, lines in out.items():
        if name.startswith("inet oc_office_limits set ") and any(l.startswith("flags dynamic") for l in lines):
            out[name] = [l for l in lines if not l.startswith("element ")]
    return out


def process(s):
    """every procd service's process, and the workers of those that fork, by pid and start time"""
    procs, kids = {}, {}
    for l in section(s, "procs").split("\n"):
        f = l.split(None, 3)
        if len(f) < 3:
            raise Unread("bad process line %r" % l)
        procs[f[0]] = (f[2], f[3] if len(f) > 3 else "?")
        kids.setdefault(f[1], []).append(f[0])
    out = {}
    for svc, d in as_json(s, "services").items():
        for inst, i in d.get("instances", {}).items():
            pid = str(i.get("pid", ""))
            name = "%s/%s" % (svc, inst)
            if not i.get("running"):
                # a service that ran once and left (sysctl, led) has nothing to restart
                out[name] = "not running"
                continue
            out[name] = "pid %s started %s" % (pid, procs.get(pid, ("?",))[0])
            if svc in ("nginx", "dnsmasq"):
                todo, ks = list(kids.get(pid, [])), []
                while todo:
                    k = todo.pop()
                    ks.append("pid %s started %s" % (k, procs[k][0]))
                    todo += kids.get(k, [])
                out[name + " workers"] = sorted(ks)
    for pid, (start, comm) in procs.items():
        if comm in ("procd", "ubusd"):
            out[comm] = "pid %s started %s" % (pid, start)
    if len(out) < 5:
        raise Unread("only %d services listed" % len(out))
    return out


def lease(s):
    out = {}
    for l in section(s, "leases").split("\n"):
        f = l.split()
        if f and f[0] == "duid":
            out["server id"] = f[1]
        elif f:     # an expiry of 0 is a lease without an end
            out["of %s" % f[1]] = "%s name %s client id %s%s" % (f[2], f[3], f[4], " for ever" if f[0] == "0" else "")
    return out


def config(s):
    out = {}
    for l in section(s, "uci").split("\n"):
        k, eq, v = l.partition("=")
        if eq and re.match(r"[\w-]+\.\S+$", k):
            out[k] = v
            last = k
        elif out:
            out[last] += "\n" + l
    return out


def files(s):
    return {f: h for h, f in (l.split(None, 1) for l in section(s, "files").split("\n"))}


def listener(s, watched=None):
    """every listening socket. A UDP socket on a port the kernel hands out may be a query under way
    or a service: sockets.py watched which of them went away by themselves. Without its word (None,
    between the two snapshots before the operation) they are left out. The program's name is the one of
    the process: netstat prints its title, which differs between the processes that share a socket"""
    names = {f[0]: f[3] for f in (l.split(None, 3) for l in section(s, "procs").split("\n")) if len(f) > 3}
    out, high = {}, query_ports(section(s, "listen"), section(s, "ports"))
    for l in section(s, "listen").split("\n"):
        f = l.split()
        if not f or f[0][:3] not in ("tcp", "udp"):
            continue
        port = f[3].rsplit(":", 1)[1]
        if f[0].startswith("udp") and port in high:
            if watched is None:
                continue
            if port not in watched:
                raise Unread("nobody watched whether UDP port %s is a listener" % port)
            if watched[port] == "passing":
                continue
        m = re.search(r"\s(\d+)/(\S+)", l)
        out["%s %s" % (f[0], f[3])] = names.get(m.group(1), m.group(2)) if m else "?"
    return out


def firewall(s):
    """whether the rule set of firewall4 is still the one that was there. Made anew, it has none of OpenClash's
    rules for some seconds, and its clients leave past Clash (TXE-13765)"""
    return {"rules of firewall4": "made at handle " + section(s, "fw4made").strip()}


def sysctl(s):
    out = {}
    for l in section(s, "sysctl").split("\n"):
        k, _, v = l.partition(" = ")
        if not re.search(r"nf_conntrack_count$", k):
            out[k] = v
    return out


def package(s):
    return {l.split(" - ")[0]: l.split(" - ")[-1] for l in section(s, "packages").split("\n")}


def clash(s):
    out = {}
    for l in section(s, "clash").split("\n"):
        f = l.split(None, 2)
        if len(f) < 3:
            out["%s API" % f[0]] = f[1] if len(f) > 1 else ""
            continue
        if f[1] == "exit":
            out["%s exit" % f[0]] = f[2]
            continue
        try:
            d = json.loads(f[2])
        except ValueError:
            raise Unread("%s %s is not JSON" % (f[0], f[1]))
        if f[1] == "proxies":
            for g, p in d["proxies"].items():
                if p.get("type") == "Selector":
                    out["%s selection of %s" % (f[0], g)] = p.get("now", "")
        else:
            if "mode" not in d:
                raise Unread("%s configs has no mode" % f[0])
            out.update(("%s %s" % (f[0], k), short(v)) for k, v in d.items())
    return out


READERS = {"interface": interface, "address": address, "route": route, "policy-rule": policy_rule,
           "nft": nft, "process": process, "lease": lease, "config": config, "file": files,
           "listener": listener, "sysctl": sysctl, "package": package, "clash": clash, "firewall": firewall}


def snapshot(router_text, clients, watched=None):
    """-> ({category: {item: value}}, {category or section: reason it could not be read})"""
    data, unread = {}, {}
    secs = sections(router_text)
    if not router_text.rstrip().endswith("=== done"):
        unread["router"] = "collect.sh did not finish"
    for name in SECTIONS:
        try:
            section(secs, name)
        except Unread as e:
            unread["section " + name] = str(e)
    for name in set(secs) - set(SECTIONS):
        unread["section " + name] = "compare.py does not know it"
    for cat in CATEGORIES:
        try:
            data[cat] = READERS[cat](secs, watched) if cat == "listener" else READERS[cat](secs)
        except Unread as e:
            unread[cat] = str(e)
        except (KeyError, IndexError, ValueError, TypeError, AttributeError) as e:
            unread[cat] = "cannot be parsed: %s %s" % (type(e).__name__, e)
    data["boot"] = {"router": secs.get("boot", (1, ""))[1]}
    for cat, items in clients.get("results", {}).items():
        data.setdefault(cat, {}).update(items)
    for l in clients.get("unread", ["clients.json has no list of unread checks"]):
        unread["clients: " + l] = "could not be checked"
    return data, unread


# --- comparing ---------------------------------------------------------------------------------

def changes(a, b):
    """-> [(category, item, what changed)], in full: only what is printed is clipped"""
    out = []
    for cat in sorted(set(a) | set(b)):
        x, y = a.get(cat, {}), b.get(cat, {})
        for item in sorted(set(x) | set(y)):
            if item not in y:
                out.append((cat, item, "gone (was: %s)" % flat(x[item])))
            elif item not in x:
                out.append((cat, item, "new: %s" % flat(y[item])))
            elif x[item] != y[item]:
                if cat == "process" and isinstance(x[item], list):
                    out.append((cat, item, "%d -> %d, %d of them new" % (len(x[item]), len(y[item]), len(set(y[item]) - set(x[item])))))
                elif isinstance(x[item], list):
                    out += [(cat, item, w) for w in line_changes(x[item], y[item], cat == "nft")]
                else:
                    out.append((cat, item, "%s -> %s" % (x[item], y[item])))
    return out


def line_changes(x, y, nft_rules):
    """What changed between two lists whose order counts. A rule of instance 1 that only gained or
    lost the exclusion of the other instances' sources (docs/multi-instance.md), in its place, is
    one change and not a rule removed and another added."""
    def plain(l):
        return re.sub(r"^ip6? saddr != @openclash_excl6? ", "", l) if nft_rules else l
    out = []
    for op, i, j, k, n in difflib.SequenceMatcher(None, [plain(l) for l in x], [plain(l) for l in y], False).get_opcodes():
        if op == "equal":
            out += ["%s leaves out the other instances' sources: %s" % ("now" if p == plain(p) else "no longer", plain(p))
                    for p, q in zip(x[i:j], y[k:n]) if p != q]
        else:
            out += ["removed: " + l for l in x[i:j]] + ["added: " + l for l in y[k:n]]
    return out


def flat(v):
    return "; ".join(v) if isinstance(v, list) else str(v)


def clip(v):
    return v if len(v) < 400 else v[:400] + "..."


def rebuilt_tables(before, after):
    """tables that were deleted and made again: harmless to meaning, worth knowing"""
    def read(t):
        return dict(re.findall(r"^table (\S+ \S+).*# handle (\d+)", section(sections(t), "nfttables"), re.M))
    a, b = read(before), read(after)
    return sorted(t for t in a if t in b and a[t] != b[t])


# --- the long-lived traffic ---------------------------------------------------------------------

def longest_gap(rx, start, end):
    """longest time without an answer inside [start, end], and when it began"""
    inside = [t for t in rx if start < t < end]
    before = [t for t in rx if t <= start]
    points = [max(before) if before else start] + inside + [min([t for t in rx if t >= end] or [end])]
    return max((b - a, a) for a, b in zip(points, points[1:]))


def bursts(ts):
    """moments in groups with more than BURST seconds between them: one interruption each"""
    out = [ts[:1]]
    for a, b in zip(ts, ts[1:]):
        if b - a > BURST:
            out.append([])
        out[-1].append(b)
    return out


def began(t, why):
    """when the interruption behind a break began: probes.py reports these two only after waiting"""
    return t - (15 if why.startswith("silent for") else 2 if why == "timed out" else 0)


def with_ends(answers, usual, end):
    """-> (answers, the next of each). Two stretches of one wrong exit with less than a second of the usual
    one between them are one: a new socket can get a port that Clash still remembers from before. A short
    moment of a wrong exit is never left out"""
    out = []
    for t, a in answers:
        if a.startswith("exit=") and a not in usual and len(out) > 1 and out[-2][1] == a and out[-1][1] in usual and t - out[-1][0] < 1:
            out.pop()
        else:
            out.append((t, a))
    return out, out[1:] + [(end, "")]


def probe_report(probes, marks, limit, away=()):
    """-> ([(category, name, what, first moment, last moment)], [table line]); moments in seconds from
    the start of the operation. Every silence above the limit is one line, and so is every kind of
    broken connection. A probe without answers at its end is "lost", which nothing excuses."""
    out, table = [], []
    op = marks["op"]
    usual_limit = limit
    for name, p in sorted(probes.items()):
        rx, end = sorted(p["rx"]), p["end"]
        limit = usual_limit + slower(name, p["kind"]) + LATE.get(p["kind"], 0)
        # a silence that the operation began is none before it, also for a probe that asks every 0.25 s only
        quiet, _ = longest_gap([t for t in rx if t < op] + [op], p["start"] + 1, op) if rx else (float("inf"), 0)
        gap, at = longest_gap(rx, op, end) if rx else (float("inf"), op)
        breaks = [(t - op, why) for t, why in p["breaks"] if t >= op]
        early = len(p["breaks"]) - len(breaks)
        if p["kind"] == "never":
            out += [("reached", name, "%s, at %+.1f s" % (a, t - op), 0, 0) for t, a in p["answers"]]
        usual = {a for t, a in p["answers"] if t < op and p["kind"] != "never"}
        table.append((name, quiet, gap, at - op, p["sent"], len(rx), breaks))
        if not rx or quiet > limit or early or len(usual) > 1:
            out.append(("unread", "probe " + name, "it was not steady before the operation: gap %.2f s, %d breaks, %d answers"
                        % (quiet, early, len(usual)), 0, 0))
            continue
        points = [max([t for t in rx if t <= op] or [op])] + [t for t in rx if t > op]
        for a, b in zip(points, points[1:]):
            if b - a > limit:
                # one that asks less often began to miss answers later than its last one
                out.append(("gap", name, "%.2f s without an answer, from %+.1f s" % (b - a, max(a - op, 0) if p["kind"] in ("joining", "luci") else a - op), min(a + limit - usual_limit, b) - op, b - op - AWAY_TAIL.get(p["kind"], 3)))
        if end - points[-1] > limit:
            out.append(("lost", name, "no answer from %+.1f s until the end, %.1f s later" % (points[-1] - op, end - points[-1]), 0, 0))
        for why in sorted({w for _, w in breaks}):
            mine = [t for t, w in breaks if w == why]
            # what began while the router was away for a proven restart is told from what came later
            for inside in (True, False):
                for ts in bursts([t for t in mine if any(a - 0.5 <= began(t, why) <= b + 0.5 for a, b, _ in away) == inside]):
                    if ts:
                        out.append(("broken", name, "%dx from %+.1f s to %+.1f s: %s" % (len(ts), ts[0], ts[-1], why),
                                    began(ts[0], why), began(ts[-1], why)))
        for (t, a), (until, _) in zip(*with_ends(p["answers"], usual, end)):
            if t >= op and a not in usual and p["kind"] in ("udp", "newudp", "exit"):
                # answered, but from another exit: the client left past its instance, or through another
                out.append(("past", name, "%s, from %+.1f s to %+.1f s" % (a, t - op, until - op), t - op, until - op))
            elif t >= op and a not in usual and p["kind"] == "luci":
                out.append(("broken", name, "%s, from %+.1f s" % (a, t - op), t - op, t - op))
            elif t >= op and a not in usual and p["kind"] != "never":
                out.append(("dns", "answers to the probe " + name, "%s, from %+.1f s" % (a, t - op), t - op, t - op))
    return out, table


def leaked(said, unread):
    """-> [("leak", what, how often)] from what leaks.py printed; what it could not read is unread"""
    first, *rest = said.strip().split("\n")
    m = re.match(r"read (\d+) frames of the router, (\d+) of them to the proxy server$", first)
    if not m or not int(m.group(2)):
        unread["leaks"] = "the WAN port was not watched, or no engineer used their proxy server: %s" % (first or "nothing")
        return []
    return [("leak",) + tuple((l.split("\t", 1) + [""])[:2]) for l in rest if l.strip()]


def while_away(event, away):
    """the reason when an interruption began, and ended, while the router was away for a proven restart"""
    _, _, _, first, last = event
    return next((why for a, b, why in away if a - 0.5 <= first <= b + 0.5 and last <= b + 0.5), None)


# --- verdict -----------------------------------------------------------------------------------

NUMBER = r"[-+]?\d+(?:\.\d+)?"
PLACEHOLDER = re.compile(r"(\*|<n>|<[\d.]+-[\d.]+>)")
TRAFFIC = ("gap ", "broken ", "past ", "dns answers to the probe ")
# something is not there any more: only a pattern with one of these words covers that
LOSS = ("gone", "-> 0", "not running", "no-answer", "no answer", "no connection", "no lease", "no advertisement", "no address",
        "empty answer", "connection broke", "SERVFAIL", "NXDOMAIN", "REFUSED")
# what nothing excuses
NEVER = ("unread ", "lost ", "proof ", "boot ", "operation status", "leak ", "reached ")
# an engineer's own interruption, which an operation on that engineer may be meant to make. Never what left
# past their core ("past", "leak") or what they reached and may not ("reached")
ENGINEER = re.compile(r"(gap|broken|lost|dns answers to the probe) eng\d+ ")
# but for this one, and only as a known failure: with software flow offloading an open UDP flow that leaves
# while Clash's rules are away is offloaded, and then meets no rule any more until it pauses (TXE-13765)
OFFLOADED = ("lost udp through Clash: ", "lost udp of the annex: ")


def never(line):
    return line.startswith(NEVER) and not line.startswith(OFFLOADED) and not ENGINEER.match(line)


class Pattern:
    def __init__(self, line):
        self.text, _, rest = line.partition("\t")
        self.why, _, self.times = rest.partition("\t")
        # how often it has to be found
        m = re.match(r"(\d+)(?:-(\d+))?$", "0-1" if self.times == "sometimes" else self.times)
        self.least, self.most = (int(m.group(1)), int(m.group(2) or m.group(1))) if m else (1, 1)
        self.counted = bool(m) and self.times != "sometimes"
        self.ranges, rx = [], ""
        for part in PLACEHOLDER.split(self.text):
            if part == "*":
                rx += ".*"
            elif part == "<n>":
                rx += NUMBER
            elif PLACEHOLDER.fullmatch(part):
                self.ranges.append([float(x) for x in part[1:-1].split("-")])
                rx += "(%s)" % NUMBER
            else:
                rx += re.escape(part)
        self.rx = re.compile(rx + r"\Z", re.S)

    def _fits(self, text):
        m = self.rx.match(text)
        return bool(m) and all(lo <= float(g) <= hi for g, (lo, hi) in zip(m.groups(), self.ranges))

    def match(self, item, what=None):
        if what is None:
            return self._fits(item)
        if is_loss(what) and not any(w in self.text for w in LOSS):
            return False
        return self._fits("%s: %s" % (item, what)) or self._fits(item)

    def refused(self, kind):
        """why this pattern may not be used, or None"""
        t = self.text
        if kind == "want" or kind == "allow" and ENGINEER.match(t):
            return None
        if t.startswith(NEVER) and (kind != "known" or never(t)):
            return "nothing excuses this"
        if kind == "allow":
            if t.startswith(TRAFFIC) or t.startswith("operation "):
                return "only a proven restart of the router excuses an interruption, and only a known failure an error"
            return "it matches everything" if t.split(" ")[0].strip("*") == "" else None
        if t.split(" ")[0].strip("*") == "":
            return "it has to name a category"
        if t.startswith(TRAFFIC + ("operation ",) + OFFLOADED):
            if "*" in t or ": " not in t:
                return "a known interruption or error is the whole line, without *"
            if "<n>" in t and not t.startswith("operation "):
                return "a known interruption gives its measured times as ranges"
        elif "*" in t and not self.counted:
            return "with a * it needs the count of what it matches"
        if self.times and not self.counted and self.times != "sometimes":
            return "its count is not a number"
        return None


def is_loss(what):
    return what.startswith("gone (was: ") or bool(re.match(r"\d+ -> 0, ", what)) or "-> no address" in what or what.endswith(LOSS)


def patterns(text):
    return [Pattern(l) for l in text.split("\n") if l.strip()]


def verdict(found, unread, allow, want, known=()):
    """-> (ok, [line])"""
    lines, bad, used, still = [], [], set(), {}
    refused = [("pattern \"%s\"" % p.text, "refused: " + p.refused(kind)) for kind, ps in (("allow", allow), ("known", known), ("want", want))
               for p in ps if p.refused(kind)]
    allow, known = ([p for p in ps if not p.refused(k)] for k, ps in (("allow", allow), ("known", known)))
    for cat, item, what in found:
        text = "%s %s" % (cat, item)
        if never(text + ": "):
            bad.append((text, what))
            continue
        was = [k for k in known if k.match(text, what)]
        if was:
            still[was[0].text] = still.get(was[0].text, 0) + 1
            lines.append("KNOWN      %s: %s   [%s]" % (text, clip(what), was[0].why))
            continue
        hit = next((a for a in allow if a.match(text, what) and (not text.startswith(NEVER) or ENGINEER.match(a.text))), None)
        if hit:
            used.add(hit.text)
            lines.append("expected   %s: %s   [%s]" % (text, clip(what), hit.why))
        else:
            bad.append((text, what))
    bad += [("unread " + k, v) for k, v in sorted(unread.items())] + refused
    lines += ["note       nothing matched the expected change \"%s\" (%s)" % (p.text, p.why) for p in allow if p.text not in used]
    gone = []
    for p in known:
        n = still.get(p.text, 0)
        if p.least <= n <= p.most:
            continue
        gone.append("GONE       the known failure \"%s\" is %s (%s)" % (p.text, "no longer there" if not n else
                    "there %d times, not %s" % (n, p.times or 1), p.why))
    if not want:
        lines += ["CHANGED    %s: %s" % (t, clip(w)) for t, w in bad] + gone
        return not bad and not gone, lines
    ok = not gone
    for p in want:
        hits = [b for b in bad if p.match(b[0])]
        ok &= bool(hits)
        lines += ["caught     %s: %s" % (t, clip(w)) for t, w in hits] or ["MISSED     \"%s\" was not found (%s)" % (p.text, p.why)]
    for t, w in bad:
        if not any(p.match(t) for p in want):
            ok = False
            lines.append("CHANGED    %s: %s   [not what this self-test changed]" % (t, clip(w)))
    return ok, lines + gone


def check_proof(declared, given, selftest):
    """-> [(category, item, what)]: did the operation prove that it happened?"""
    out = [("proof", n, "the operation gave no evidence for it") for n, e in given if not e.strip()]
    names = [n for n, _ in given]
    if not declared and not selftest:
        out.append(("proof", "missing", "refused: the operation does not say how it proves that it happened (proves ...)"))
    elif names != declared:
        out.append(("proof", "missing", "the operation has to prove \"%s\", and proved \"%s\"" % (" ".join(declared), " ".join(names))))
    return out


def check_shape(data, slots=(), annex=False):
    shape = dict(SHAPE, **(ANNEX if annex else {}))
    for s in slots:
        shape.update(engineer_shape(s))
    return [("shape " + k, "is \"%s\", a working office has \"%s\"" % (v, rx)) for k, rx, v in
            ((k, rx, data.get(k.split()[0], {}).get(k.split(" ", 1)[1], "not checked")) for k, rx in shape.items())
            if not re.match("(?:%s)$" % rx, v)]


def load(d):
    def read(p):
        try:
            with open(p, errors="replace") as f:
                return f.read()
        except OSError:
            return ""
    try:
        clients = json.loads(read(os.path.join(d, "clients.json")))
    except ValueError:
        clients = {}
    watched = dict(l.split() for l in read(os.path.join(d, "sockets")).split("\n") if len(l.split()) == 2)
    return read(os.path.join(d, "router.txt")), clients, watched


def main(d, steady_only=False):
    def text(n):
        try:
            with open(os.path.join(d, n)) as f:
                return f.read()
        except OSError:
            return ""
    before, after = load(os.path.join(d, "before")), load(os.path.join(d, "after"))
    if steady_only:
        before, after = before[:2], after[:2]
    a, ua = snapshot(*before)
    b, ub = snapshot(*after)
    unread = {"%s (before)" % k: v for k, v in ua.items()}
    unread.update({"%s (after)" % k: v for k, v in ub.items()})
    # a category that one side could not read is reported as unread, not as all gone or new
    for cat in CATEGORIES:
        if cat in ua or cat in ub:
            a.pop(cat, None), b.pop(cat, None)
    slots = [int(s) for s in text("engineers").split()]
    annex = os.path.exists(os.path.join(d, "annex"))
    found = [] if ua else check_shape(a, slots, annex)
    for k, v in a.get("clash", {}).items():
        if k.endswith(" API") and v != "disabled":
            unread["clash %s (before)" % k] = v
    found = [(t.split(" ", 1)[0], t.split(" ", 1)[1], w) for t, w in found] + changes(a, b)
    table, lines = [], []
    if not steady_only:
        want = text("want").strip()
        given = [(l.split("\t", 1) + [""])[:2] for l in text("proof").split("\n") if l.strip()]
        found += check_proof(text("proves").split(), given, want)
        restarted = [e for n, e in given if n == "rebooted"]
        if restarted:
            # each restart from the boot before it, the first from that of one snapshot, the last to that of the other
            boots = [re.match(r"boot id (\S+) -> (\S+)\s*$", e) for e in restarted]
            ids = [m.groups() for m in boots if m]
            chain = [a["boot"]["router"]] + [new for _, new in ids]
            if len(ids) != len(boots) or [old for old, _ in ids] != chain[:-1] or chain[-1] != b["boot"]["router"] or len(set(chain)) != len(chain):
                found.append(("proof", "rebooted", "proven: %s; the snapshots: %s -> %s" % ("; ".join(restarted), a["boot"]["router"], b["boot"]["router"])))
            found = [f for f in found if f[0] != "boot"]
            lines.append("expected   boot router: %s   [the operation restarts it]" % restarted[-1])
        for l in text("reported").split("\n"):
            if l.strip():
                found.append(("operation", "reported", "rc=%s: %s" % tuple((l.split("\t", 1) + [""])[:2])))
        try:
            probes = {}
            for p in sorted(glob.glob(os.path.join(d, "probes", "*.json"))):
                with open(p) as f:
                    probes.update(json.load(f))
            marks = json.loads(text("marks"))
            away = [(float(t0) - marks["op"], float(t1) - marks["op"], why) for t0, t1, why in
                    (l.split("\t") for l in text("away").split("\n") if l.strip())] if restarted or want else []
            from probes import probes_of
            for n in probes_of(slots, annex):
                if n not in probes:
                    unread["probe " + n] = "it left no result"
            if slots or os.path.exists(os.path.join(d, "watched")):
                found += leaked(text("leaks"), unread)
            more, table = probe_report(probes, marks, GAP_LIMIT, away)
            for e in more:
                # an engineer has no way past their core, whatever the router does meanwhile
                why = while_away(e, away) if e[0] not in ("lost", "unread", "reached") and not (e[0] == "past" and e[1].startswith("eng")) else None
                if why:
                    lines.append("expected   %s %s: %s   [%s]" % (e[0], e[1], clip(e[2]), why))
                else:
                    found.append(e[:3])
            if marks["rc"]:
                found.append(("operation", "status", "it failed (rc=%s)%s" % (marks["rc"], {
                    124: ": it did not end in time", 125: ": the router did not take a command", 126: ": the router restarted under it",
                    127: ": the router lacks a command it uses"}.get(marks["rc"], ""))))
        except (ValueError, KeyError, TypeError, IndexError) as e:
            unread["probes"] = "no readable result: %s %s" % (type(e).__name__, e)
    ok, more = verdict(found, unread, patterns(text("allow")), patterns(text("want")), patterns(text("known")))
    lines += more
    print("\n".join(lines))
    if not any(k.startswith("section nfttables") for k in unread):
        for t in rebuilt_tables(before[0], after[0]):
            print("note       nftables table %s was deleted and made again" % t)
    if table:
        print("long-lived traffic (limit %.2f s):" % GAP_LIMIT)
        print("  %-44s %9s %9s %8s %6s %6s %s" % ("probe", "calm gap", "op gap", "from", "sent", "rcvd", "breaks"))
        for name, quiet, gap, at, sent, got, breaks in table:
            print("  %-44s %8.2fs %8.2fs %+7.1fs %6d %6d %d" % (name, quiet, gap, at, sent, got, len(breaks)))
    n = {"expected": 0, "CHANGED": 0, "MISSED": 0, "caught": 0, "KNOWN": 0, "GONE": 0}
    for l in lines:
        n[l.split()[0]] = n.get(l.split()[0], 0) + 1
    print("VERDICT %s: %d unexpected, %d expected%s%s" % (
        "FAIL" if not ok else "KNOWN" if n["KNOWN"] else "PASS", n["CHANGED"] + n["MISSED"] + n["GONE"], n["expected"],
        ", %d caught" % n["caught"] if text("want") else "",
        ", %d known (%s)" % (n["KNOWN"], ", ".join(sorted({p.why.split()[0] for p in patterns(text("known"))})))
        if text("known") else ""))
    return 0 if ok else 1


if __name__ == "__main__":
    sys.exit(main(sys.argv[1], "--steady" in sys.argv[2:]))
