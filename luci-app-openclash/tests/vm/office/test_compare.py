#!/usr/bin/env python3
"""Tests of inside/compare.py without a VM (TXE-13741): python3 test_compare.py
What changes harmlessly must compare equal, what matters must be named, and a source that could
not be read must never look like "no change". The VM's own self-tests are ops/selftest-*.sh."""
import contextlib
import io
import json
import os
import re
import socket
import struct
import sys
import tempfile
import unittest
from unittest import mock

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
    "boot": "5d1b0c52-0000-4000-8000-000000000001",
    "link": [{"ifindex": 3, "ifname": "br-lan", "mtu": 1500, "txqlen": 1000, "num_tx_queues": 1, "linkinfo": {"info_kind": "bridge", "info_data": {"gc_timer": 3.1}}}],
    "addr": [{"ifname": "br-lan", "addr_info": [{"local": "192.0.2.1", "prefixlen": 24, "valid_life_time": 100, "preferred_life_time": 4294967295}]}],
    "route4": [{"dst": "default", "gateway": "10.0.2.2", "dev": "eth1"}, {"dst": "default", "dev": "vpn0", "table": "200"}],
    "route6": [{"dst": "2001:db8:10::/64", "dev": "br-lan", "expires": 99}],
    "rule4": [{"priority": 0, "src": "all", "table": "local"}, {"priority": 1010, "src": "203.0.113.129", "table": "200"}],
    "rule6": [{"priority": 0, "src": "all", "table": "local"}],
    "nft": NFT,
    "nfttables": "table inet fw4 { # handle 1\n}",
    "fw4made": "623",
    "services": SERVICES,
    "procs": "1 0 2 procd\n11 1 500 dnsmasq\n12 1 501 mosdns\n13 1 502 nginx\n14 1 503 odhcpd\n15 1 504 uhttpd\n21 13 510 nginx",
    "leases": "1798800000 02:00:5e:00:53:31 192.0.2.131 laptop 01:02\n1798800500 02:00:5e:00:53:20 192.0.2.20 printer *",
    "uci": "network.lan=interface\nnetwork.lan.ipaddr='192.0.2.1'",
    "files": "aa11  /etc/mosdns/config.yaml\nlink:../init.d/mosdns /etc/rc.d/S18mosdns",
    "listen": "tcp 0 0 0.0.0.0:80 0.0.0.0:* LISTEN 15/uhttpd\nudp 0 0 0.0.0.0:53 0.0.0.0:* 12/mosdns\nudp 0 0 0.0.0.0:45001 0.0.0.0:* 12/mosdns",
    "ports": "32768\t60999\n  sl  local_address\n  12: 00000000:AFC9 00000000:0000 07 00000000:00000000 00:00000000 00000000     0        0 4711 2 0 0",
    "disk": "Filesystem 1K-blocks Used Available Use% Mounted on\n/dev/root 100 50 50 50% /",
    "sysctl": "net.ipv4.ip_forward = 1\nnet.netfilter.nf_conntrack_count = 31",
    "packages": "luci-app-openclash - 0.48.002\nnginx-ssl - 1.26.3-r2",
    "clash": 'openclash proxies {"proxies":{"PROXY":{"type":"Selector","now":"exit-A"}}}\nopenclash configs {"mode":"rule"}\nopenclash exit exit=203.0.113.201',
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
    for s in over.get("slots", ()):
        example["lease client eng%d" % s] = "ip=10.40.%d.100 mask=24 router=10.40.%d.1 dns=10.40.%d.1 domain=x" % (s, s, s)
    for k, rx in list(compare.SHAPE.items()) + [i for s in over.get("slots", ()) for i in compare.engineer_shape(s).items()]:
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
    def compare(self, before=None, after=None, cb=None, ca=None, probes=None, allow="", want="", known="", rc=0,
                proves="waited", proof="waited\t60 s", away="", reported="", sockets="45001 passing\n51999 passing\n",
                engineers="", leaks="read 900 frames of the router, 400 of them to the proxy server\n"):
        """-> (exit status, output) of compare.py on two snapshots"""
        from probes import PROBES
        with tempfile.TemporaryDirectory() as d:
            for side, text, cl in (("before", before, cb), ("after", after, ca)):
                os.mkdir(os.path.join(d, side))
                with open(os.path.join(d, side, "router.txt"), "w") as f:
                    f.write(router() if text is None else text)
                with open(os.path.join(d, side, "clients.json"), "w") as f:
                    json.dump(clients() if cl is None else cl, f)
                if sockets is not None:
                    with open(os.path.join(d, side, "sockets"), "w") as f:
                        f.write(sockets)
            os.mkdir(os.path.join(d, "probes"))
            allp = {n: probe() for n in PROBES}
            allp.update(probes or {})
            with open(os.path.join(d, "probes", "x.json"), "w") as f:
                json.dump({n: p for n, p in allp.items() if p}, f)
            for n, t in (("marks", '{"op": 20, "done": 30, "settled": 50, "rc": %d}' % rc), ("allow", allow), ("want", want), ("known", known),
                         ("proves", "" if want else proves), ("proof", "" if want else proof), ("away", away), ("reported", reported),
                         ("engineers", engineers), ("leaks", leaks)):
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
            addr=[{"ifname": "br-lan", "addr_info": [{"local": "192.0.2.1", "prefixlen": 24, "valid_life_time": 7, "preferred_life_time": 4294967295}]}],
            route6=[{"dst": "2001:db8:10::/64", "dev": "br-lan", "expires": 3}],
            link=[dict(BASE["link"][0], linkinfo={"info_kind": "bridge", "info_data": {"gc_timer": 9.9}})],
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
        self.differs("process nginx/instance1 workers: 1 -> 1, 1 of them new",
                     after=router(procs=BASE["procs"].replace("21 13 510", "31 13 999")))

    def test_exit(self):
        k = "exit laptop by name"
        self.differs(k + ": 200 exit=203.0.113.201 -> 200 exit=203.0.113.202", ca=clients(changed={k: "200 exit=203.0.113.202"}))

    def test_listener_shared_by_master_and_worker(self):
        line = "\ntcp 0 0 0.0.0.0:8088 0.0.0.0:* LISTEN %s"
        a, b = (router(listen=BASE["listen"] + line % who) for who in ("13/uci.conf", "21/nginx: worker"))
        self.same(before=a, after=b)
        self.differs("listener tcp 0.0.0.0:8088: nginx -> mosdns", before=a, after=router(listen=BASE["listen"] + line % "12/mosdns"))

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
            cut = re.sub(r"=== begin %s\n.*?=== end %s rc=0\n" % (n, n), "", router(), flags=re.S)
            for kw in ({"before": cut}, {"after": cut}, {"before": cut, "after": cut}):
                rc, out = self.compare(**kw)
                self.assertEqual(rc, 1, n)
                self.assertRegex(out, r"CHANGED +unread ", n)

    def test_failed_command_on_both_sides(self):
        t = router().replace("=== end nft rc=0", "=== end nft rc=127")
        self.differs(*("unread %s (%s): its command failed (rc=127)" % (n, w) for n in ("nft", "section nft") for w in ("before", "after")),
                     before=t, after=t)

    def test_truncated_ruleset(self):
        self.differs("unread nft (after): the ruleset is cut short", after=router(nft=NFT[:NFT.index("chain dstnat")]))

    def test_empty_output(self):
        self.differs("unread route (after)", "unread section route4 (after)", after=router(route4=""))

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
        lost = {"udp past Clash": probe(gaps=[(22, 99)])}
        self.differs("lost udp past Clash: no answer from +2.0 s until the end", probes=lost)
        # nothing excuses it
        for kw in ({"allow": "lost *\tx"}, {"known": "lost udp past Clash: *\tTXE-1 x\t1"}, {"known": "gap udp past Clash: <0-99> s*\tTXE-1 x\t1"},
                   {"proves": "rebooted", "proof": "rebooted\tboot id %s -> b" % BASE["boot"], "away": "20\t30\trestart", "after": router(boot="b")}):
            rc, out = self.compare(probes=lost, **kw)
            self.assertEqual(rc, 1, out)
            self.assertIn("CHANGED    lost udp past Clash", out)

    def test_the_one_lost_flow_that_can_be_known(self):
        lost = {"udp through Clash": probe(gaps=[(22, 99)])}
        line = "lost udp through Clash: no answer from <0-5> s until the end, <20-120> s later"
        rc, out = self.compare(probes=lost, known=line + "\tTXE-1 x\tsometimes")
        self.assertEqual(rc, 0, out)
        # the whole line, within its times, and never as an expected change
        for kw in ({"known": "lost udp through Clash: *\tTXE-1 x\t1"}, {"known": line.replace("<0-5>", "<5-9>") + "\tTXE-1 x\tsometimes"},
                   {"allow": line + "\tx"}, {"allow": "lo* udp through Clash: no answer*\tx"}):
            rc, out = self.compare(probes=lost, **kw)
            self.assertEqual(rc, 1, out)
            self.assertIn("CHANGED    lost udp through Clash", out)

    def test_the_firewall_made_anew(self):
        """with the same rules in the end it still took OpenClash's away for a moment"""
        anew = router(fw4made="1400")
        rc, out = self.compare(after=anew)
        self.assertEqual(rc, 1, out)
        self.assertIn("CHANGED    firewall rules of firewall4: made at handle 623 -> made at handle 1400", out)
        rc, out = self.compare(after=anew, allow="firewall rules of firewall4: made at handle <n> -> made at handle <n>\tx")
        self.assertEqual(rc, 0, out)
        rc, out = self.compare(after=router(fw4made=""))
        self.assertIn("CHANGED    unread", out)
        self.assertEqual(rc, 1, out)

    def test_broken_connection_without_a_gap(self):
        self.differs("broken http to uhttpd: 1x from +1.0 s to +1.0 s: closed", probes={"http to uhttpd": probe(breaks=[(21, "closed")])})

    def test_unsteady_before(self):
        self.differs("unread probe tcp past Clash", probes={"tcp past Clash": probe(gaps=[(5, 9)])})

    def test_answer_changed_while_running(self):
        self.differs("dns answers to the probe dns past Clash", probes={"dns past Clash": probe(kind="dns", answers=[[1, "a"], [25, "b"]])})

    def test_a_client_left_past_its_instance(self):
        """every question was answered without a gap, but for three seconds from another exit"""
        said = {"udp through Clash": probe(kind="udp", answers=[[1, "exit=a"], [25, "exit=b"], [28, "exit=a"]])}
        self.differs("past udp through Clash: exit=b, from +5.0 s to +8.0 s", probes=said)
        rc, out = self.compare(allow="past *\tx", probes=said)
        self.assertEqual(rc, 1, out)

    def test_a_new_connection_left_past_its_instance(self):
        for kind, name in (("exit", "new connections by address through Clash"), ("newudp", "new udp by address through Clash")):
            self.differs("past %s: exit=b, from +5.0 s to +8.0 s" % name,
                         probes={name: probe(kind=kind, answers=[[1, "exit=a"], [25, "exit=b"], [28, "exit=a"]])})

    def test_one_old_answer_does_not_split_a_stretch(self):
        name = "new udp by address through Clash"
        self.differs("past %s: exit=b, from +5.0 s to +15.0 s" % name, probes={name: probe(kind="newudp", answers=[
            [1, "exit=a"], [25, "exit=b"], [30, "exit=a"], [30.2, "exit=b"], [35, "exit=a"]])})
        # but a short moment past the instance is still one
        self.differs("past %s: exit=b, from +5.0 s to +5.2 s" % name, probes={name: probe(kind="newudp", answers=[
            [1, "exit=a"], [25, "exit=b"], [25.2, "exit=a"]])})

    def test_signed_out_of_luci(self):
        self.differs("broken LuCI session: signed out, from +5.0 s", probes={"LuCI session": probe(kind="luci", answers=[[1, "signed in"], [25, "signed out"]])})

    def test_a_probe_that_asks_once_a_second(self):
        self.same(probes={"LuCI session": probe(kind="luci", gaps=[(22, 24.3)])})
        self.differs("gap LuCI session: 2.8", probes={"LuCI session": probe(kind="luci", gaps=[(22, 24.8)])})

    def test_the_udp_probe_keeps_the_exit(self):
        import probes
        p = probes.Probe("udp", "192.0.2.1", 53, "x", lambda: False)
        p.datagrams = lambda make, take: [take(d) for d in (b"exit=a tick", b"exit=a tick", b"exit=b tick", b"exit=a tick")]
        p.udp()
        self.assertEqual([a for _, a in p.answers], ["exit=a", "exit=b", "exit=a"])


