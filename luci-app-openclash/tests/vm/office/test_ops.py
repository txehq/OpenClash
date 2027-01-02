#!/usr/bin/env python3
"""Tests of inside/lib.sh, the operations and the pin check without a VM (TXE-13741), in the test
container (office.sh --tests): an operation that did not happen must never pass. The router is this
container: vm() runs its command here, and each test takes away what should fail."""
import os
import subprocess
import sys
import tempfile
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
sys.dont_write_bytecode = True
sys.path.insert(0, HERE)
import test_compare as tc  # noqa: E402

PRELUDE = """
. %(here)s/inside/lib.sh
OFF=%(here)s
OUT=$T IMG=$T/vm.img STOCK=$T/s.ipk PACKAGE=$T/p.ipk RELEASE=$T/p.ipk
for f in allow want known proves proof away reported; do : > $OUT/$f; done
mkdir -p $T/bin; printf '#!/bin/sh\\nexec /bin/sleep 0.01\\n' > $T/bin/sleep; chmod +x $T/bin/sleep; PATH=$T/bin:$PATH
vm() { sh -c "$*"; }
office_ready() { :; }; core_ready() { :; }; boot() { :; }; put_package() { :; }; hot_helper() { :; }
""" % {"here": HERE}


class Case(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.t = self.tmp.name

    def sh(self, script, **env):
        p = subprocess.run(["bash", "-c", PRELUDE + script], capture_output=True, text=True, timeout=100,
                           env=dict(os.environ, T=self.t, **env))
        return p.returncode, p.stdout + p.stderr

    def file(self, n):
        try:
            with open(os.path.join(self.t, n)) as f:
                return f.read()
        except OSError:
            return ""

    def fails(self, script, says=""):
        rc, out = self.sh(script)
        self.assertNotEqual(rc, 0, "it passed: " + out)
        self.assertIn(says, out)
        self.assertEqual(self.file("proof"), "", out)
        return out


class Remote(Case):
    def test_dispatch_fails(self):
        """ssh does not get through for the new command; an earlier one's status 0 is still there"""
        self.fails('echo 0 > /tmp/office-op.out.rc; echo old > /tmp/office-op.out\\n'.replace("\\n", "\n") +
                   'vm() { case "$1" in "cat > "*) return 255 ;; *) sh -c "$*" ;; esac; }\non_router 3 "echo new"', "could not start")

    def test_status_and_output(self):
        for n in (0, 3):
            rc, out = self.sh('on_router 20 "echo said; exit %d"' % n)
            self.assertEqual((rc, out), (n, "said\n"))

    def test_timeout_and_restart(self):
        rc, out = self.sh('on_router 3 "/bin/sleep 5"')
        self.assertEqual(rc, 124, out)
        rc, out = self.sh('vm() { case "$1" in *boot_id*.rc*|*.rc*boot_id*) echo other-boot ;; *) sh -c "$*" ;; esac; }\non_router 3 "/bin/sleep 5"')
        self.assertEqual(rc, 126, out)

    def test_command_the_router_lacks(self):
        rc, out = self.sh('on_router 20 "no-such-kill -9 1; true"')
        self.assertEqual(rc, 127, out)

    def test_reports(self):
        rc, out = self.sh('reports on_router 20 "echo why; exit 1"')
        self.assertEqual((rc, self.file("reported")), (0, "1\twhy\n"), out)
        rc, out = self.sh('reports on_router 2 "/bin/sleep 5"')
        self.assertEqual(rc, 124, out)

    def test_vmrun(self):
        self.fails('touch /tmp/x1.out.done; echo old > /tmp/x1.out; vm() { case "$1" in *detached*) return 255 ;; *) sh -c "$*" ;; esac; }\nvmrun x1 4 "echo new"')


class Happened(Case):
    def test_reboot(self):
        self.fails("vm() { case \"$*\" in *reboot*) echo started ;; *) sh -c \"$*\" ;; esac; }\nreboot_router")

    def test_reboot_dispatch_fails(self):
        """ssh says "started" and then ends with an error, and the router restarts"""
        self.fails("""n=0; vm() { case "$*" in *"sleep 1; reboot"*) echo started; echo 1 > $T/up; return 255 ;;
            *boot_id*) if [ -f $T/up ]; then echo b; else echo a; fi ;; esac; }; reboot_router""", "not started")

    def test_router_restarts_twice(self):
        """boot b answers, and while the office comes back the router restarts again"""
        self.fails("""echo b > $T/id; vm() { cat $T/id; }; office_ready() { echo c > $T/id; }; router_back a 0""", "once more")

    def test_removed_with_a_core_left(self):
        """the settings are gone and the cores cannot be looked at, or one of them still runs"""
        for cores in ("return 255", "echo pid 7 started 9; echo pid 8 started 9"):
            self.fails("""core_of() { [ ! -f $T/asked ] && touch $T/asked && echo pid 7 started 9; }; rm -f $T/asked; on_router() { :; }
                cores_of() { %s; }; vm() { case "$*" in *openclash_2*gone*) echo "all is gone" ;; *pidof*) %s ;; *) sh -c "$*" ;; esac; }; instance2_remove""" % (cores, cores))

    def test_disk_still_full(self):
        """another process holds the file open; or df fails"""
        head = "head -c 100000 /dev/zero > $T/fill; "
        for df in ("echo h; echo d 1 1 0 x", "exit 1"):
            self.fails(head + "df() { %s; }; export -f df; vm() { bash -c \"$*\"; }; free_disk / $T/fill" % df)
        rc, out = self.sh(head + "df() { echo h; if [ -e $T/fill ]; then echo d 1 1 0 x; else echo d 1 1 97 x; fi; }; export -f df; vm() { bash -c \"$*\"; }; free_disk / $T/fill")
        self.assertEqual(rc, 0, out)

    def test_power_cut_without_the_interruption_point(self):
        """the installer never gets to replacing the files"""
        self.fails("""setsid /bin/sleep 60 < /dev/null > /dev/null 2>&1 & echo $! > $IMG.pid
            vm() { case "$*" in *office-cut*|*office-kill*) return 1 ;; *) sh -c "$*" ;; esac; }
            if declare -F install_power_cut >/dev/null; then install_power_cut $PACKAGE; else hot_install_killed $PACKAGE power; fi""")

    def test_crash_without_a_core(self):
        self.fails(". %s/ops/crash.sh; (set -e; op)" % HERE)

    def test_kill_without_a_process(self):
        """the install was stopped, and then there is nothing to kill"""
        for how in ("", "opkg"):
            self.fails("install_stopped() { echo stopped; }; pgrep() { :; }; install_killed $PACKAGE %s" % how, "to kill")

    def test_installed(self):
        """the installer ends well and the package is the old one"""
        self.fails("""vm() { case "$*" in *opkg/status*) echo "0.48.002 install user installed 17 " ;; *sha256sum*) echo aa ;; *) sh -c "$*" ;; esac; }
            ipk_field() { echo 0.48.002_p1; }; ipk_sha() { echo aa; }; on_router() { :; }; (set -e; hot_install x)""")


class Excuses(Case):
    """what an operation's file lets pass, given to the comparer"""
    def verdict(self, op, **kw):
        rc, out = self.sh(". %s/ops/%s.sh" % (HERE, op))
        self.assertEqual(rc, 0, out)
        return tc.Case().compare(allow=self.file("allow"), known=self.file("known"), **kw)[1]

    def test_tmp_full_hides_a_lost_vpn(self):
        out = self.verdict("tmp-full", probes={"tcp over the VPN": tc.probe(gaps=[(22, 99)], breaks=[(23, "timed out")])})
        self.assertRegex(out, r"CHANGED    (lost|gap) tcp over the VPN")
        self.assertRegex(out, r"CHANGED    broken tcp over the VPN")

    def test_crash_hides_a_lost_instance(self):
        two = dict(tc.SERVICES, openclash_2={"instances": {"openclash_2": {"running": True, "pid": 16}}})
        procs = tc.BASE["procs"] + "\n16 1 505 clash"
        clash = tc.BASE["clash"] + "\n" + tc.BASE["clash"].replace("openclash ", "openclash_2 ")
        before = tc.router(services=two, procs=procs, clash=clash, uci=tc.BASE["uci"] + "\nopenclash_2.config.enable='1'")
        two = dict(two, openclash_2={"instances": {"openclash_2": {"running": False}}})
        out = self.verdict("crash", before=before, after=tc.router(services=two, clash=tc.BASE["clash"] + "\nopenclash_2 no-answer"))
        for l in ("process openclash_2/openclash_2: ", "clash openclash_2 API: new: no-answer", "config openclash_2.config.enable: gone"):
            self.assertIn("CHANGED    " + l, out)

    def test_rollback_hides_a_timeout(self):
        for op in ("rollback-hot", "roundtrip"):
            self.assertRegex(self.verdict(op, rc=124), r"CHANGED    operation status: it failed \(rc=124\)")

    def test_configure_hides_a_policy_rule(self):
        rule = {"priority": 1234, "src": "203.0.113.64/27", "table": "200"}
        self.assertIn("CHANGED    policy-rule IPv4 priority 1234: new", self.verdict("configure", after=tc.router(rule4=tc.BASE["rule4"] + [rule])))
        rule = {"priority": 998, "src": "all", "fwmark": "0x163", "table": "355"}
        self.assertIn("expected   policy-rule IPv4 priority 998: new", self.verdict("configure", after=tc.router(rule4=tc.BASE["rule4"] + [rule])))

    def test_every_operation_has_a_proof(self):
        for n in sorted(os.listdir(os.path.join(HERE, "ops"))):
            with self.subTest(n):
                rc, out = self.sh(". %s/ops/%s; declare -F op" % (HERE, n))
                self.assertEqual(rc, 0, out)
                self.assertTrue(self.file("want" if n.startswith("selftest-") else "proves"), n)
                self.assertNotIn("refused", self.verdict(n[:-3]))


class Pins(Case):
    def pins(self, script):
        p = subprocess.run(["bash", "-c", "set -e; export OCVM_DIR=$T; mkdir -p $T/dl; . %s/../common-host.sh\n%s" % (HERE, script)],
                           capture_output=True, text=True, env=dict(os.environ, T=self.t))
        return p.returncode, p.stdout + p.stderr

    def test_manifest_that_cannot_be_read(self):
        rc, out = self.pins("fetch_pins $T/nothing-there || exit 1")
        self.assertNotEqual(rc, 0, out)
        self.assertNotIn("every sha256 as pinned", out)

    def test_file_that_cannot_be_put_in_place(self):
        rc, out = self.pins("""echo data > $T/src; echo "$(sha256sum < $T/src | cut -d' ' -f1) a.bin https://x.test/a" > $T/pins
            curl() { cp $T/src $T/dl/a.bin.part; }; mv() { return 1; }; fetch_pins $T/pins || exit 1""")
        self.assertNotEqual(rc, 0, out)

    def test_good_and_bad(self):
        make = """echo data > $T/dl/a.bin; s=$(sha256sum < $T/dl/a.bin | cut -d' ' -f1); curl() { return 22; }; """
        rc, out = self.pins(make + 'echo "$s a.bin https://x.test/a" > $T/pins; fetch_pins $T/pins || exit 1')
        self.assertEqual((rc, out), (0, "1 files, every sha256 as pinned\n"))
        for bad in ("# nothing", "$s a.bin", "${s%?}0 a.bin https://x.test/a"):
            rc, out = self.pins(make + 'echo "%s" > $T/pins; fetch_pins $T/pins || exit 1' % bad)
            self.assertNotEqual(rc, 0, out)


if __name__ == "__main__":
    unittest.main()
