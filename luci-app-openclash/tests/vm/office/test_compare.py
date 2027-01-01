#!/usr/bin/env python3
"""Tests of inside/compare.py without a VM (TXE-13741): python3 test_compare.py
What changes harmlessly must compare equal, what matters must be named, and a source that could
not be read must never look like "no change". The VM's own self-tests are ops/selftest-*.sh."""
import contextlib
import io
import json
import os
import re
import sys
import tempfile
import unittest

sys.dont_write_bytecode = True
sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), "inside"))
import compare  # noqa: E402

NFT = """table inet fw4 {
	set localnetwork {
		type ipv4_addr
		flags interval
		elements = { 10.0.0.0/8, 192.0.2.0/24,
			     198.51.100.0/24 }
	}

	chain input_lan {
		tcp dport 22 counter packets 5 bytes 300 accept comment "ssh" # handle 7
		jump accept_from_lan
	}

	chain dstnat {
		type nat hook prerouting priority dstnat; policy accept;
	}
}
table inet office_vpn {
	chain prerouting {
		ip daddr 203.0.113.140 counter packets 1 bytes 60 meta mark set 0x2000
	}
}"""
SERVICES = {n: {"instances": {"instance1": {"running": True, "pid": p}}}
            for n, p in (("dnsmasq", 11), ("mosdns", 12), ("nginx", 13), ("odhcpd", 14), ("uhttpd", 15))}
BASE = {
    "link": [{"ifindex": 3, "ifname": "br-lan", "mtu": 1500, "linkinfo": {"info_kind": "bridge", "info_data": {"gc_timer": 3.1}}}],
    "addr": [{"ifname": "br-lan", "addr_info": [{"local": "192.0.2.1", "prefixlen": 24, "valid_life_time": 100}]}],
    "route4": [{"dst": "default", "gateway": "10.0.2.2", "dev": "eth1"}, {"dst": "default", "dev": "vpn0", "table": "200"}],
    "route6": [{"dst": "2001:db8:10::/64", "dev": "br-lan", "expires": 99}],
    "rule4": [{"priority": 0, "src": "all", "table": "local"}, {"priority": 1010, "src": "203.0.113.129", "table": "200"}],
    "rule6": [{"priority": 0, "src": "all", "table": "local"}],
    "nft": NFT,
    "nfttables": "table inet fw4 { # handle 1\n}",
    "services": SERVICES,
    "procs": "1 0 2 procd\n11 1 500 dnsmasq\n12 1 501 mosdns\n13 1 502 nginx\n14 1 503 odhcpd\n15 1 504 uhttpd\n21 13 510 nginx",
    "leases": "1798800000 02:00:5e:00:53:31 192.0.2.131 laptop 01:02\n1798800500 02:00:5e:00:53:20 192.0.2.20 printer *",
    "uci": "network.lan=interface\nnetwork.lan.ipaddr='192.0.2.1'",
    "files": "aa11  /etc/mosdns/config.yaml\nlink:../init.d/mosdns /etc/rc.d/S18mosdns",
    "listen": "tcp 0 0 0.0.0.0:80 0.0.0.0:* LISTEN 15/uhttpd\nudp 0 0 0.0.0.0:53 0.0.0.0:* 12/mosdns\nudp 0 0 0.0.0.0:45001 0.0.0.0:* 12/mosdns",
    "sysctl": "net.ipv4.ip_forward = 1\nnet.netfilter.nf_conntrack_count = 31",
    "packages": "luci-app-openclash - 0.48.002\nnginx-ssl - 1.26.3-r2",
    "clash": 'openclash proxies {"proxies":{"PROXY":{"type":"Selector","now":"exit-A"}}}\nopenclash configs {"mode":"rule"}',
}


def router(**over):
    s = dict(BASE, **over)
    return "\n".join("=== begin %s\n%s\n\n=== end %s rc=0" % (n, v if isinstance(v, str) else json.dumps(v), n)
                     for n, v in s.items()) + "\n=== done\n"


