#!/bin/sh
# curl-stub.sh: a stand-in for curl on the test router (TXE-12064). It writes every URL it is
# asked for to $STUB_LOG and answers from local files instead of the network:
#   .../version              -> "v$STUB_VER" (the release's version file)
#   .../releases.atom        -> one release entry, tag v$STUB_VER
#   .../commits/*.atom       -> one commit entry (upstream's package-branch feed)
#   .../SHA256SUMS           -> $STUB_SUMS
#   *.ipk / *.apk            -> $STUB_PKG
#   anything else            -> exit 22 (HTTP error), nothing written
# It understands the options the OpenClash scripts pass: -o <file>, -D <file>, -w <format>.
out=""
hdr=""
wfmt=""
url=""
while [ $# -gt 0 ]; do
	case "$1" in
		-o) out=$2; shift ;;
		-D) hdr=$2; shift ;;
		-w) wfmt=$2; shift ;;
		-H|-m|--connect-timeout|--speed-time|--speed-limit|--retry|-A|--user-agent|-x|-u|-e) shift ;;
		http://*|https://*) url=$1 ;;
	esac
	shift
done
echo "$url" >> "${STUB_LOG:-/tmp/curl-stub.log}"

body=""
case "$url" in
	*/SHA256SUMS) body=$STUB_SUMS ;;
	*.ipk|*.apk) body=$STUB_PKG ;;
	*/releases.atom)
		printf '<feed><entry><id>tag:github.com,2008:Repository/1/v%s</id><updated>2026-12-18T00:00:00Z</updated><link rel="alternate" type="text/html" href="https://github.com/txehq/OpenClash/releases/tag/v%s"/><title>v%s</title></entry></feed>\n' "$STUB_VER" "$STUB_VER" "$STUB_VER" > /tmp/curl-stub.body
		body=/tmp/curl-stub.body ;;
	*/commits/*.atom)
		printf '<feed><entry><id>tag:github.com,2008:Grit::Commit/0123456789abcdef0123456789abcdef01234567</id><updated>2026-12-18T00:00:00Z</updated><title>Auto Release: v%s</title></entry></feed>\n' "$STUB_VER" > /tmp/curl-stub.body
		body=/tmp/curl-stub.body ;;
	*/version)
		printf 'v%s\nhttps://img.shields.io/badge/New Release-v%s-orange.svg\n' "$STUB_VER" "$STUB_VER" > /tmp/curl-stub.body
		body=/tmp/curl-stub.body ;;
esac

if [ -z "$body" ] || [ ! -f "$body" ]; then
	[ -n "$hdr" ] && printf 'HTTP/1.1 404 Not Found\r\n\r\n' > "$hdr"
	[ -n "$wfmt" ] && printf '\n404 0.010'
	exit 22
fi
[ -n "$hdr" ] && printf 'HTTP/1.1 200 OK\r\n\r\n' > "$hdr"
if [ -n "$out" ]; then
	cat "$body" > "$out"
else
	cat "$body"
fi
[ -n "$wfmt" ] && printf '\n200 0.010'
exit 0