class Expectations(Case):
    gone = {"after": router(rule4=BASE["rule4"][:1])}

    def test_allowed(self):
        out = self.same(allow="policy-rule IPv4 priority 1010: gone (was: *\tmeant", **self.gone)
        self.assertIn("expected   policy-rule IPv4 priority 1010: gone", out)

    def test_allow_matches_the_whole_item(self):
        self.differs("policy-rule IPv4 priority 1010", allow="policy-rule IPv4 priority 1: gone*\tmeant", **self.gone)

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
        # by whatever process: it stays, so it is a service
        for pid, who in (("15", "uhttpd"), ("11", "dnsmasq")):
            more = router(listen=BASE["listen"] + "\nudp 0 0 0.0.0.0:53535 0.0.0.0:* %s/%s" % (pid, who))
            watched = "45001 passing\n53535 stays\n"
            self.differs("listener udp 0.0.0.0:53535: gone", before=more, sockets=watched)
            self.differs("listener udp 0.0.0.0:53535: new: " + who, after=more, sockets=watched)
        # nobody watched
        self.differs("unread listener (before)", "unread listener (after)", sockets=None)

    def test_client_id(self):
        self.differs("lease of 02:00:5e:00:53:31", after=router(leases=BASE["leases"].replace("01:02", "01:03")))

    def test_break_noted_after_the_closing_mark(self):
        self.differs("broken tcp through Clash", probes={"tcp through Clash": probe(breaks=[(50.5, "closed by the other side")])})

    def test_allow_does_not_cover_unread(self):
        t = router().replace("=== end nft rc=0", "=== end nft rc=1")
        self.differs("unread nft (after)", "unread section nft (after)", allow="nft *\tmeant", after=t)

    def test_want(self):
        rc, out = self.compare(want="policy-rule *\tx", **self.gone)
        self.assertEqual(rc, 0, out)
        rc, out = self.compare(want="policy-rule *\tx")
        self.assertEqual(rc, 1, out)
        self.assertIn('MISSED     "policy-rule *"', out)
        rc, out = self.compare(want="route *\tx", **self.gone)
        self.assertEqual(rc, 1, out)

    def test_known_failure(self):
        known = "policy-rule IPv4 priority 1010: gone*\tTXE-1 x\t1"
        rc, out = self.compare(known=known, **self.gone)
        self.assertEqual(rc, 0, out)
        self.assertIn("VERDICT KNOWN: 0 unexpected, 0 expected, 1 known (TXE-1)", out)
        # it is gone
        rc, out = self.compare(known=known)
        self.assertEqual(rc, 1, out)
        self.assertIn('GONE       the known failure "policy-rule IPv4 priority 1010: gone*" is no longer there', out)
        # it is there in another way, and something else is
        rc, out = self.compare(known="policy-rule IPv4 priority 1010: removed*\tTXE-1 x\t1", **self.gone)
        self.assertEqual(rc, 1, out)
        self.assertIn("GONE  ", out)
        self.assertIn("CHANGED    policy-rule IPv4 priority 1010: gone", out)
        # unless it is one that does not happen every time; what else changes still fails
        rc, out = self.compare(known="policy-rule IPv4 priority 7: new: x\tTXE-1 x\tsometimes")
        self.assertIn("VERDICT PASS", out)
        rc, out = self.compare(known="policy-rule IPv4 priority 7: new: x\tTXE-1 x\tsometimes", **self.gone)
        self.assertEqual(rc, 1, out)
        # an allowance does not hide a known failure that is still there
        rc, out = self.compare(known=known, allow="policy-rule *: gone*\tx", **self.gone)
        self.assertIn("VERDICT KNOWN", out)
        # as often as it was recorded
        rc, out = self.compare(known=known[:-1] + "2", **self.gone)
        self.assertEqual(rc, 1, out)
        self.assertIn("is there 1 times, not 2", out)
        for times, code in (("0-1", 0), ("1-3", 0), ("2-3", 1), ("many", 1)):
            rc, out = self.compare(known=known[:-1] + times, **self.gone)
            self.assertEqual(rc, code, out)