def clients(**over):
    """the results of a working office, from compare.SHAPE, with {"<cat> <item>": value} changed"""
    example = {"lease client printer": "ip=192.0.2.20 mask=24 router=192.0.2.1 dns=192.0.2.1 domain=x",
               "lease client laptop": "ip=192.0.2.131 mask=24 router=192.0.2.1 dns=192.0.2.1 domain=x",
               "lease client lab": "ip=198.51.100.131 mask=24 router=198.51.100.1 dns=203.0.113.210 domain=x"}
    res = {}
    for k, rx in compare.SHAPE.items():
        if k.startswith("clash "):
            continue    # the router's own, in BASE
        v = example.get(k) or re.sub(r"\.\*|\\d\+?", lambda m: "" if m.group() == ".*" else "1", rx.split("|")[0]).replace("\\", "")
        v = over.get("changed", {}).get(k, v)
        cat, item = k.split(" ", 1)
        res.setdefault(cat, {})[item] = v
    return {"results": res, "unread": over.get("unread", [])}


def probe(gaps=(), breaks=(), answers=(), kind="tcp"):
    """60 s of answers every 50 ms from t=0, without those inside the gaps; the operation is at 20"""
    rx = [i * 0.05 for i in range(1200) if not any(a < i * 0.05 < b for a, b in gaps)]
    return {"kind": kind, "start": 0, "end": 60, "sent": 1200, "rx": rx, "breaks": list(breaks), "answers": list(answers)}


class Case(unittest.TestCase):
    def compare(self, before=None, after=None, cb=None, ca=None, probes=None, allow="", want="", known=""):
        """-> (exit status, output) of compare.py on two snapshots"""
        from probes import PROBES
        with tempfile.TemporaryDirectory() as d:
            for side, text, cl in (("before", before, cb), ("after", after, ca)):
                os.mkdir(os.path.join(d, side))
                with open(os.path.join(d, side, "router.txt"), "w") as f:
                    f.write(router() if text is None else text)
                with open(os.path.join(d, side, "clients.json"), "w") as f:
                    json.dump(clients() if cl is None else cl, f)
            os.mkdir(os.path.join(d, "probes"))
            allp = {n: probe() for n in PROBES}
            allp.update(probes or {})
            with open(os.path.join(d, "probes", "x.json"), "w") as f:
                json.dump({n: p for n, p in allp.items() if p}, f)
            for n, t in (("marks", '{"op": 20, "done": 30, "settled": 50}'), ("allow", allow), ("want", want), ("known", known)):
                with open(os.path.join(d, n), "w") as f:
                    f.write(t)
            out = io.StringIO()
            with contextlib.redirect_stdout(out):
                rc = compare.main(d)
            return rc, out.getvalue()

    def same(self, **kw):
        rc, out = self.compare(**kw)
        self.assertEqual((rc, re.findall("^CHANGED.*", out, re.M)), (0, []), out)
        return out

    def differs(self, *expected, **kw):
        """exactly these "<category> <item>: <text>" beginnings, nothing else"""
        rc, out = self.compare(**kw)
        got = re.findall(r"^CHANGED +(.*)", out, re.M)
        self.assertEqual(rc, 1, out)
        self.assertEqual(len(got), len(expected), out)
        for g, e in zip(sorted(got), sorted(expected)):
            self.assertTrue(g.startswith(e), "%r does not start with %r" % (g, e))
        return out


class Harmless(Case):
    def test_identical(self):
        self.same()

    def test_nft_counters_and_handles(self):
        self.same(after=router(nft=NFT.replace("packets 5 bytes 300", "packets 99 bytes 1").replace("handle 7", "handle 70")))

    def test_nft_order_of_tables_chains_and_elements(self):
        fw4, vpn = NFT.split("table inet office_vpn")
        fw4 = fw4.replace("10.0.0.0/8, 192.0.2.0/24,\n\t\t\t     198.51.100.0/24", "198.51.100.0/24, 10.0.0.0/8, 192.0.2.0/24")
        head, rest = fw4.split("\tchain input_lan")
        lan, dst = rest.split("\tchain dstnat")
        dst_body = dst.rstrip()[:-1]
        fw4 = head + "\tchain dstnat" + dst_body + "\tchain input_lan" + lan + "}\n"
        self.same(after=router(nft="table inet office_vpn" + vpn + "\n" + fw4.rstrip()))

    def test_lease_time_and_order(self):
        self.same(after=router(leases="1798809999 02:00:5e:00:53:20 192.0.2.20 printer *\n1798800001 02:00:5e:00:53:31 192.0.2.131 laptop 01:02"))

    def test_lifetimes_timers_ephemeral_ports_and_counts(self):
        self.same(after=router(
            addr=[{"ifname": "br-lan", "addr_info": [{"local": "192.0.2.1", "prefixlen": 24, "valid_life_time": 7}]}],
            route6=[{"dst": "2001:db8:10::/64", "dev": "br-lan", "expires": 3}],
            link=[{"ifindex": 3, "ifname": "br-lan", "mtu": 1500, "linkinfo": {"info_kind": "bridge", "info_data": {"gc_timer": 9.9}}}],
            listen=BASE["listen"].replace("45001", "51999"), sysctl=BASE["sysctl"].replace("31", "77")))

    def test_a_rebuilt_table_is_a_note(self):
        out = self.same(after=router(nfttables="table inet fw4 { # handle 9\n}"))
        self.assertIn("nftables table inet fw4 was deleted and made again", out)


