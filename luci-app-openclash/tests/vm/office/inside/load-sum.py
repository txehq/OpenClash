#!/usr/bin/env python3
"""load-sum.py <directory>: the numbers of one load (router/load.sh) as lines "<phase>: ..." """
import glob
import json
import os
import re
import sys

d = sys.argv[1]


def pct(v, q):
    v = sorted(v)
    return v[min(len(v) - 1, int(len(v) * q))] * 1000 if v else float("nan")


for phase in ("frame", "idle", "load", "most"):
    for who in ("laptop", "lab", "eng"):
        r = [json.load(open(f)) for f in glob.glob("%s/%s.%s*.json" % (d, phase, who))]
        if not r:
            continue
        v, bad = sum((x["first"] for x in r), []), sum((x["failed"] for x in r), [])
        print("%s: %-6s x%-2d first byte median %.1f ms, 99%% %.1f ms, longest %.1f ms; %d asked, %d failed%s; %.1f Mbit/s each way" % (
            phase, who, len(r), pct(v, .5), pct(v, .99), pct(v, 1), len(v) + len(bad), len(bad), " (%s)" % sorted(set(bad))[:3] if bad else "",
            sum(x["bytes"] * 8 / x["seconds"] / 1e6 for x in r)))
    rows = [l.split() for l in open("%s/%s.router" % (d, phase))] if os.path.exists("%s/%s.router" % (d, phase)) else []
    if len(rows) > 1:
        # seconds, busy and all jiffies, MiB available, entries, KiB of / and /tmp, MiB of the office's core, of the engineers' cores, how many
        a = [[float(x) for x in r] for r in rows]
        busy = (a[-1][1] - a[0][1]) / (a[-1][2] - a[0][2]) * 100
        print("%s: router CPU %.0f%% of all, memory available %d to %d MiB, connection table up to %d, / %d KiB used, /tmp %d KiB used, "
              "office's core %d MiB, engineers' cores %s" % (phase, busy, min(r[3] for r in a), max(r[3] for r in a), max(r[4] for r in a),
              a[-1][5], a[-1][6], max(r[7] for r in a), "%d MiB each, %d of them" % (max(r[8] / r[9] for r in a), a[-1][9]) if a[-1][9] else "none"))
