#!/bin/sh
# plain-profile.sh: a profile is loaded as plain data (TXE-13767).
# Loads made-up profiles with the installed YAML.rb: one with every kind of plain value must give
# the values it always gave, one with a tag for another kind of object must be refused, with a
# message that says so, also where short-id values are put right first. Then the check of a downloaded profile,
# the check before a start and the last step of "Apply Settings", as installed: each must turn
# such a profile down and leave the file as it is. Prints PASS or FAIL per check, then DONE fails=<n>; exit 1 if any.
SHARE=${SHARE:-/usr/share/openclash}
INIT=${INIT:-/etc/init.d/openclash}
D=/tmp/plain-profile
fails=0
rm -rf "$D"
mkdir -p "$D"

cat > "$D/good.yaml" <<'E'
base: &base {type: ss, port: 8388, udp: true}
proxies:
  - {name: n1, server: 192.0.2.1, <<: *base}
  - name: :n2
    server: 2001:db8::1
    <<: *base
  - {name: 2027-01-02, server: 192.0.2.3, <<: *base}
  - {name: 2027-01-02 03:04:05 Z, server: 192.0.2.4, <<: *base}
  - {name: !!str 0123, server: 192.0.2.5, password: !!binary cGFzcw==, <<: *base}
proxy-groups:
  - {name: G, type: select, proxies: [n1, DIRECT]}
extra: [!!set {a, b}, !other text, 0x1F, 1.5, ~, yes]
E
cat > "$D/tag.yaml" <<'E'
proxies:
  - {name: n1, server: 192.0.2.1, type: ss, port: 8388}
  - {name: n2, server: 192.0.2.2, type: ss, port: !ruby/range 1..3}
E
cat "$D/tag.yaml" - > "$D/short-id.yaml" <<'E'
  - {name: n3, server: 192.0.2.3}
reality-opts:
  short-id: 00000000
E

# check <name> <want> <got>
check() {
   if [ "$2" = "$3" ]; then echo "PASS $1"
   else echo "FAIL $1"; echo "  want: $2"; echo "  got:  $3"; fails=$((fails + 1)); fi
}
load() { ruby -ryaml -rYAML -I "$SHARE" -E UTF-8 -e "$1" "$2" 2>&1; }

check "p01 plain values are loaded as they always were" \
   'n1 :n2 2027-01-02 2027-01-02 03:04:05 UTC 0123|String Symbol Date Time String|pass|["a", "b"] "text" 31 1.5 nil true|8388' \
   "$(load '
      v = YAML.load_file(ARGV[0]); n = v["proxies"].map { |p| p["name"] }; e = v["extra"]
      puts [n.map { |x| x.is_a?(Symbol) ? x.inspect : x.is_a?(Time) ? x.utc.to_s : x.to_s }.join(" "), n.map(&:class).join(" "),
            v["proxies"][4]["password"], ([e[0].keys] + e[1..-1]).map(&:inspect).join(" "), v["proxies"][4]["port"]].join("|")' "$D/good.yaml")"

check "p02 a written profile is loaded as the same data" "true" \
   "$(load 'v = YAML.load_file(ARGV[0]); YAML.dump(v, ARGV[0] + ".out"); puts YAML.load_file(ARGV[0] + ".out") == v' "$D/good.yaml")"

for form in tag short-id; do
   got=$(load 'begin; YAML.load_file(ARGV[0]); puts "loaded"; rescue => e; puts e.message; end' "$D/$form.yaml")
   case "$got" in *"tag not allowed in a config file"*Range*) got=refused ;; esac
   check "p03 a tag for another kind of object is refused ($form)" refused "$got"
done

# an encrypted profile; the core and its keys are stood in for
printf 'BEGIN AGE ENCRYPTED FILE\n' > "$D/age.yaml"
check "p03 a tag for another kind of object is refused (encrypted)" refused \
   "$(PLAIN=$D/tag.yaml load '
      def YAML.find_age_keys_for_filename(_) { publics: [], secrets: ["test"] } end
      def YAML.decrypt_content_with_secret(_, _) File.read(ENV["PLAIN"]) end
      begin; YAML.load_file(ARGV[0]); puts "loaded"; rescue => e; puts e.is_a?(YAML::TagNotAllowed) ? "refused" : e.message; end' "$D/age.yaml")"

# the two checks as installed, on copies: <file the function is in> <its name>
body() { sed -n "/^$2()/,/^}/p" "$1"; }
(
   export OC_SFX=_plain_profile LOG_FILE=$D/log CFG_FILE=$D/download.yaml
   export RAW_CONFIG_FILE=$D/tag.yaml TMP_CONFIG_FILE=$D/start.yaml
   # shellcheck disable=SC2329 # called by the functions
   LOG_ERROR() { echo "$1" >> "$LOG_FILE"; }
   # shellcheck disable=SC2329
   start_fail() { echo start_fail >> "$LOG_FILE"; }
   eval "$(body "$SHARE/openclash.sh" yaml_sub_validate; body "$INIT" config_check)"
   cp "$D/tag.yaml" "$CFG_FILE"
   yaml_sub_validate
   echo ---- >> "$LOG_FILE"
   config_check
)
touch "$D/log"
check "p04 a download with such a tag is dropped, the log says why" "dropped 1" \
   "$([ -e "$D/download.yaml" ] && echo kept || echo dropped) $(sed '/^----/,$d' "$D/log" | grep -c 'tag not allowed in a config file')"
# the last step of "Apply Settings"; a number no instance has keeps its files apart
cp "$D/tag.yaml" "$D/apply.yaml"
check "p05 the settings are not written over a profile with such a tag" "refused same" \
   "$(OC_UCI=openclash_13767 ruby -ryaml -rYAML -I "$SHARE" -E UTF-8 -e '
      require "uci"
      UCI::PROXY_FILE_KEYS.each { |key, path| File.write(path, key + ":\n") }
      r = UCI.merge_fragments(ARGV[0])
      warn r' "$D/apply.yaml" 2>&1 >/dev/null) $(cmp -s "$D/tag.yaml" "$D/apply.yaml" && echo same)"
check "p06 a start with such a tag stops at the check, the log says why" "start_fail 1" \
   "$(grep -o '^start_fail' "$D/log") $(sed '1,/^----/d' "$D/log" | grep -c 'tag not allowed in a config file')"

rm -rf "$D"
echo "DONE fails=$fails"
[ "$fails" = 0 ]
