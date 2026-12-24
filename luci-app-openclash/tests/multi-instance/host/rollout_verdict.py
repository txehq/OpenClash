#!/usr/bin/env python3
"""rollout_verdict.py <rollout log> <hot|plain>: the checks of a rollout.sh run (TXE-12963).
Prints one "VERDICT PASS|FAIL <check>: <detail>" line per check, then "ROLLOUT PASS" (exit 0) or
"ROLLOUT FAIL" (exit 1). A check whose line is missing from the log fails."""
import json
import re
import sys

log, mode = open(sys.argv[1], errors="replace").read(), sys.argv[2]
fails = 0


def verdict(ok, name, detail):
    global fails
    print("VERDICT %s %s: %s" % ("PASS" if ok else "FAIL", name, detail))
    fails += 0 if ok else 1


# the state blocks: "== <name>" then state.sh's line, check-ranges, the cont line
blocks = {}
for m in re.finditer(r"^== (.+?)\n(.*?)(?=^== |^-- |\Z)", log, re.M | re.S):
    blocks[m.group(1).strip()] = m.group(2)
order = ["before: stock running", "a) after hot install", "b) instance 2 running", "c) 10.50.0.0/24 live",
         "c2) 10.60.0.0/24 through LuCI", "d) instance 2 removed"]
st = {}
for name in order:
    b = blocks.get(name)
    m = b and re.search(r"pid1=(\d*) rules1=(\d+) sig1=(\w+)", b)
    st[name] = m.groups() if m else None
missing = [n for n in order if not st[n]]
verdict(not missing, "state lines", "missing: %s" % missing if missing else "%d steps" % len(order))

steps = order if mode == "hot" else order[1:]
pids = [st[n][0] for n in steps if st[n]]
verdict(len(pids) == len(steps) and pids[0] != "" and len(set(pids)) == 1, "instance 1 core pid kept",
        " -> ".join(p or "none" for p in pids))
after = order[1:]
sigs = ["%s/%s" % (st[n][1], st[n][2]) for n in after if st[n]]
verdict(len(sigs) == len(after) and len(set(sigs)) == 1, "instance 1 rules unchanged (rules1/sig1, steps a-d)",
        " -> ".join(sigs))
bad = [n for n in after if blocks.get(n) is not None and "check-ranges-rc=" in blocks[n]]
verdict(not bad and not missing, "check-ranges clean after every step a-d", "failed in: %s" % bad if bad else "ok")

if mode == "hot":
    verdict("hot install: done, every core kept its pid and its open files" in log, "hot install helper",
            (re.findall(r"^hot install: (?:running cores|done).*$", log, re.M) or ["no hot install line"])[-1])

for tag, exit_ip in (("b-instance2", "127.0.0.3"), ("c-instance2", "127.0.0.3"), ("d-instance1", "127.0.0.2")):
    m = re.search(r"^\[ocB\] http -> (.*/%s)$" % tag, log, re.M)
    verdict(bool(m) and m.group(1).startswith("exit=%s " % exit_ip), "client ocB %s via exit %s" % (tag, exit_ip),
            m.group(1) if m else "no answer line")

# apply_unchecked answers 204 No Content on success
m = re.search(r"^apply: (\S+)", log, re.M)
mem = re.findall(r"^c2-member: 10\.60\.0\.1 (in|missing from) (\S+)$", log, re.M)
ok = bool(m) and m.group(1) in ("200", "204") and sorted(mem) == [("in", "oc2_openclash_src"), ("in", "openclash_excl")]
verdict(ok, "LuCI Save & Apply (c2): 10.60.0.0/24 served by instance 2, excluded from instance 1",
        "apply=%s %s" % (m.group(1) if m else None, ", ".join("%s %s" % x for x in mem) or "no membership lines"))

m = re.search(r"^cont: (.*)$", log[log.rfind("== end"):], re.M) if "== end" in log else None
c = dict(kv.split("=", 1) for kv in m.group(1).split() if "=" in kv) if m else {}
ok = bool(c) and c.get("tcp_resets") == "0" and c.get("udp_lost") == "0" and int(c.get("ticks", 0)) > 0 \
    and int(c.get("udp_sent", 0)) > 0 and c.get("exits") == "['127.0.0.2']"
verdict(ok, "continuity through instance 1 (0 TCP resets, 0 UDP lost, exit-A only)", m.group(1) if m else "no end line")

tail = log[log.find("-- e)"):] if "-- e)" in log else ""
verdict("check-ranges-rc=0" in tail, "check-ranges after the fw4 reload", "rc=0" if "check-ranges-rc=0" in tail else "not 0 or missing")
verdict("fw4 table identical after the reload" in tail, "fw4 table identical after a full reload",
        "identical" if "fw4 table identical" in tail else "differs or missing")

print("ROLLOUT %s (%d failed)" % ("FAIL" if fails else "PASS", fails))
sys.exit(1 if fails else 0)
