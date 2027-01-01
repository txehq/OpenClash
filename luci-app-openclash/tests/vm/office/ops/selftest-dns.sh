# self-test: an existing name gets another answer
want "dns laptop svc.office.test A (dnsmasq)" "the answer changed"
op() { on_router 20 'echo "192.0.2.77 svc.office.test" >> /tmp/hosts/office; kill -HUP $(pidof dnsmasq)'; }
