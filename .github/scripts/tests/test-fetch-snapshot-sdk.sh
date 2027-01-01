#!/usr/bin/env bash
# Tests for fetch-snapshot-sdk.sh (TXE-13745): file:// mirrors, a throwaway signing key and a
# local server that trickles. No outside network. Needs gpg, python3, sha256sum.
#   bash .github/scripts/tests/test-fetch-snapshot-sdk.sh
set -uo pipefail

HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
SCRIPT=${SCRIPT:-$HERE/../fetch-snapshot-sdk.sh}
T=$(mktemp -d)
SERVER=
trap '[ -z "$SERVER" ] || kill "$SERVER"; gpgconf --homedir "$T/g" --kill all; rm -rf "$T"' EXIT
NAME=openwrt-sdk-x86-64_gcc-1_musl.Linux-x86_64.tar.zst
FAILED=0

mkdir -m 700 "$T/g"
GPG=(gpg --homedir "$T/g" --batch --quiet --pinentry-mode loopback --passphrase '')
"${GPG[@]}" --faked-system-time 20200101T000000 --quick-gen-key good ed25519 sign never 2>/dev/null
"${GPG[@]}" --quick-gen-key evil ed25519 sign never 2>/dev/null
"${GPG[@]}" --armor --export good >"$T/good.asc"

mirror() {   # mirror <name> <signer> <content> [gpg option...]: a mirror with a signed index
  local d=$T/$1/snapshots/targets/x86/64
  mkdir -p "$d"
  echo "$3" >"$d/$NAME"
  (cd "$d" && sha256sum --binary "$NAME" >sha256sums)
  "${GPG[@]}" "${@:4}" -u "$2" --armor --detach-sign -o "$d/sha256sums.asc" "$d/sha256sums"
}
sdk() { echo "$T/$1/snapshots/targets/x86/64/$NAME"; }

check() {   # check <test> <exit status> <text in the output> <content of the SDK or -> <mirror...>
  local test=$1 want=$2 text=$3 content=$4 out status
  shift 4
  rm -f "$T/out"
  out=$(SDK_MIRRORS="$*" SDK_KEY="$T/good.asc" SDK_SPEED_TIME=2 SDK_BUDGET="${BUDGET:-30}" bash "$SCRIPT" "$T/out" 2>&1)
  status=$?
  if [ "$status" = "$want" ] && [[ $out == *"$text"* ]] &&
    { if [ "$content" = - ]; then [ ! -e "$T/out" ]; else [ "$(cat "$T/out")" = "$content" ]; fi; }; then
    echo "ok   $test"
  else
    echo "FAIL $test: exit $status, want $want and \"$text\""
    printf '     %s\n' "${out//$'\n'/$'\n'     }"
    FAILED=1
  fi
}

mirror today good today
mirror yesterday good yesterday
mirror wrong good right; echo tampered >"$(sdk wrong)"
mirror forged evil forged
mirror old good old --faked-system-time 20200201T000000
mirror edited good edited; echo >>"$T/edited/snapshots/targets/x86/64/sha256sums"
mirror nosdk good x; rm "$(sdk nosdk)"

# A server that answers and then sends 10 bytes a second
cat >"$T/slow.py" <<'P'
import http.server, sys, time
class H(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        self.send_response(200); self.send_header("Content-Length", "100000"); self.end_headers()
        try:
            while True: self.wfile.write(b"x" * 10); time.sleep(1)
        except OSError: pass
    def log_message(self, *a): pass
s = http.server.ThreadingHTTPServer(("127.0.0.1", 0), H)
open(sys.argv[1], "w").write(str(s.server_port)); s.serve_forever()
P
python3 -I "$T/slow.py" "$T/port" &
SERVER=$!
for _ in $(seq 50); do [ -s "$T/port" ] && break; sleep 0.1; done
SLOW=http://127.0.0.1:$(cat "$T/port")

check "the right checksum passes" 0 "matches the signed index" today "file://$T/today"
check "a wrong checksum fails, without trying on" 1 "::error::checksum mismatch" - "file://$T/wrong" "file://$T/today"
check "a mirror that lags is used with its own index" 0 "matches the signed index" yesterday "file://$T/yesterday" "file://$T/today"
check "another key's signature is skipped" 0 "does not carry OpenWrt's signature" today "file://$T/forged" "file://$T/today"
check "an edited index is skipped" 0 "does not carry OpenWrt's signature" today "file://$T/edited" "file://$T/today"
check "an old snapshot is skipped" 0 "signed more than 14 days ago" today "file://$T/old" "file://$T/today"
check "a missing SDK or mirror is skipped" 0 "matches the signed index" today "file://$T/none" "file://$T/nosdk" "file://$T/today"
check "a slow mirror is skipped" 0 "Operation too slow" today "$SLOW" "file://$T/today"
check "no usable mirror fails" 1 "::error::no usable OpenWrt mirror" - "file://$T/none" "file://$T/forged"
BUDGET=1 check "the time budget ends the job" 1 "::error::no OpenWrt mirror gave the snapshot SDK within 1 seconds" - "$SLOW" "file://$T/today"
exit "$FAILED"
