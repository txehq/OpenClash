#!/bin/sh
# version-scheme.sh: how the package managers and OpenClash order this fork's versions (TXE-12064).
# On the router (opkg): opkg compare-versions, and version_compare from the installed
# openclash_update.sh with each of its two paths (sort -V, and the awk fallback for a busybox
# without sort -V). With apk on the PATH (an apk system, or alpine:edge), apk version -t too.
# Prints one line per pair and comparator, then FAIL lines for every answer that is not the one
# docs/releases.md relies on; exit 1 if there is any.
UPDATE_SH=${UPDATE_SH:-/usr/share/openclash/openclash_update.sh}
fails=0

# want: < (left older), > (left newer), = ; pairs: left right want
PAIRS="
0.48.002 0.48.002_p1 <
0.48.002_p1 0.48.002_p2 <
0.48.002_p9 0.48.002_p10 <
0.48.002_p1 0.48.003 <
0.48.003 0.48.003_p1 <
0.48.002_p1 0.48.002_p1 =
0.48.022 0.48.002_p1 >
"

if [ -f "$UPDATE_SH" ]; then
	sed -n '/^version_compare()/,/^}/p' "$UPDATE_SH" > /tmp/vs-vc.sh
	. /tmp/vs-vc.sh
fi

# vc_older <a> <b>: the updater's answer to "is a older than b, offer b"
vc_answer() {
	if version_compare "$1" "$2"; then echo "<"; elif version_compare "$2" "$1"; then echo ">"; else echo "="; fi
}

check() { # comparator left right want got
	printf '%-22s %-14s %s %-14s want %s\n' "$1" "$2" "$5" "$3" "$4"
	[ "$4" = "$5" ] || { echo "FAIL $1: $2 vs $3 gave $5, want $4"; fails=$((fails + 1)); }
}

echo "$PAIRS" | while read -r a b want; do
	[ -n "$a" ] || continue
	if command -v opkg >/dev/null 2>&1; then
		if opkg compare-versions "$a" '<<' "$b"; then got="<"; elif opkg compare-versions "$a" '>>' "$b"; then got=">"; else got="="; fi
		check "opkg compare-versions" "$a" "$b" "$want" "$got"
	fi
	if command -v apk >/dev/null 2>&1; then
		check "apk version -t" "$a" "$b" "$want" "$(apk version -t "$a" "$b")"
	fi
	if command -v version_compare >/dev/null 2>&1; then
		for pm in opkg apk none; do
			command -v "$pm" >/dev/null 2>&1 || [ "$pm" = none ] || continue
			PKG_TYPE=$pm
			check "version_compare($pm)" "$a" "$b" "$want" "$(vc_answer "$a" "$b")"
		done
		# the last fallback (no package manager, a sort without -V): it orders _p9 after _p10,
		# so it is shown, not relied on; PKG_TYPE is always opkg or apk on a router
		PKG_TYPE=none
		sort() { if [ "$1" = "-V" ]; then return 1; fi; command sort "$@"; }
		printf '%-22s %-14s %s %-14s (not relied on)\n' "version_compare(awk)" "$a" "$(vc_answer "$a" "$b")" "$b"
		unset -f sort
	fi
done > /tmp/vs.out
cat /tmp/vs.out
grep -q '^FAIL' /tmp/vs.out && exit 1
exit 0
