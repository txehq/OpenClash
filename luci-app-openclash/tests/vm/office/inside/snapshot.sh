#!/bin/bash
# snapshot.sh <dir>: one snapshot of the office (TXE-13741): clients.json (what the clients see,
# leases renewed first) and router.txt (collect.sh's output). A failure leaves the file short or
# missing, and compare.py fails on that.
mkdir -p "$1"
clients.py "$1/clients.json" || echo "clients.py failed"
/src/vm/inside/vmssh "sh -s" < /src/vm/office/inside/collect.sh > "$1/router.txt" || echo "collect.sh failed"
