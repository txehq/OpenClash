# self-test: instance 1's group switched to the other exit
want "exit laptop by name" "the laptop leaves from exit-B"
want "exit *" "so does everything else behind Clash"
want "past *" "and each new connection says so at once"
want "clash openclash selection of PROXY" "the selection is part of an instance"
want "clash openclash exit" "and where the instance itself leaves from"
op() { on_router 20 'curl -sf -X PUT -H "Authorization: Bearer $(uci get openclash.config.dashboard_password)" -d "{\"name\":\"exit-B\"}" http://127.0.0.1:9090/proxies/PROXY'; }
