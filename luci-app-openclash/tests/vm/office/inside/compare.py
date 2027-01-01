#!/usr/bin/env python3
"""compare.py <dir>: did an operation change anything that existed? (TXE-13741)

<dir> holds before/ and after/ (router.txt of collect.sh, clients.json of clients.py), optionally
probes/*.json and marks (probes.py and one.sh), and the operation's own files:
  allow   "<pattern>\t<reason>" per line: changes the operation is meant to make
  known   the same, the reason starts with a ticket id: recorded failures. Each must still be there:
          one that is gone fails the run like a new one does, so that the record stays true. A
          third field "sometimes" is for what does not happen in every run: it may be gone
  want    the same, for a self-test: changes that must be found
A pattern has to match all of "<category> <item>" or all of "<category> <item>: <what changed>";
* is its only wildcard.

It compares meaning. Left out, because they change while nothing does: nftables handles and
counters, lease expiry times, IPv6 lifetimes, and the order in which the kernel, nft, ubus or a
directory lists things. The order of the rules in an nftables chain is kept: it decides what a
packet meets. Everything else that differs is printed with what changed, one line per change.
A source that could not be read, or an office that did not work before the operation, fails.

The last line is VERDICT PASS, VERDICT KNOWN (only the recorded failures, all of them) or VERDICT
FAIL. Exit 1 for FAIL, else 0.
"""
import difflib
import glob
import json
import os
import re
import sys

ASKERS = ("dnsmasq", "AdGuardHome", "mosdns", "clash", "ntpd")
GAP_LIMIT = float(os.environ.get("OFFICE_GAP_LIMIT", "0.5"))
# the categories of the router's own state, by section of collect.sh
CATEGORIES = ("interface", "address", "route", "policy-rule", "nft", "process", "lease", "config",
              "file", "listener", "sysctl", "package", "clash")
