# self-test: an existing service restarted
want "process odhcpd/*" "odhcpd has another process"
op() { on_router 20 "/etc/init.d/odhcpd restart"; }
