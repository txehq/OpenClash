#!/usr/bin/env bash
# fetch-snapshot-sdk.sh <output file>: download OpenWrt's x86/64 snapshot SDK from the first
# mirror that is fast enough, and check it (TXE-13745).
#
# The snapshot changes daily and mirrors lag, so the SDK's name and sha256 come from the index
# (sha256sums) of the same mirror. That index is trusted only with OpenWrt's own signature on
# it, checked against openwrt-snapshot-key.asc (github.com/openwrt/keyring,
# gpg/0x1D53D1877742E911.asc), and only when it was signed in the last MAX_AGE_DAYS days.
#
# A mirror that is slow, down, stale or badly signed is skipped. An SDK that does not match
# the signed sha256 fails at once. Needs curl, gpg, gpgv and sha256sum.
set -euo pipefail

OUT=$1
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
MIRRORS=${SDK_MIRRORS:-https://downloads.openwrt.org https://downloads.cdn.openwrt.org https://mirror.berlin.freifunk.net/downloads.openwrt.org https://mirrors.ustc.edu.cn/openwrt}
KEY=${SDK_KEY:-$HERE/openwrt-snapshot-key.asc}
# bytes/s a mirror must keep up over SPEED_TIME seconds: first the fast ones, then any usable one
MIN_SPEEDS=${SDK_MIN_SPEEDS:-2000000 500000}
SPEED_TIME=${SDK_SPEED_TIME:-15}
BUDGET=${SDK_BUDGET:-1500}   # seconds for everything
MAX_AGE_DAYS=14
DIR=snapshots/targets/x86/64

T=$(mktemp -d)
trap 'rm -rf "$T"' EXIT
mkdir -m 700 "$T/gpg"
gpg --homedir "$T/gpg" --batch --quiet --dearmor -o "$T/key.gpg" <"$KEY"

fetch() {   # fetch <url> <file> <bytes/s>
  local left=$((BUDGET - SECONDS))
  [ "$left" -gt 0 ] || return 1
  curl -fSL --no-progress-meter --connect-timeout 15 --max-time "$left" \
    --speed-limit "$3" --speed-time "$SPEED_TIME" -o "$2" "$1"
}

try() {   # try <mirror> <bytes/s>: 0 = $OUT is the checked SDK, 1 = try the next mirror
  local base=$1/$DIR signed sum name start=$SECONDS
  fetch "$base/sha256sums.asc" "$T/index.asc" "$2" && fetch "$base/sha256sums" "$T/index" "$2" || return 1
  if ! gpgv --homedir "$T/gpg" --keyring "$T/key.gpg" --status-fd 1 "$T/index.asc" "$T/index" >"$T/status" 2>"$T/gpgv.log"; then
    cat "$T/gpgv.log"
    echo "skipped: its index does not carry OpenWrt's signature"
    return 1
  fi
  signed=$(awk '$2 == "VALIDSIG" { print $5 }' "$T/status")
  if [ $(($(date +%s) - signed)) -gt $((MAX_AGE_DAYS * 86400)) ]; then
    echo "skipped: its snapshot was signed more than $MAX_AGE_DAYS days ago"
    return 1
  fi
  read -r sum name < <(awk '$2 ~ /^\*openwrt-sdk-x86-64_[A-Za-z0-9._-]+\.tar\.zst$/ { print $1, substr($2, 2); exit }' "$T/index") || true
  if [ -z "${name:-}" ]; then
    echo "skipped: its index lists no x86/64 SDK"
    return 1
  fi
  start=$SECONDS
  fetch "$base/$name" "$OUT" "$2" || return 1
  if ! echo "$sum  $OUT" | sha256sum -c - >/dev/null 2>&1; then
    echo "::error::checksum mismatch: $name from $1 is $(sha256sum "$OUT" | cut -d' ' -f1), OpenWrt's signed index says $sum"
    rm -f "$OUT"
    exit 1
  fi
  echo "$name from $1: $(wc -c <"$OUT") bytes in $((SECONDS - start)) s, sha256 $sum matches the signed index"
}

for speed in $MIN_SPEEDS; do
  for mirror in $MIRRORS; do
    echo "trying $mirror (at least $speed bytes/s)"
    if try "$mirror" "$speed"; then exit 0; fi
    rm -f "$OUT"
    if [ "$SECONDS" -ge "$BUDGET" ]; then
      echo "::error::no OpenWrt mirror gave the snapshot SDK within $BUDGET seconds"
      exit 1
    fi
  done
done
echo "::error::no usable OpenWrt mirror for the snapshot SDK: each was down, slow, stale or badly signed (see above)"
exit 1