# what the office must look like before an operation: a broken office compares equal to itself
SHAPE = {
    "clash openclash mode": r"rule",
    "clash openclash selection of PROXY": r"exit-A",
    "lease client printer": r"ip=192\.0\.2\.20 .*dns=192\.0\.2\.1 .*",
    "lease client laptop": r"ip=192\.0\.2\.1\d\d .*dns=192\.0\.2\.1 .*",
    "lease client lab": r"ip=198\.51\.100\.1\d\d .*dns=203\.0\.113\.210 .*",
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
    "internal lab published container :8085": r"200 service=docker-web",
    "internal lab to the router's ssh (refused)": r"no connection",
    "internal lab to nginx on the LAN address (refused)": r"no connection",
    "internal lab to the VPN (refused)": r"no connection",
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


def section(secs, name, may_be_empty=False):
    if name not in secs:
        raise Unread("section %s is missing or cut short" % name)
    rc, text = secs[name]
    if rc:
        raise Unread("its command failed (rc=%d)" % rc)
    if not text.strip() and not may_be_empty:
        raise Unread("its command printed nothing")
    return text


def as_json(secs, name):
    try:
        return json.loads(section(secs, name))
    except ValueError as e:
        raise Unread("not JSON: %s" % e)


def drop(d, *keys):
    return {k: v for k, v in d.items() if k not in keys}


def short(v):
    return v if isinstance(v, str) else json.dumps(v, sort_keys=True)


# --- one reader per category: {item: value}, a value that is a list is compared line by line ----

def interface(s):
    out = {}
    for l in as_json(s, "link"):
        if not l:
            continue
        d = drop(l, "stats", "stats64", "ifname", "txqlen", "num_tx_queues", "num_rx_queues")
        for info in d.get("linkinfo", {}).values():
            if isinstance(info, dict):
                for k in [k for k in info if "timer" in k]:
                    del info[k]     # bridge timers count down
        out[l["ifname"]] = ["%s=%s" % (k, short(v)) for k, v in sorted(d.items())]
    return out


def address(s):
    out = {}
    for l in as_json(s, "addr"):
        if l:
            out[l["ifname"]] = sorted(short(drop(a, "valid_life_time", "preferred_life_time"))
                                      for a in l.get("addr_info", []))
    return out


def route(s):
    out = {}
    for fam in ("route4", "route6"):
        for r in as_json(s, fam):
            if r.get("type") == "multicast" and r.get("dst", "").startswith("ff"):
                continue
            r = drop(r, "expires", "cache", "used", "error")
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
    for l in section(s, "leases", may_be_empty=True).split("\n"):
        f = l.split()
        if f and f[0] != "duid":
            out["of %s" % f[1]] = "%s name %s client id %s" % (f[2], f[3], f[4])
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


def listener(s):
    out = {}
    for l in section(s, "listen").split("\n"):
        f = l.split()
        if not f or f[0][:3] not in ("tcp", "udp"):
            continue
        port = f[3].rsplit(":", 1)[1]
        who = l.split("/", 1)[1].split()[0] if re.search(r"\d+/\S", l) else "?"
        # a UDP socket of these on an ephemeral port is a query or a connection under way
        if f[0].startswith("udp") and port.isdigit() and int(port) >= 32768 and who in ASKERS:
            continue
        out["%s %s" % (f[0], f[3])] = who
    return out


def sysctl(s):
    out = {}
    for l in section(s, "sysctl").split("\n"):
        k, _, v = l.partition(" = ")
        if not re.search(r"nf_conntrack_count$|\.stable_secret$|random|tcp_fastopen_key|\.route\.flush$", k):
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
            for k in ("mode", "allow-lan", "ipv6", "port", "socks-port", "redir-port", "tproxy-port", "mixed-port"):
                out["%s %s" % (f[0], k)] = short(d.get(k))
    return out


READERS = {"interface": interface, "address": address, "route": route, "policy-rule": policy_rule,
           "nft": nft, "process": process, "lease": lease, "config": config, "file": files,
           "listener": listener, "sysctl": sysctl, "package": package, "clash": clash}


def snapshot(router_text, clients):
    """-> ({category: {item: value}}, {category: reason it could not be read})"""
    data, unread = {}, {}
    secs = sections(router_text)
    if not router_text.rstrip().endswith("=== done"):
        unread["router"] = "collect.sh did not finish"
    for cat in CATEGORIES:
        try:
            data[cat] = READERS[cat](secs)
        except Unread as e:
            unread[cat] = str(e)
        except (KeyError, IndexError, ValueError, TypeError, AttributeError) as e:
            unread[cat] = "cannot be parsed: %s %s" % (type(e).__name__, e)
    for cat, items in clients.get("results", {}).items():
        data.setdefault(cat, {}).update(items)
    for l in clients.get("unread", ["clients.json has no list of unread checks"]):
        unread["clients: " + l] = "could not be checked"
    return data, unread


# --- comparing ---------------------------------------------------------------------------------

def changes(a, b):
    """-> [(category, item, what changed)]"""
    out = []
    for cat in sorted(set(a) | set(b)):
        x, y = a.get(cat, {}), b.get(cat, {})
        for item in sorted(set(x) | set(y)):
            if item not in y:
                out.append((cat, item, "gone (was: %s)" % clip(x[item])))
            elif item not in x:
                out.append((cat, item, "new: %s" % clip(y[item])))
            elif x[item] != y[item]:
                if isinstance(x[item], list):
                    out += [(cat, item, w) for w in line_changes(x[item], y[item], cat == "nft")]
                else:
                    out.append((cat, item, "%s -> %s" % (clip(x[item]), clip(y[item]))))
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
            out += ["%s leaves out the other instances' sources: %s" % ("now" if p == plain(p) else "no longer", clip(plain(p)))
                    for p, q in zip(x[i:j], y[k:n]) if p != q]
        else:
            out += ["removed: " + clip(l) for l in x[i:j]] + ["added: " + clip(l) for l in y[k:n]]
    return out


def clip(v):
    v = "; ".join(v) if isinstance(v, list) else str(v)
    return v if len(v) < 240 else v[:240] + "..."


def rebuilt_tables(before, after):
    """tables that were deleted and made again: harmless to meaning, worth knowing"""
    def read(t):
        return dict(re.findall(r"^table (\S+ \S+).*# handle (\d+)", sections(t).get("nfttables", (1, ""))[1], re.M))
    a, b = read(before), read(after)
    return sorted(t for t in a if t in b and a[t] != b[t])


# --- the long-lived traffic ---------------------------------------------------------------------

def longest_gap(rx, start, end):
    """longest time without an answer inside [start, end], and when it began"""
    inside = [t for t in rx if start < t < end]
    before = [t for t in rx if t <= start]
    points = [max(before) if before else start] + inside + [min([t for t in rx if t >= end] or [end])]
    return max((b - a, a) for a, b in zip(points, points[1:]))


def probe_report(probes, marks, limit):
    """-> ([change], [table line])"""
    out, table = [], []
    op, done = marks["op"], marks["settled"]
    for name, p in sorted(probes.items()):
        rx = sorted(p["rx"])
        quiet, _ = longest_gap(rx, p["start"] + 1, op) if rx else (float("inf"), 0)
        gap, at = longest_gap(rx, op, done) if rx else (float("inf"), op)
        breaks = [b for b in p["breaks"] if op <= b[0]]    # a probe notes one only until it is stopped
        early = [b for b in p["breaks"] if b[0] < op]
        table.append((name, quiet, gap, at - op, p["sent"], len(rx), breaks))
        if not rx or quiet > limit or early:
            out.append(("unread", "probe " + name, "it was not steady before the operation: gap %.2f s, %d breaks" % (quiet, len(early))))
            continue
        if gap > limit:
            end = " and had not come back at the end" if not any(t > at for t in rx) else ""
            out.append(("gap", name, "%.2f s without an answer, from %+.1f s%s" % (gap, at - op, end)))
        if breaks and p["kind"] != "connect":
            out.append(("broken", name, "the connection broke %dx, first at %+.1f s: %s" % (len(breaks), breaks[0][0] - op, breaks[0][1])))
        elif breaks:
            out.append(("broken", name, "%d new connections failed, first at %+.1f s: %s" % (len(breaks), breaks[0][0] - op, breaks[0][1])))
        if len(p["answers"]) > 1:
            out.append(("dns", "answers to the probe " + name, "changed while it ran: " + " | ".join(p["answers"])))
    return out, table


# --- verdict -----------------------------------------------------------------------------------

def patterns(text):
    out = []
    for l in text.split("\n"):
        if l.strip():
            pat, _, why = l.partition("\t")
            out.append((pat, why, re.compile(".*".join(re.escape(x) for x in pat.split("*")) + r"\Z", re.S)))
    return out


def verdict(found, unread, allow, want, known=()):
    """-> (ok, [line])"""
    lines, bad, used, still = [], [], set(), set()
    for cat, item, what in found:
        text = "%s %s" % (cat, item)
        was = [k for k in known if k[2].match(text) or k[2].match("%s: %s" % (text, what))]
        if was:
            still.update(k[0] for k in was)
            lines.append("KNOWN      %s: %s   [%s]" % (text, what, was[0][1].replace("\t", ", ")))
            continue
        hit = next((a for a in allow if a[2].match(text) or a[2].match("%s: %s" % (text, what))), None)
        if hit:
            used.add(hit[0])
            lines.append("expected   %s: %s   [%s]" % (text, what, hit[1]))
        else:
            bad.append((text, what))
    bad += [("unread " + k, v) for k, v in sorted(unread.items())]
    for pat, why, _ in allow:
        if pat not in used:
            lines.append("note       nothing matched the expected change \"%s\" (%s)" % (pat, why))
    gone = ["GONE       the known failure \"%s\" is no longer there (%s)" % (pat, why)
            for pat, why, _ in known if pat not in still and not why.endswith("\tsometimes")]
    if not want:
        lines += ["CHANGED    %s: %s" % b for b in bad] + gone
        return not bad and not gone, lines
    ok = True
    for pat, why, rx in want:
        hits = [b for b in bad if rx.match(b[0])]
        ok &= bool(hits)
        lines += ["caught     %s: %s" % h for h in hits] or ["MISSED     \"%s\" was not found (%s)" % (pat, why)]
    for b in bad:
        if not any(rx.match(b[0]) for _, _, rx in want):
            ok = False
            lines.append("CHANGED    %s: %s   [not what this self-test changed]" % b)
    return ok, lines


def check_shape(data):
    return [("shape " + k, "is \"%s\", a working office has \"%s\"" % (v, rx)) for k, rx, v in
            ((k, rx, data.get(k.split()[0], {}).get(k.split(" ", 1)[1], "not checked")) for k, rx in SHAPE.items())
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
    return read(os.path.join(d, "router.txt")), clients


def main(d, steady_only=False):
    def text(n):
        try:
            with open(os.path.join(d, n)) as f:
                return f.read()
        except OSError:
            return ""
    before, after = load(os.path.join(d, "before")), load(os.path.join(d, "after"))
    a, ua = snapshot(*before)
    b, ub = snapshot(*after)
    unread = {"%s (before)" % k: v for k, v in ua.items()}
    unread.update({"%s (after)" % k: v for k, v in ub.items()})
    # a category that one side could not read is reported as unread, not as all gone or new
    for cat in CATEGORIES:
        if cat in ua or cat in ub:
            a.pop(cat, None), b.pop(cat, None)
    found = [] if ua else check_shape(a)
    for k, v in a.get("clash", {}).items():
        if k.endswith(" API") and v != "disabled":
            unread["clash %s (before)" % k] = v
    found = [(t.split(" ", 1)[0], t.split(" ", 1)[1], w) for t, w in found] + changes(a, b)
    table = []
    if not steady_only:
        try:
            probes = {}
            for p in sorted(glob.glob(os.path.join(d, "probes", "*.json"))):
                with open(p) as f:
                    probes.update(json.load(f))
            marks = json.loads(text("marks"))
            from probes import PROBES
            for n in PROBES:
                if n not in probes:
                    unread["probe " + n] = "it left no result"
            more, table = probe_report(probes, marks, GAP_LIMIT)
            found += more
            if marks.get("rc"):
                found.append(("operation", "status", "it failed (rc=%s)" % marks["rc"]))
        except (ValueError, KeyError) as e:
            unread["probes"] = "no readable result: %s %s" % (type(e).__name__, e)
    ok, lines = verdict(found, unread, patterns(text("allow")), patterns(text("want")), patterns(text("known")))
    print("\n".join(lines))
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
        ", %d known (%s)" % (n["KNOWN"], ", ".join(sorted({w.split()[0] for _, w, _ in patterns(text("known"))})))
        if text("known") else ""))
    return 0 if ok else 1


if __name__ == "__main__":
    sys.exit(main(sys.argv[1], "--steady" in sys.argv[2:]))
