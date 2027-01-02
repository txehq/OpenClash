# self-test: the administrator's ssh session ended, and the one in LuCI signed out
want "broken ssh session" "the session was killed"
want "broken LuCI session" "it has to sign in again"
op() {
   on_router 20 'kill $(pidof cat) && for s in $(ubus call session list | sed -n "s/.*\"ubus_rpc_session\": \"\([0-9a-f]*[1-9a-f][0-9a-f]*\)\".*/\1/p"); do ubus call session destroy "{\"ubus_rpc_session\":\"$s\"}"; done'
}
