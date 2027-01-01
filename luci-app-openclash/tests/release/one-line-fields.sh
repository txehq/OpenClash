#!/bin/sh
# one-line-fields.sh: "Read Config" writes each value of a profile as one value (TXE-13768).
# Reads a made-up profile into the settings of an instance number nobody has, with the installed
# uci.rb. A name or another field of one line must have no line break, a certificate must keep
# its own, quotes must stay, and the other sections must not change. Then writes the settings
# back into the profile. Prints PASS or FAIL per check, then DONE fails=<n>; exit 1 if any.
SHARE=${SHARE:-/usr/share/openclash}
OC_UCI=openclash_13768
export OC_UCI
D=/tmp/one-line-fields
S=/etc/config/$OC_UCI
fails=0
rm -rf "$D"
mkdir -p "$D"
trap 'rm -rf "$D" "$S" "$S.bak" "/tmp/.uci/$OC_UCI" "/tmp/${OC_UCI}.log" "/tmp/${OC_UCI}_start.log"' EXIT

cat > "$S" <<'E'

config openclash 'config'
	option enable '0'

config authentication
	option username 'test'
	option note 'two
lines, it'\''s one value'

E
cat > "$D/plain.yaml" <<'E'
proxies:
  - {name: n1, type: ss, server: 192.0.2.1, port: 8388, cipher: aes-128-gcm, password: "a:b#c", udp: true, mtu-x: 1400}
  - {name: "🇭🇰 HK 01", type: trojan, server: node.example.com, port: 443, password: test, alpn: [h2, http/1.1]}
proxy-providers:
  p1: {type: http, url: "https://example.com/?a=b&c=d", path: ./p1.yaml, interval: 3600, health-check: {enable: true, url: "http://example.com/204", interval: 300}}
proxy-groups:
  - {name: G, type: select, proxies: [n1, DIRECT, "🇭🇰 HK 01"], use: [p1]}
E
cat > "$D/long.yaml" <<'E'
proxies:
  - name: "two\nlines"
    type: trojan
    server: node1.example.com
    port: 443
    password: "pass\r\nword"
    sni: "a\0b"
    certificate: |
      -----BEGIN TEST-----
      it's "one" \ value
      -----END TEST-----
  - {name: "it's \"quoted\"", type: trojan, server: node2.example.com, port: 443, password: 'back\'}
  - {name: last, type: trojan, server: node3.example.com, port: 443, password: test}
proxy-providers:
  "my\nprovider": {type: http, url: "https://example.com/a\nb", path: ./p.yaml, interval: 3600, health-check: {enable: true, url: "http://example.com/204", interval: 300}}
proxy-groups:
  - {name: "it's\nG", type: select, proxies: ["two\nlines", "it's \"quoted\"", "G\n2"], use: ["my\nprovider"]}
  - {name: "G\n2", type: select, proxies: [last]}
E

# check <name> <want> <got>
check() {
   if [ "$2" = "$3" ]; then echo "PASS $1"
   else echo "FAIL $1"; echo "  want: $2"; echo "  got:  $3"; fails=$((fails + 1)); fi
}
run() { ruby -ryaml -rYAML -I "$SHARE" -E UTF-8 -e "require 'uci'; $1" "$2" > "$D/out" 2>&1 || { echo "FAIL the script ended with an error"; cat "$D/out"; fails=$((fails + 1)); }; }
import() { run 'f = UCI.import_groups(ARGV[0], "t.yaml").merge(UCI.import_config(ARGV[0], "t.yaml")); abort f.inspect unless f.empty?' "$1"; }
get() { uci -q get "$OC_UCI.$1"; }
others() { uci -q export "$OC_UCI" | sed '/^config prox/,$d'; }
before=$(others)

import "$D/plain.yaml"
check "f01 a normal profile gives the settings it always gave" "$(cat <<'E'
config proxy_groups
	option name 'G'
	option config 't.yaml'
	option enabled '1'
	option old_name 'G'
	list other_group '^DIRECT$'
	option type 'select'

config proxy_providers
	option enabled '1'
	option manual '0'
	option config 't.yaml'
	option name 'p1'
	option type 'http'
	option path './proxy_provider/p1.yaml'
	option provider_url 'https://example.com/?a=b&c=d'
	option provider_interval '3600'
	option health_check 'true'
	option health_check_url 'http://example.com/204'
	option health_check_interval '300'
	list groups '^G$'

config proxies
	option enabled '1'
	option manual '0'
	option config 't.yaml'
	option name 'n1'
	option type 'ss'
	option server '192.0.2.1'
	option port '8388'
	option udp 'true'
	option cipher 'aes-128-gcm'
	option password 'a:b#c'
	option other_parameters '    mtu-x: 1400'
	list groups '^G$'
E
)" "$(uci -q export "$OC_UCI" | sed -n '/^config prox/,$p' | sed '/HK 01/,$d' | sed '/^config proxies/h; $!b' | awk 'BEGIN { RS = ""; ORS = "\n\n" } NR <= 3')"