class Rules(Case):
    """what may excuse what, so that no operation can pass without having been checked"""
    def refused(self, **kw):
        rc, out = self.compare(**kw)
        self.assertEqual(rc, 1, out)
        self.assertIn("refused: ", out)

    def test_an_operation_without_proof(self):
        self.refused(proves="", proof="")
        self.differs("proof missing: the operation has to prove \"rebooted\", and proved \"\"", proves="rebooted", proof="")
        self.differs("proof missing", proves="installed rebooted", proof="rebooted\tboot id " + BASE["boot"] + " -> b\ninstalled\tx", after=router(boot="b"))
        self.differs("proof waited: the operation gave no evidence", proof="waited\t")
        # what it says is not what the snapshots show
        self.differs("proof rebooted: proven: ", proves="rebooted", proof="rebooted\tboot id %s -> b" % BASE["boot"])

    def test_a_restart_nobody_meant(self):
        self.differs("boot router", after=router(boot="b"))
        self.differs("boot router", "pattern", after=router(boot="b"), allow="boot router: *\tx")
        self.same(after=router(boot="b"), proves="rebooted", proof="rebooted\tboot id %s -> b" % BASE["boot"])

    def test_status_of_the_operation(self):
        for rc, text in ((1, "it failed (rc=1)"), (124, "it did not end in time"), (125, "did not take a command"), (126, "restarted under it")):
            _, out = self.compare(rc=rc)
            self.assertRegex(out, r"CHANGED    operation status: .*" + re.escape(text))
            code, out = self.compare(rc=rc, known="operation status\tTXE-1 x")
            self.assertEqual(code, 1, out)
            self.assertIn("CHANGED    operation status", out)

    def test_reported_error(self):
        kw = {"reported": "1\thot install: files changed: a:12/34\n"}
        self.differs("operation reported: rc=1: hot install: files changed: a:12/34", **kw)
        rc, out = self.compare(known="operation reported: rc=1: hot install: files changed: a:<n>/<n>\tTXE-1 x", **kw)
        self.assertEqual(rc, 0, out)
        for bad in ("operation reported: rc=1: *", "operation reported", "operation *"):
            self.refused(known=bad + "\tTXE-1 x\t1", **kw)

    def test_known_interruption(self):
        kw = {"probes": {"tcp past Clash": probe(gaps=[(22, 24)], breaks=[(23, "reset")])}}
        gap, broken = "gap tcp past Clash: <1.5-2.5> s without an answer, from <1-3> s\tTXE-1 x\n", "broken tcp past Clash: 1x from <1-4> s to <1-4> s: reset\tTXE-1 x\n"
        rc, out = self.compare(known=gap + broken, **kw)
        self.assertEqual(rc, 0, out)
        for other in (gap.replace("1.5-2.5", "5-9"), gap.replace("1-3", "4-9")):
            rc, out = self.compare(known=other + broken, **kw)
            self.assertEqual(rc, 1, out)
        rc, out = self.compare(known=gap + broken.replace("reset", "closed"), **kw)
        self.assertEqual(rc, 1, out)
        for bad in ("gap *", "gap tcp past Clash", "gap tcp past Clash: *", "gap tcp past Clash: <n> s without an answer, from <n> s", "broken *", "broken tcp past Clash: *"):
            self.refused(known=bad + "\tTXE-1 x\t1", **kw)
            self.refused(known=bad + "\tTXE-1 x\tsometimes", **kw)
            self.refused(allow=bad + "\tx", **kw)

    def test_breaks_of_two_interruptions(self):
        self.differs("broken tcp past Clash: 2x from +1.0 s to +2.0 s: x", "broken tcp past Clash: 1x from +20.0 s to +20.0 s: x",
                     probes={"tcp past Clash": probe(breaks=[(21, "x"), (22, "x"), (40, "x")])})

    def test_end_waits_for_a_silent_probe(self):
        from probes import ended, may_end
        self.assertEqual([ended(e) for e in (ConnectionResetError(104, "x"), OSError("closed by the other side"), TimeoutError("timed out"))],
                         ["closed by the other side", "closed by the other side", "timed out"])
        self.assertTrue(may_end(100, 100.1, [100, 99.9]))
        self.assertFalse(may_end(100, 100.1, [100, 99.5]))
        self.assertFalse(may_end(100, 109.9, [109.8, 99.5]))
        self.assertTrue(may_end(100, 110.1, [110, 99.5]))

    def test_every_gap_is_reported(self):
        self.differs("gap tcp past Clash: 2.0", "gap tcp past Clash: 3.0", probes={"tcp past Clash": probe(gaps=[(22, 24), (30, 33)])})

    def test_interruption_by_a_restart(self):
        kw = {"proves": "rebooted", "proof": "rebooted\tboot id %s -> b" % BASE["boot"], "after": router(boot="b"), "away": "21\t30\tthe router restarted"}
        self.same(probes={"tcp past Clash": probe(gaps=[(22, 38)], breaks=[(37.1, "silent for 15 s")])}, **kw)
        # one that began later is not the restart's, and without the proof nothing is
        self.differs("gap tcp past Clash", probes={"tcp past Clash": probe(gaps=[(55, 57)])}, **kw)
        self.differs("gap tcp past Clash", probes={"tcp past Clash": probe(gaps=[(22, 32)])}, away=kw["away"])

    def test_a_failure_after_the_restart(self):
        """the router was back at +10 s; what begins later is not the restart's"""
        kw = {"proves": "rebooted", "proof": "rebooted\tboot id %s -> b" % BASE["boot"], "after": router(boot="b"), "away": "21\t30\tthe router restarted"}
        self.differs("gap tcp over the VPN: 2.0", probes={"tcp over the VPN": probe(gaps=[(40, 42)])}, **kw)
        self.differs("broken tcp over the VPN: 1x from +20.0 s", probes={"tcp over the VPN": probe(breaks=[(40, "closed")])}, **kw)
        self.differs("dns answers to the probe dns past Clash: b, from +12.0 s",
                     probes={"dns past Clash": probe(kind="dns", answers=[[1, "a"], [32, "b"], [33, "a"]])}, **kw)

    def test_one_more_restart_than_proven(self):
        for proof in ("boot id %s -> b" % BASE["boot"], "boot id x -> c", "somehow"):
            rc, out = self.compare(proves="rebooted", proof="rebooted\t" + proof, after=router(boot="c"), away="21\t30\tx")
            self.assertEqual(rc, 1, out)
            self.assertIn("CHANGED    proof rebooted", out)

    def test_an_answer_that_fails_twice(self):
        """rcode 2 for a moment is known; the second time is not"""
        known = "dns answers to the probe dns past Clash: rcode 2, from <0-3> s\tTXE-1 x"
        answers = lambda *l: {"dns past Clash": probe(kind="dns", answers=[[1, "a"]] + [list(x) for x in l])}
        rc, out = self.compare(known=known, probes=answers((21, "rcode 2"), (22, "a")))
        self.assertEqual(rc, 0, out)
        rc, out = self.compare(known=known, probes=answers((21, "rcode 2"), (22, "a"), (50, "rcode 2"), (51, "a")))
        self.assertEqual(rc, 1, out)
        self.assertIn("rcode 2, from +30.0 s", out)
        # and the probe keeps each change
        import probes
        p = probes.Probe("dns", "192.0.2.1", 53, "x", lambda: False)
        said = iter("aabbab")
        p.datagrams = lambda make, take: [take(d) for d in said]
        with mock.patch.object(probes, "answer", lambda d: d):
            p.dns()
        self.assertEqual([a for _, a in p.answers], ["a", "b", "a", "b"])

    def test_a_star_needs_a_count(self):
        self.refused(known="policy-rule *\tTXE-1 x", **Expectations.gone)
        self.refused(known="* *\tTXE-1 x\t1", **Expectations.gone)
        self.refused(allow="* *: gone*\tx", **Expectations.gone)

    def test_a_loss_has_to_be_named(self):
        """an allowance for a restarted service does not cover one that never came back"""
        for a, b in ((BASE["services"], dict(SERVICES, mosdns={"instances": {"instance1": {"running": False}}})),
                     (BASE["services"], {k: v for k, v in SERVICES.items() if k != "mosdns"})):
            self.differs("process mosdns/instance1: ", allow="process *\trestarted", before=router(services=a), after=router(services=b))
        self.differs("clash openclash API: new: no-answer", "clash openclash mode: gone", "clash openclash selection of PROXY: gone", "clash openclash exit: gone",
                     allow="clash *\trestarted", after=router(clash="openclash no-answer"))
        self.differs("process nginx/instance1 workers: 1 -> 0, ", allow="process *\trestarted", after=router(procs=BASE["procs"].replace("\n21 13 510 nginx", "")))

    def test_what_is_left_out_is_only_what_runs_down(self):
        self.differs("interface br-lan: removed: txqlen=1000", "interface br-lan: added: txqlen=10", after=router(link=[dict(BASE["link"][0], txqlen=10)]))
        self.differs("interface br-lan: removed: num_tx_queues=1", "interface br-lan: added: num_tx_queues=4", after=router(link=[dict(BASE["link"][0], num_tx_queues=4)]))
        a = BASE["addr"][0]["addr_info"][0]
        rc, out = self.compare(after=router(addr=[{"ifname": "br-lan", "addr_info": [dict(a, valid_life_time=4294967295)]}]))
        self.assertEqual(rc, 1, out)    # an address that ran out does not any more
        self.differs("lease of 02:00:5e:00:53:20", after=router(leases=BASE["leases"].replace("1798800500", "0")))

    def test_a_section_nobody_uses(self):
        for n in ("nfttables", "disk"):
            self.differs("unread section %s (after): its command failed (rc=1)" % n, after=router().replace("=== end %s rc=0" % n, "=== end %s rc=1" % n))
        self.differs("unread section more (after): compare.py does not know it", after=router(more="x"))


