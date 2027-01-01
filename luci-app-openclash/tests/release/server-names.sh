#!/bin/sh
# server-names.sh: which server names and addresses "Skip Proxy Address" passes on (TXE-13766).
# Runs skip_proxies_address of the installed watchdog on a made-up profile with nodes of its own,
# of a provider file, of a file of share links and of an inline provider. curl and nft are
# stand-ins that write down their arguments, so nothing is asked and no set is changed.
# Only whole, valid names are looked up and only whole addresses are added; every other text is
# left out. Last, config_load on settings with values of several lines. Prints PASS or FAIL per check, then DONE fails=<n>; exit 1 if there is any.
WATCHDOG=${WATCHDOG:-/usr/share/openclash/openclash_watchdog.sh}
D=/tmp/server-names
fails=0
rm -rf "$D"
mkdir -p "$D/bin"

# one line per call, one pair of brackets per argument
cat > "$D/bin/curl" <<'E'
#!/bin/sh
cat > /dev/null
{ printf '[%s]' "$@"; echo; } | tr '\n' ' ' | sed 's/$/\n/' >> /tmp/server-names/curl.log
case "$*" in
   *name=node.main.example*type=AAAA*) echo '{"Answer":[{"data":"2001:db8::1"}]}' ;;
   *name=node.main.example*) echo '{"Answer":[{"data":"alias.example."},{"data":"192.0.2.1"}]}' ;;
   *) echo '{}' ;;
esac
E
cat > "$D/bin/nft" <<'E'
#!/bin/sh
{ printf '[%s]' "$@"; echo; } | tr '\n' ' ' | sed 's/$/\n/' >> /tmp/server-names/nft.log
E
chmod +x "$D/bin/curl" "$D/bin/nft"

cat > "$D/file.yaml" <<'E'
proxies:
  - {name: f1, server: node.file.example}
  - {name: f2, server: node.file.example and more}
E
# not YAML, so the share link parser reads it; the path has a space and quotes
printf 'ss://YWVzLTEyOC1nY206cGFzcw@node.link.example:8388#a\n\t- : [\n' > "$D/my \"links\".txt"
cat > "$D/main.yaml" <<E
proxies:
  - {name: m1, server: node.main.example}
  - {name: m2, server: 例子.idn.example}
  - {name: m3, server: under_score.main.example.}
  - {name: m4, server: 192.0.2.77}
  - {name: m5, server: '2001:db8::77'}
  - {name: m6, server: two words.main.example}
  - {name: m7, server: 'quoted".main.example'}
  - {name: m8, server: "first.main.example\nsecond line"}
  - {name: m9, server: "192.0.2.78\nsecond line"}
  - {name: m10, server: "2001:db8::78\nsecond line"}
  - {name: m11, server: 192.0.2.300}
  - {name: m12, server: 12345}
  - {name: m13}
proxy-providers:
  file: {type: file, path: $D/file.yaml}
  links: {type: file, path: '$D/my "links".txt'}
  inline:
    type: inline
    payload:
      - {name: i1, server: node.inline.example}
      - {name: i2, server: 'node.inline.example&type=TXT'}
E

sed -n '/^skip_proxies_address()/,/^}/p' "$WATCHDOG" > "$D/function.sh"
(
   . /usr/share/openclash/log.sh
   . /usr/share/openclash/uci.sh
   . "$D/function.sh"
   # shellcheck disable=SC2034 # read by the function
   CONFIG_FILE=$D/main.yaml LOG_FILE=$D/log FW4=fw4
   export PATH="$D/bin:$PATH"
   skip_proxies_address
)

# check <name> <want> <got>
check() {
   if [ "$2" = "$3" ]; then echo "PASS $1"
   else echo "FAIL $1"; echo "  want: $(echo $2)"; echo "  got:  $(echo $3)"; fails=$((fails + 1)); fi
}
touch "$D/curl.log" "$D/nft.log" "$D/log"
looked=$(sed -n 's/.*?name=\(.*\)&type=A\].*/\1/p' "$D/curl.log" | sort)
check "n01 only whole names are looked up, international ones too" "$(printf '%s\n' \
   %E4%BE%8B%E5%AD%90.idn.example node.file.example node.inline.example node.link.example node.main.example under_score.main.example. | sort)" "$looked"
check "n02 each name once for A and once for AAAA" 12 "$(wc -l < "$D/curl.log")"
added=$(sed 's/.*localnetwork6*\]//; s/[] []//g' "$D/nft.log" | sort)
check "n03 only whole addresses are added" "$(printf '%s\n' '{192.0.2.1}' '{192.0.2.77}' '{2001:db8::1}' '{2001:db8::77}' | sort)" "$added"
check "n04 no failure is logged" "" "$(grep -E 'Error|Warning' "$D/log")"

# config_load leaves the nodes out; a name of several lines is one value, not a new section
mkdir "$D/uci"
cat > "$D/uci/names" <<'E'
config openclash 'config'
	option note 'it'\''s
config openclash'

config proxies
	option name 'a'\''b
config other
	option x '\''1'\'''

config proxies
	option name 'last'

config openclash 'after'
	option cn_port '9090'
E
got=$(
   . /usr/share/openclash/uci.sh
   # shellcheck disable=SC2034 # read by config_load
   UCI_CONFIG_DIR=$D/uci
   config_load names
   v=""
   count() { echo "$1"; }
   config_foreach count
   config_get v config note; echo "$v"
   config_get v after cn_port; echo "$v"
)
check "n05 a value of several lines is not a new section" "config after it's config openclash 9090" "$(echo $got)"
rm -rf "$D"
echo "DONE fails=$fails"
[ "$fails" = 0 ]
