#!/usr/bin/env python3
"""Fail when a workflow that is not this fork's own could run in this fork (TXE-12070).

Every upstream workflow (vernesong/OpenClash) must be guarded, job by job, so that it runs
only in upstream's repository. A job counts as guarded when:

  - its `if:` has `github.repository == 'vernesong/OpenClash'` as one of its top-level
    `&&` terms, with no top-level `||`; or
  - it has `needs:`, every job it needs is guarded, and its `if:` (if any) does not call
    always(), failure(), cancelled() or success(): a job whose needs were skipped is then
    skipped too.

This fork's own workflows are listed in OURS and are not checked. A new workflow of ours
must be added there, so the check fails loudly until someone decides which kind it is.

Usage: check-workflow-guards.py [workflow-dir]    (default .github/workflows)
Exit 0: every other workflow is guarded. Exit 1: one is not (each reason is printed).
Exit 2: a file could not be read. Needs `yq` (mikefarah, v4) on PATH; GitHub's ubuntu
runners have it.
"""
import json
import os
import re
import subprocess
import sys

OURS = {
    "txe_office.yml",
    "txe_package.yml",
    "txe_upstream_sync.yml",
    "txe_workflow_guard.yml",
}
GUARD = "github.repository=='vernesong/OpenClash'"
# GitHub expressions ignore case. success() is listed too, to stay on the safe side.
STATUS_FUNCTIONS = re.compile(r"\b(always|failure|cancelled|success)\s*\(", re.IGNORECASE)


def strip_ws(expr):
    """Remove whitespace outside string literals; normalise "..." literals to '...'."""
    out, i = [], 0
    while i < len(expr):
        c = expr[i]
        if c in "'\"":
            j = expr.find(c, i + 1)
            if j < 0:
                raise ValueError("unterminated string in expression: " + expr)
            out.append("'" + expr[i + 1:j] + "'")
            i = j + 1
        elif c.isspace():
            i += 1
        else:
            out.append(c)
            i += 1
    return "".join(out)


def split_top(expr, op):
    """Split a whitespace-free expression on op at parenthesis depth 0, outside strings."""
    parts, depth, start, i = [], 0, 0, 0
    while i < len(expr):
        c = expr[i]
        if c == "'":
            i = expr.index("'", i + 1) + 1
            continue
        if c == "(":
            depth += 1
        elif c == ")":
            depth -= 1
        elif depth == 0 and expr.startswith(op, i):
            parts.append(expr[start:i])
            i += len(op)
            start = i
            continue
        i += 1
    parts.append(expr[start:])
    return parts


def unwrap(expr):
    """Strip ${{ }} and redundant outer parentheses."""
    expr = expr.strip()
    if expr.startswith("${{") and expr.endswith("}}"):
        expr = expr[3:-2]
    expr = strip_ws(expr)
    while expr.startswith("(") and matching_paren(expr) == len(expr) - 1:
        expr = expr[1:-1]
    return expr


def matching_paren(expr):
    """Index of the parenthesis that closes expr[0], outside strings; -1 if none."""
    depth, i = 0, 0
    while i < len(expr):
        c = expr[i]
        if c == "'":
            i = expr.index("'", i + 1) + 1
            continue
        if c == "(":
            depth += 1
        elif c == ")":
            depth -= 1
            if depth == 0:
                return i
        i += 1
    return -1


def has_direct_guard(cond):
    # One plain expression, or exactly one ${{ }} around all of it, with nothing outside it:
    # GitHub treats any other value with ${{ }} in it (" ${{ x }}", a block scalar's trailing
    # newline) as a string template, and a non-empty string is true. So it is not a guard.
    if "${{" in cond or "}}" in cond:
        if not (cond.startswith("${{") and cond.endswith("}}")
                and cond.count("${{") == 1 and cond.count("}}") == 1):
            return False
    expr = unwrap(cond)
    if len(split_top(expr, "||")) != 1:
        return False
    return any(unwrap(term) == GUARD for term in split_top(expr, "&&"))


def check_file(path):
    """Return a list of problems in one workflow file."""
    try:
        raw = subprocess.run(
            ["yq", "-o=json", ".", path], check=True, capture_output=True, text=True
        ).stdout
        doc = json.loads(raw)
    except (subprocess.CalledProcessError, ValueError) as err:
        raise RuntimeError(f"{path}: cannot parse: {err}") from err
    jobs = (doc or {}).get("jobs") if isinstance(doc, dict) else None
    if not isinstance(jobs, dict) or not jobs:
        return [f"{path}: no jobs found, so no job is guarded"]

    memo = {}

    def guarded(name, seen=()):
        if name in memo:
            return memo[name]
        if name in seen or name not in jobs:
            return False
        job = jobs[name] if isinstance(jobs[name], dict) else {}
        cond = job.get("if")
        cond = "" if cond is None else str(cond)
        if cond and has_direct_guard(cond):
            memo[name] = True
            return True
        needs = job.get("needs")
        needs = [needs] if isinstance(needs, str) else (needs or [])
        ok = (
            bool(needs)
            and not STATUS_FUNCTIONS.search(cond)
            and all(guarded(n, seen + (name,)) for n in needs)
        )
        memo[name] = ok
        return ok

    problems = []
    for name in jobs:
        if not guarded(name):
            problems.append(
                f"{path}: job '{name}' can run in this fork: give it "
                f"`if: github.repository == 'vernesong/OpenClash'` (TXE-12070)"
            )
    return problems


def main(argv):
    wf_dir = argv[1] if len(argv) > 1 else ".github/workflows"
    if not os.path.isdir(wf_dir):
        print(f"check-workflow-guards: no directory {wf_dir}", file=sys.stderr)
        return 2
    files = sorted(
        f for f in os.listdir(wf_dir) if f.endswith((".yml", ".yaml"))
    )
    problems, checked = [], 0
    for name in files:
        if name in OURS:
            continue
        checked += 1
        try:
            problems += check_file(os.path.join(wf_dir, name))
        except RuntimeError as err:
            print(f"check-workflow-guards: {err}", file=sys.stderr)
            return 2
    for p in problems:
        print(p)
    if problems:
        print(f"check-workflow-guards: {len(problems)} unguarded job(s) in {wf_dir}")
        return 1
    print(f"check-workflow-guards: {checked} upstream workflow(s) in {wf_dir}, every job guarded")
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