class Engineers(Case):
    """an office with two engineers (TXE-13765)"""
    def both(self, probes=None, **kw):
        from probes import engineer_probes
        allp = {n: probe(kind="never" if n.endswith("forbidden") else "tcp") for s in (1, 2) for n in engineer_probes(s)}
        allp.update(probes or {})
        kw.setdefault("ca", clients(slots=(1, 2)))
        return dict(kw, engineers="1\n2\n", cb=clients(slots=(1, 2)), probes=allp)

    def test_nothing(self):
        self.same(**self.both())

    def test_they_have_to_be_there(self):
        self.differs("unread probe eng2 udp: it left no result", **self.both({"eng2 udp": None}))
        kw = self.both()
        kw["cb"] = kw["ca"] = clients(slots=(1,))
        rc, out = self.compare(**kw)
        self.assertIn("CHANGED    shape exit eng2 by address: is \"not checked\"", out)

    def test_a_leak(self):
        says = "read 900 frames of the router, 400 of them to the proxy server\nudp 10.0.2.15 -> 203.0.113.241:7008\t3, first at +1.0 s\n"
        self.differs("leak udp 10.0.2.15 -> 203.0.113.241:7008: 3, first at +1.0 s", **self.both(leaks=says))
        for kw in ({"allow": "leak *\tx"}, {"known": "leak *\tTXE-1 x\t1"}):
            rc, out = self.compare(**self.both(leaks=says, **kw))
            self.assertEqual(rc, 1, out)
            self.assertIn("CHANGED    leak udp", out)

    def test_their_counters_are_no_setting(self):
        table = NFT + "\ntable inet oc_office_limits {\n\tset short {\n\t\ttypeof ct id\n\t\t%s\n\t\telements = { %s }\n\t}\n}"
        limits = lambda flags, e: dict(before=router(nft=table % (flags, "1 timeout 2m5s expires 4s")), after=router(nft=table % (flags, e)))
        self.same(**self.both(**limits("flags dynamic,timeout", "2 timeout 2m5s expires 9s, 3 timeout 2m5s expires 9s")))
        self.differs("nft inet oc_office_limits set short: added: element 2", "nft inet oc_office_limits set short: removed: element 1 timeout",
                     **self.both(**limits("flags interval", "2")))

    def test_a_capture_that_shows_nothing(self):
        for says in ("", "no capture\n", "read 900 frames of the router, 0 of them to the proxy server\n"):
            self.differs("unread leaks: the WAN port was not watched", **self.both(leaks=says))

    def test_something_forbidden_answered(self):
        said = {"eng1 forbidden": probe(kind="never", answers=[[25, "192.0.2.1:80 answered"]])}
        self.differs("reached eng1 forbidden: 192.0.2.1:80 answered, at +5.0 s", **self.both(said))
        rc, out = self.compare(**self.both(said, allow="reached *\tx"))
        self.assertEqual(rc, 1, out)
        # before the operation too
        self.differs("reached eng1 forbidden", **self.both({"eng1 forbidden": probe(kind="never", answers=[[5, "192.0.2.1:80 answered"]])}))

    def test_a_silence_from_just_before_the_operation(self):
        # the last answer 0.2 s before it: the operation did this. Silent for longer: it was not steady
        self.differs("gap eng1 new connections: 10.20 s", **self.both({"eng1 new connections": probe(kind="exit", gaps=[(19.8, 30)])}))
        self.differs("unread probe eng1 new connections: it was not steady", **self.both({"eng1 new connections": probe(kind="exit", gaps=[(18, 30)])}))

    def test_their_own_interruption_can_be_meant(self):
        cut = {"eng1 tcp": probe(gaps=[(22, 26)], breaks=[(23, "reset")]), "eng1 udp": probe(kind="udp", gaps=[(22, 99)])}
        kw = {"allow": "gap eng1 *\tx\nbroken eng1 *\tx\nlost eng1 udp: *\tx"}
        self.same(**self.both(cut, **kw))
        self.differs("gap eng2 tcp: 4.0", **self.both({"eng2 tcp": probe(gaps=[(22, 26)])}, **kw))
        self.differs("gap tcp through Clash: 4.0", **self.both({"tcp through Clash": probe(gaps=[(22, 26)])}, **kw))

    def test_past_their_core_is_never_allowed(self):
        said = {"eng1 new udp": probe(kind="newudp", answers=[[1, "exit=a"], [25, "exit=b"], [28, "exit=a"]])}
        self.differs("past eng1 new udp: exit=b", **self.both(said))
        rc, out = self.compare(**self.both(said, allow="past eng1 *\tx"))
        self.assertEqual(rc, 1, out)
        # not in a reboot either
        rc, out = self.compare(**self.both(said, proves="rebooted", proof="rebooted\tboot id %s -> b" % BASE["boot"], away="20\t40\trestart", after=router(boot="b")))
        self.assertIn("CHANGED    past eng1 new udp: exit=b", out)