import "$D/long.yaml"
check "f02 a name has one line, with the same text wherever it is used" \
   "two lines|it's \"quoted\"|last|my provider|it's G|G 2|'^it'\\''s G$'|'^it'\\''s G$'|'^G 2$'|'^it'\\''s G$'" \
   "$(get @proxies[0].name)|$(get @proxies[1].name)|$(get @proxies[2].name)|$(get @proxy_providers[0].name)|$(get @proxy_groups[0].name)|$(get @proxy_groups[1].name)|$(get @proxies[0].groups)|$(get @proxies[1].groups)|$(get @proxies[2].groups)|$(get @proxy_providers[0].groups)"
check "f03 so have the other fields of one line" 'pass word|ab|back\|https://example.com/a b|./proxy_provider/my provider.yaml' \
   "$(get @proxies[0].password)|$(get @proxies[0].sni)|$(get @proxies[1].password)|$(get @proxy_providers[0].provider_url)|$(get @proxy_providers[0].path)"
check "f04 a certificate keeps its lines and quotes" "$(printf '%s\n' '-----BEGIN TEST-----' "it's \"one\" \\ value" '-----END TEST-----')" "$(get @proxies[0].certificate)"
check "f05 the other sections are the same" "$before" "$(others)"

# "Apply Settings" writes the nodes and groups into the profile again; backslashes are not part of
# this check, writing them back is a matter of its own
uci -q set "$OC_UCI.@proxies[1].password=test"
uci -q commit "$OC_UCI"
run 'UCI.write_groups(UCI::GROUPS_FILE, "t.yaml"); UCI.write_proxies(ARGV[0], "t.yaml")' "$D/long.yaml"
check "f06 the settings written back into a profile give the same names and certificate" \
   'two lines|it'\''s "quoted"|last|it'\''s G: two lines, it'\''s "quoted"|["-----BEGIN TEST-----", "it'\''s \"one\" value", "-----END TEST-----"]' \
   "$(ruby -ryaml -rYAML -I "$SHARE" -E UTF-8 -e 'v = YAML.load_file(ARGV[0]); g = v["proxy-groups"][0]
      puts (v["proxies"].map { |p| p["name"] } + [g["name"] + ": " + (g["proxies"] - ["G 2"]).join(", "), v["proxies"][0]["certificate"].delete(92.chr).squeeze(" ").lines.map(&:chomp).inspect]).join("|")' "$D/long.yaml" 2>&1)"

# a second read replaces the sections of the first one
import "$D/plain.yaml"
check "f07 reading again leaves only the sections of the last read" "1 1 2" \
   "$(for t in proxy_groups proxy_providers proxies; do uci -q export "$OC_UCI" | grep -c "^config $t"; done | tr '\n' ' ' | sed 's/ $//')"

echo "DONE fails=$fails"
[ "$fails" = 0 ]