class Changed(Case):
    def test_rule_removed(self):
        self.differs('nft inet fw4 chain input_lan: removed: tcp dport 22 counter accept comment "ssh"',
                     after=router(nft=re.sub(r"\t\ttcp dport 22.*\n", "", NFT)))

    def test_rule_order_in_a_chain(self):
        a = re.search(r"\t\ttcp dport 22.*\n", NFT).group()
        b = "\t\tjump accept_from_lan\n"
        rc, out = self.compare(after=router(nft=NFT.replace(a + b, b + a)))
        self.assertEqual(rc, 1, out)
        self.assertIn("nft inet fw4 chain input_lan", out)

    def test_set_element(self):
        self.differs("nft inet fw4 set localnetwork: removed: element 198.51.100.0/24",
                     after=router(nft=NFT.replace("192.0.2.0/24,\n\t\t\t     198.51.100.0/24", "192.0.2.0/24")))

    def test_lease(self):
        self.differs("lease of 02:00:5e:00:53:31: 192.0.2.131 name laptop client id 01:02 -> 192.0.2.149 name laptop",
                     after=router(leases=BASE["leases"].replace("192.0.2.131", "192.0.2.149")))

    def test_route(self):
        self.differs("route IPv4 table 200 default dev vpn0: gone", after=router(route4=BASE["route4"][:1]))

    def test_policy_rule(self):
        self.differs("policy-rule IPv4 priority 1010: gone", after=router(rule4=BASE["rule4"][:1]))

    def test_dns_answer(self):
        k = "dns laptop svc.office.test A (dnsmasq)"
        self.differs(k + ": NOERROR A 192.0.2.1 -> NOERROR A 192.0.2.9", ca=clients(changed={k: "NOERROR A 192.0.2.9"}))

    def test_process_restart_with_the_same_pid(self):
        self.differs("process mosdns/instance1: pid 12 started 501 -> pid 12 started 900",
                     after=router(procs=BASE["procs"].replace("12 1 501", "12 1 900")))

    def test_nginx_worker(self):
        self.differs("process nginx/instance1 workers: removed: pid 21", "process nginx/instance1 workers: added: pid 31",
                     after=router(procs=BASE["procs"].replace("21 13 510", "31 13 999")))

    def test_exit(self):
        k = "exit laptop by name"
        self.differs(k + ": 200 exit=203.0.113.201 -> 200 exit=203.0.113.202", ca=clients(changed={k: "200 exit=203.0.113.202"}))

    def test_config_file_listener_selection(self):
        self.differs("config network.lan.ipaddr", "file /etc/mosdns/config.yaml", "listener tcp 0.0.0.0:80",
                     "clash openclash selection of PROXY: exit-A -> exit-B",
                     after=router(uci=BASE["uci"].replace("2.1'", "2.9'"), files=BASE["files"].replace("aa11", "bb22"),
                                  listen=BASE["listen"].replace("15/uhttpd", "13/nginx"), clash=BASE["clash"].replace("exit-A", "exit-B")))

    def test_recreated_interface(self):
        self.differs("interface br-lan: removed: ifindex=3", "interface br-lan: added: ifindex=9",
                     after=router(link=[dict(BASE["link"][0], ifindex=9)]))