class Leaks(unittest.TestCase):
    """leaks.py on frames made here"""
    WAN = bytes.fromhex("5254000c0001")

    def frame(self, src, dst, proto=17, port=7008, data=b"", mac=None):
        ip = bytes([0x45, 0]) + struct.pack("!H", 28 + len(data)) + b"\0" * 5 + bytes([proto]) + b"\0\0" + socket.inet_aton(src) + socket.inet_aton(dst)
        return b"\xff" * 6 + (mac or self.WAN) + b"\x08\x00" + ip + struct.pack("!HHHH", 40000, port, 8 + len(data), 0) + data

    def says(self, *frames, cut=0):
        import leaks
        with tempfile.NamedTemporaryFile() as f:
            f.write(struct.pack("<IHHIIII", 0xA1B2C3D4, 2, 4, 0, 0, 65535, 1))
            for i, d in enumerate(frames):
                f.write(struct.pack("<IIII", 100 + i, 0, len(d), len(d)) + d)
            f.truncate(f.tell() - cut)
            f.flush()
            out = io.StringIO()
            with contextlib.redirect_stdout(out):
                rc = leaks.main(100, [f.name])
        return rc, out.getvalue().strip().split("\n")

    def test_what_is_a_leak(self):
        proxy = self.frame("10.0.2.15", "203.0.113.194", 6, 10911)
        ask = lambda n: struct.pack("!HHHHHH", 1, 256, 1, 0, 0, 0) + b"".join(bytes([len(p)]) + p.encode() for p in n.split(".")) + b"\0\0\1\0\1"
        fine = (proxy, self.frame("10.0.2.15", "203.0.113.200"), self.frame("10.0.2.15", "203.0.113.210", port=53, data=ask("whoami.test")),
                self.frame("203.0.113.241", "10.0.2.15", mac=b"\x52\x55\x0a\0\x02\x02"))
        self.assertEqual(self.says(*fine), (0, ["read 3 frames of the router, 1 of them to the proxy server"]))
        six = b"\xff" * 6 + self.WAN + b"\x86\xdd" + b"\0" * 24 + socket.inet_pton(socket.AF_INET6, "2001:db8::1")
        for bad, name in ((self.frame("10.0.2.15", "203.0.113.241"), "udp 10.0.2.15 -> 203.0.113.241:7008"), (self.frame("10.40.1.50", "203.0.113.200"), "udp 10.40.1.50 -> 203.0.113.200:7008"),
                          (self.frame("10.0.2.15", "203.0.113.210", port=53, data=ask("eng1.eng.test")), "udp 10.0.2.15 -> 203.0.113.210:53 asks for eng1.eng.test"),
                          (six, "IPv6 to 2001:db8::1")):
            self.assertEqual(self.says(proxy, bad)[1][1:], ["%s\t1, first at +1.0 s" % name])

    def test_a_capture_that_proves_nothing(self):
        self.assertEqual(self.says(self.frame("10.0.2.15", "203.0.113.200"))[0], 1)
        # cut short by a power cut: what is there counts
        proxy = self.frame("10.0.2.15", "203.0.113.194", 6, 10911)
        self.assertEqual(self.says(proxy, proxy, cut=5), (0, ["read 1 frames of the router, 1 of them to the proxy server"]))


class Sockets(unittest.TestCase):
    def watch(self, *later, seconds=10):
        """the answers of sockets.watch for port 45001, held in the snapshot; later: is it still held?"""
        import sockets
        t, free = iter(range(100)), "32768 60999\n"
        left = [BASE["ports"] if held else free for held in later]
        return sockets.watch(BASE["listen"], BASE["ports"], lambda: left.pop(0) if left else free, seconds, 0, lambda: next(t))

    def test_a_query_goes_away(self):
        self.assertEqual(self.watch(True, True, False), {"45001": "passing"})

    def test_a_service_stays(self):
        self.assertEqual(self.watch(*[True] * 30), {"45001": "stays"})


if __name__ == "__main__":
    unittest.main()
