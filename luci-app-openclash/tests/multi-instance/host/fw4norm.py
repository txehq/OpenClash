#!/usr/bin/env python3
"""fw4norm.py <nft -s list table inet fw4 output>: the table in a canonical form (TXE-12019).
Set, map and chain blocks are sorted by kind and name, which nft lists in creation order;
everything inside a block, the rule order of a chain included, is kept."""
import sys

blocks, cur, head = [], None, []
for line in open(sys.argv[1]):
    if line.startswith("\t") and not line.startswith("\t\t") and line.strip().endswith("{"):
        kind, name = line.split()[:2]
        cur = [(kind, name), [line]]
    elif cur is not None:
        if line.rstrip("\n") == "\t}":
            cur[1].append(line)
            blocks.append(cur)
            cur = None
        elif line.strip():
            cur[1].append(line)
    elif line.strip() and line.strip() != "}":
        head.append(line)
sys.stdout.write("".join(head))
for key, lines in sorted(blocks, key=lambda b: b[0]):
    sys.stdout.write("".join(lines))