class Unread(Case):
    def test_every_section(self):
        """without any one section, before or after, the check fails"""
        for n in BASE:
            if n == "nfttables":
                continue
            cut = re.sub(r"=== begin %s\n.*?=== end %s rc=0\n" % (n, n), "", router(), flags=re.S)
            for kw in ({"before": cut}, {"after": cut}, {"before": cut, "after": cut}):
                rc, out = self.compare(**kw)
                self.assertEqual(rc, 1, n)
                self.assertRegex(out, r"CHANGED +unread ", n)

    def test_failed_command_on_both_sides(self):
        t = router().replace("=== end nft rc=0", "=== end nft rc=127")
        self.differs("unread nft (before): its command failed (rc=127)", "unread nft (after): its command failed (rc=127)",
                     before=t, after=t)

    def test_truncated_ruleset(self):
        self.differs("unread nft (after): the ruleset is cut short", after=router(nft=NFT[:NFT.index("chain dstnat")]))

    def test_empty_output(self):
        self.differs("unread route (after)", after=router(route4=""))

    def test_snapshot_cut_off(self):
        self.differs("unread router (after)", after=router().replace("=== done\n", ""))

    def test_no_snapshot(self):
        rc, out = self.compare(before="", after="", cb={}, ca={})
        self.assertEqual(rc, 1)

    def test_client_check_that_could_not_run(self):
        self.differs("unread clients: dns x: dig: not found (after)", ca=clients(unread=["dns x: dig: not found"]))

    def test_probe_without_result(self):
        self.differs("unread probe http to nginx", probes={"http to nginx": None})

    def test_an_office_that_did_not_work_before(self):
        k = "exit laptop by name"
        broken = clients(changed={k: "no connection"})
        self.differs("shape " + k, cb=broken, ca=broken)


class Traffic(Case):
    def test_gap_is_measured_and_named(self):
        self.differs("gap tcp past Clash: 2.0", probes={"tcp past Clash": probe(gaps=[(22, 24)])})

    def test_gap_below_the_limit(self):
        self.same(probes={"tcp past Clash": probe(gaps=[(22, 22.3)])})

    def test_gap_that_lasts_to_the_end(self):
        out = self.differs("gap udp past Clash: 2", probes={"udp past Clash": probe(gaps=[(22, 99)])})
        self.assertIn("had not come back at the end", out)

    def test_broken_connection_without_a_gap(self):
        self.differs("broken http to uhttpd: the connection broke 1x", probes={"http to uhttpd": probe(breaks=[(21, "closed")])})

    def test_unsteady_before(self):
        self.differs("unread probe tcp past Clash", probes={"tcp past Clash": probe(gaps=[(5, 9)])})

    def test_answer_changed_while_running(self):
        self.differs("dns answers to the probe dns past Clash", probes={"dns past Clash": probe(kind="dns", answers=["a", "b"])})


