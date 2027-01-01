#!/bin/bash
# Sourced by inside.sh: the administrator's pages over real HTTP, as a browser talks to LuCI.
# Three accounts: admin has every right, reader the package's read right only, stranger none of it.
# "early" is a session of admin from before the install.
LUCI=http://127.0.0.1:8081/cgi-bin/luci
API=$LUCI/admin/services/openclash-office/api

luci_accounts() { # before the first snapshot, so that they belong to the router
   local u
   for u in admin reader stranger; do
      vm "uci -q batch" <<EOU
set rpcd.$u=login
set rpcd.$u.username='office+$u'
set rpcd.$u.password='$(vm "uhttpd -m test-$u")'
commit rpcd
EOU
   done
   vm "uci add_list rpcd.admin.read='*'; uci add_list rpcd.admin.write='*'
      uci add_list rpcd.reader.read='luci-base'; uci add_list rpcd.reader.read='openclash-office'
      uci add_list rpcd.stranger.read='luci-base'; uci add_list rpcd.stranger.write='luci-base'; uci commit rpcd"
   luci_login early admin
   check "an administrator is signed in before the install" signed_in early
}

# the token is in every page, as LuCI's own scripts get it
luci_login() { # luci_login <session> <account>
   rm -f "/work/$1.jar"
   curl -s -o /dev/null -c "/work/$1.jar" --data-urlencode "luci_username=office+$2" -d "luci_password=test-$2" "$LUCI/admin"
   curl -s -b "/work/$1.jar" "$LUCI/admin/menu" > "/work/$1.menu"
   curl -s -b "/work/$1.jar" "$LUCI/admin/services" | sed -n 's/.*"token": *"\([0-9a-f]*\)".*/\1/p' | head -1 > "/work/$1.token"
   [ -s "/work/$1.token" ] || curl -s -b "/work/$1.jar" "$LUCI/admin" | sed -n 's/.*"token": *"\([0-9a-f]*\)".*/\1/p' | head -1 > "/work/$1.token"
}
signed_in() { [ "$(curl -s -o /dev/null -w '%{http_code}' -b "/work/$1.jar" "$LUCI/admin/menu")" = 200 ] && grep -q sysauth "/work/$1.jar"; }
luci() { # luci <session> <call> [curl arguments]: status line, headers and answer
   local s=$1 c=$2; shift 2
   curl -s -i -b "/work/$s.jar" -d "token=$(cat "/work/$s.token")" -d "call=$c" "$@" "$API" | tr -d '\r'
}
luci_says() { # luci_says <text> <session> <call> [curl arguments]
   local want=$1 out; shift; out=$(luci "$@"); grep -qF -- "$want" <<< "$out" || { echo "no '$want' in: $out"; return 1; }
}
status() { # status <code> <curl arguments>
   local want=$1 got; shift; got=$(curl -s -o /dev/null -w '%{http_code}' "$@"); [ "$got" = "$want" ] || { echo "status $got, not $want"; return 1; }
}
entry() { # entry <session>: 0 when LuCI offers the pages to it, 3 when it has a menu without them
   curl -s -b "/work/$1.jar" "$LUCI/admin/menu" | python3 -c '
import json, sys
n = json.load(sys.stdin)
for name in "admin", "services", "openclash-office":
    n = n["children"][name] if name != "openclash-office" else n["children"].get(name, {})
sys.exit(0 if n.get("satisfied") else 3)'
}
no_entry() { entry "$1"; [ $? = 3 ] || { echo "the entry is there, or no menu"; return 1; }; }

luci_off() {
   check "who was signed in stays so" signed_in early
   check "and gets no right before the next login" no_entry early
   check "nor an answer" status 403 -b /work/early.jar -d "token=$(cat /work/early.token)" -d call=engineers "$API"
   for s in admin reader stranger; do luci_login $s $s; done
   check "after a login the entry is there" entry admin
   check "also for an account that may read" entry reader
   check "but not for an account without the right" no_entry stranger
   check "which is refused" status 403 -b /work/stranger.jar -d "token=$(cat /work/stranger.token)" -d call=engineers "$API"
   check "and gets no page either" status 403 -b /work/stranger.jar "$LUCI/admin/services/openclash-office/engineers"
   check "nobody gets in without a login" status 403 -d call=engineers "$API"
   check "a request without the token is refused" status 403 -b /work/admin.jar -H "Origin: https://evil.example.org" -d call=turn_on "$API"
   check "a request with a wrong token is refused" status 403 -b /work/admin.jar -d token=wrong -d call=turn_on "$API"
   check "a GET is refused" status 405 -b /work/admin.jar "$API?call=turn_on&token=$(cat /work/admin.token)"
   check "an account that may read cannot turn it on" luci_says '"forbidden"' reader turn_on
   check "after all that it is off" has 0 "uci get oc-office.office.enabled"
   check "the pages say so" luci_says '"off"' admin engineers
   check "the check of the router works before that" luci_says '"problems"' reader preflight
   check "and leaves nothing behind" refused "ls /etc/oc-office || ls /var/run/oc-office || pidof oc-officed"
   check "OpenClash's own page is still there" status 200 -b /work/admin.jar "$LUCI/admin/services/openclash/client"
}

