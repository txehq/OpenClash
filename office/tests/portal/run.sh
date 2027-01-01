#!/bin/bash
# run.sh <directory with oc-officed-fake, oc-office and oc-portal>: the portal with a real
# Keycloak and the daemon on a pretend router, for work on the pages and for TestKeycloak. Needs
# Docker and openssl. It stays until Ctrl-C, and then removes what it made.
#
# Open https://portal.localhost:19443 and sign in as alex, blake or stranger, password
# "test-only". The pretend router is the file world.json in the directory it prints.
#   OC_KEYCLOAK_NAME  container name (default oc-portal-keycloak)
set -euo pipefail
BIN=$(cd "$1" && pwd)
HERE=$(cd "$(dirname "$0")" && pwd)
NAME=${OC_KEYCLOAK_NAME:-oc-portal-keycloak}
ISSUER=http://127.0.0.1:18080/realms/office
T=$(mktemp -d)
C=
cleanup() {
   trap - EXIT
   [ -z "$C" ] || docker rm -f "$C" >/dev/null 2>&1 || true # only the one this run made
   jobs -p | xargs -r kill 2>/dev/null || true
   rm -rf "${T:?}"
}
trap cleanup EXIT
trap 'exit 0' INT TERM
C=$(docker run -d --rm --name "$NAME" -p 127.0.0.1:18080:8080 -v "$HERE/realm.json:/opt/keycloak/data/import/realm.json:ro" \
   quay.io/keycloak/keycloak:26.4 start-dev --import-realm)
mkdir "$T/certs"
openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -days 2 -subj /CN=portal.localhost \
   -addext subjectAltName=DNS:portal.localhost -keyout "$T/certs/key.pem" -out "$T/certs/cert.pem" 2>/dev/null
cat > "$T/config" <<EOT
config office 'office'
	option enabled '1'
	option issuer '$ISSUER'
	option client_id 'office-portal'
	option portal_host 'portal.localhost'
config portal 'portal'
	option enabled '1'
	option port '19444'
	option http_port '19081'
	option certificate '$T/certs/cert.pem'
	option key '$T/certs/key.pem'
	list listen '127.0.0.1:19443'
	list listen_http '127.0.0.1:19080'
EOT
echo "files: $T"
OC_FAKE_WORLD=$T/world.json "$BIN/oc-officed-fake" -config "$T/config" -state "$T/state" -run "$T/run" 2> "$T/daemon.log" &
"$BIN/oc-portal" -config "$T/config" -run "$T/run" -origin https://portal.localhost:19443 2> "$T/portal.log" &
for _ in $(seq 120); do curl -fs "$ISSUER/.well-known/openid-configuration" -o /dev/null && break; sleep 0.5; done
curl -fsS "$ISSUER/.well-known/openid-configuration" -o /dev/null
for n in Alex Blake; do
   echo "https://sub.example.net/$n" | "$BIN/oc-office" -run "$T/run" -wait add "$n Example" "$(tr '[:upper:]' '[:lower:]' <<< "$n")@example.com" >/dev/null
done
echo ready
wait