class Expectations(Case):
    gone = {"after": router(rule4=BASE["rule4"][:1])}

    def test_allowed(self):
        out = self.same(allow="policy-rule IPv4 priority 1010\tmeant", **self.gone)
        self.assertIn("expected   policy-rule IPv4 priority 1010: gone", out)

    def test_allow_matches_the_whole_item(self):
        self.differs("policy-rule IPv4 priority 1010", allow="policy-rule IPv4 priority 1\tmeant", **self.gone)

    def test_allow_by_what_changed(self):
        more = router(rule4=BASE["rule4"] + [{"priority": 998, "src": "all", "table": "355"}])
        self.same(allow="policy-rule IPv4 *: new: *355*\tmeant", after=more)
        self.differs("policy-rule IPv4 priority 1010: gone", allow="policy-rule IPv4 *: new: *355*\tmeant", **self.gone)

    def test_exclusion_guard(self):
        rule = "\t\ttcp dport 22 counter"
        guarded = router(nft=NFT.replace(rule, "\t\tip saddr != @openclash_excl tcp dport 22 counter"))
        pat = "nft inet fw4 chain *: now leaves out *\tmeant"
        self.same(allow=pat, after=guarded)
        self.differs("nft inet fw4 chain input_lan: no longer leaves out", before=guarded)
        # a rule that goes without its guarded form coming is still a removed rule
        self.differs("nft inet fw4 chain input_lan: removed: tcp dport 22", allow=pat,
                     after=router(nft=re.sub(r"\t\ttcp dport 22.*\n", "", NFT)))

    def test_rules_that_change_places(self):
        a, b = "\t\ttcp dport 22 counter packets 5 bytes 300 accept comment \"ssh\" # handle 7\n", "\t\tjump accept_from_lan\n"
        g = "\t\tip saddr != @openclash_excl "
        self.assertIn(a + b, NFT)
        moved = router(nft=NFT.replace(a + b, g + b.strip() + "\n" + g + a.strip() + "\n"))
        rc, out = self.compare(after=moved, allow="nft inet fw4 chain *: now leaves out *\tmeant")
        self.assertEqual(rc, 1, out)    # the guards are meant, the other order is not
        two = [{"priority": 5, "src": "192.0.2.0/24", "table": "1"}, {"priority": 5, "src": "192.0.2.20", "table": "2"}]
        rc, out = self.compare(before=router(rule4=two), after=router(rule4=two[::-1]))
        self.assertEqual(rc, 1, out)
        self.assertIn("CHANGED    policy-rule IPv4 priority 5: ", out)

    def test_clash_api_unread(self):
        for bad in ("openclash no-answer", "openclash proxies {}", BASE["clash"].replace('"mode":"rule"', "")):
            rc, out = self.compare(before=router(clash=bad), after=router(clash=bad))
            self.assertEqual(rc, 1, out)
            self.assertIn("unread clash", out)

    def test_service_on_a_high_udp_port(self):
        self.differs("listener udp 0.0.0.0:51820: gone", before=router(
            listen=BASE["listen"] + "\nudp 0 0 0.0.0.0:51820 0.0.0.0:* 15/uhttpd"))

    def test_client_id(self):
        self.differs("lease of 02:00:5e:00:53:31", after=router(leases=BASE["leases"].replace("01:02", "01:03")))

    def test_break_noted_after_the_closing_mark(self):
        self.differs("broken tcp through Clash", probes={"tcp through Clash": probe(breaks=[(50.5, "closed by the other side")])})

    def test_allow_does_not_cover_unread(self):
        t = router().replace("=== end nft rc=0", "=== end nft rc=1")
        self.differs("unread nft (after)", allow="nft *\tmeant", after=t)

    def test_want(self):
        rc, out = self.compare(want="policy-rule *\tx", **self.gone)
        self.assertEqual(rc, 0, out)
        rc, out = self.compare(want="policy-rule *\tx")
        self.assertEqual(rc, 1, out)
        self.assertIn('MISSED     "policy-rule *"', out)
        rc, out = self.compare(want="route *\tx", **self.gone)
        self.assertEqual(rc, 1, out)

    def test_known_failure(self):
        known = "policy-rule IPv4 priority 1010: gone*\tTXE-1 x"
        rc, out = self.compare(known=known, **self.gone)
        self.assertEqual(rc, 0, out)
        self.assertIn("VERDICT KNOWN: 0 unexpected, 0 expected, 1 known (TXE-1)", out)
        # it is gone
        rc, out = self.compare(known=known)
        self.assertEqual(rc, 1, out)
        self.assertIn('GONE       the known failure "policy-rule IPv4 priority 1010: gone*"', out)
        # it is there in another way, and something else is
        rc, out = self.compare(known="policy-rule IPv4 priority 1010: removed*\tTXE-1 x", **self.gone)
        self.assertEqual(rc, 1, out)
        self.assertIn("GONE  ", out)
        self.assertIn("CHANGED    policy-rule IPv4 priority 1010: gone", out)
        # unless it is one that does not happen every time; what else changes still fails
        rc, out = self.compare(known=known + "\tsometimes")
        self.assertIn("VERDICT PASS", out)
        rc, out = self.compare(known="route *\tTXE-1 x\tsometimes", **self.gone)
        self.assertEqual(rc, 1, out)
        # an allowance does not hide a known failure that is still there
        rc, out = self.compare(known=known, allow="policy-rule *\tx", **self.gone)
        self.assertIn("VERDICT KNOWN", out)


if __name__ == "__main__":
    unittest.main()