field() { sed -n "s/.*\"$1\": *\"\([^\"]*\)\".*/\1/p" | head -1; }

luci_on() {
   local id op password
   check "an account that may read sees the engineers" luci_says '"engineers"' reader engineers
   id=$(vm "pidof oc-officed-fake")
   check "turning it on again" luci_says '"on":true' admin turn_on
   check "disturbs nothing that runs" has "$id" "pidof oc-officed-fake"
   vm "uci set oc-office.office.enabled=0; uci commit oc-office"
   check "once the setting is off nothing can be done" luci_says '"off"' admin reload_all
   vm "uci set oc-office.office.enabled=1; uci commit oc-office"
   id=$(luci admin engineers | tail -1 | python3 -c 'import json,sys; print(json.load(sys.stdin)["engineers"][0]["id"])')
   for c in stop delete wifi_show wifi_replace subscription reload_all set_company_rules; do
      check "but cannot use $c" luci_says '"forbidden"' reader $c -d "id=$id" --data-urlencode 'body={}'
   done
   check "an id is not a path" luci_says 'The id is not valid.' admin engineer --data-urlencode "id=eng_x/../../company-rules"
   check "nor a header" luci_says 'The id is not valid.' admin engineer --data-urlencode "id=$id HTTP/1.0
X-Office-Actor: other"
   check "nor a command" luci_says 'The id is not valid.' admin engineer --data-urlencode 'id=eng_$(touch /tmp/ran)'
   check "there are no other calls" luci_says 'There is no such call.' admin ../engineers
   check "wrong input comes back with its field" luci_says '"field":"email"' admin add --data-urlencode 'body={"name":"Dana","email":"no","subscription":"https://sub.example.net/luci-tok3n","follow":false}'
   op=$(luci admin add --data-urlencode 'body={"name":"Dana <b>\" $(touch /tmp/ran)","email":"dana@example.com","subscription":"https://sub.example.net/luci-tok3n","follow":false}' | tail -1)
   id=$(field id <<< "$op") op=$(field op <<< "$op")
   check "an engineer is added in LuCI" bash -c "[[ '$id' = eng_* && '$op' = op_* ]]"
   check "and set up" until_ok 15 "oc-office op $op | grep -q '^  \"state\": \"done\"'"
   check "nothing of a name ran" refused "ls /tmp/ran"
   check "the log names the administrator" has '"by": "office+admin"' "oc-office log"
   luci admin wifi_show -d "id=$id" > /work/shown
   password=$(field password < /work/shown)
   check "the Wi-Fi password is shown" [ "${#password}" = 20 ]
   check "and may be stored by no browser or proxy" grep -qi '^cache-control: no-store$' /work/shown
   check "once" luci_says '"already_shown"' admin wifi_show -d "id=$id"
   printf '%s\n' "$password" luci-tok3n | vm "cat > /tmp/needles"
   check "password and link are in no log and no file of LuCI" refused "{ logread; cat /etc/oc-office/log.jsonl /tmp/luci-* /var/log/* 2>/dev/null; } | grep -qFf /tmp/needles"
   luci admin engineers > /work/all; luci admin ops >> /work/all; luci admin engineer -d "id=$id" >> /work/all
   check "nor in another answer" bash -c "! grep -qF -e '$password' -e luci-tok3n /work/all"
   vm "rm /tmp/needles"; rm /work/shown; unset password
   python3 -c 'import json; print(json.dumps({"rev": 0, "rules": [{"type": "domain_suffix", "value": "a-rather-long-name-%03d.department.example" % i, "target": "direct"} for i in range(500)]}))' > /work/rules.json
   op=$(luci admin set_company_rules --data-urlencode body@/work/rules.json | tail -1 | field op)
   check "500 company rules fit" until_ok 15 "oc-office op $op | grep -q '^  \"state\": \"done\"'"
   luci admin set_company_rules --data-urlencode 'body={"rev":1,"rules":[]}' > /dev/null
   check "deleting needs the name" luci_says '"confirm_mismatch"' admin delete -d "id=$id" --data-urlencode 'body={"confirm_name":"Dana"}'
   op=$(luci admin delete -d "id=$id" --data-urlencode 'body={"confirm_name":"Dana <b>\" $(touch /tmp/ran)"}' | tail -1 | field op)
   check "with it the engineer is gone" until_ok 15 "oc-office op $op | grep -q '^  \"state\": \"done\"' && ! oc-office engineers | grep -q $id"
   vm "kill -STOP \$(pidof oc-officed-fake); /etc/init.d/oc-office stop; killall -9 oc-officed-fake 2>/dev/null; sleep 1"
   check "a service that is down is not called off" luci_says '"not_running"' admin engineers
   vm "/etc/init.d/oc-office start"
   check "and is back after its start" until_ok 15 "oc-office engineers"
}

luci_gone() {
   check "after the removal the entry is gone" no_entry admin
   check "who was signed in stays so, from before the install on" signed_in early
   check "and nothing answers any more" status 404 -b /work/admin.jar -d "token=$(cat /work/admin.token)" -d call=engineers "$API"
}
