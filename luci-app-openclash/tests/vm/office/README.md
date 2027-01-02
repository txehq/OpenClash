# The office network (TXE-13741)

A made-up copy of an office network in the test VM, and a check that an operation changed nothing
it was not meant to change: snapshot, operation with long-lived traffic running, snapshot, compare.

```
bash luci-app-openclash/tests/vm/office-up.sh               # build the office image (idempotent)
bash luci-app-openclash/tests/vm/office.sh                  # every operation and self-test
bash luci-app-openclash/tests/vm/office.sh install reboot   # some of them
bash luci-app-openclash/tests/vm/office.sh --package <ipk>  # another package than v0.48.002_p1
bash luci-app-openclash/tests/vm/office.sh --list
bash luci-app-openclash/tests/vm/office.sh --tests          # the tests of the check itself, no VM
```

`OCVM_DIR` is the state directory, as for `up.sh`. Container names start with its last part, so
setups in different directories run side by side. `down.sh` removes one.

`office.sh` exits 0 only if nothing failed; recorded failures are shown as `KNOWN`. Logs are in `$OCVM_DIR/office-runs/<time>/`:
`summary.txt`, one log per operation, and per operation both snapshots and the raw traffic times.
`--jobs <n>` (default 8) sets how many VMs run at once, `--keep` leaves the containers running.

The recorded failures are those of this repository's package. The released v0.48.002_p1, the default of
`--package`, also fails where a later fix made a line go away. Results: [first-run.md](first-run.md).

## The network

Every address is a documentation range and every name ends in `.test`.

| | |
|---|---|
| router | OpenWrt 24.10.3 x86_64, firewall4, stock luci-app-openclash 0.48.002 |
| LAN | `br-lan` 192.0.2.1/24; clients `laptop` (dynamic lease) and `printer` (static lease 192.0.2.20); router advertisements for 2001:db8:10::/64, Clash's IPv6 off |
| devices that come | `visitor` starts from nothing every 3 s, as a device that joins does; `annex` is there with instance 2 and is its client |
| lab | VLAN 20 on the LAN bridge, 198.51.100.1/24; client `lab`, past Clash (`lan_ac_black_ips`), its DNS is the test internet's |
| DNS of the LAN | AdGuard Home :53, then mosdns 127.0.0.1:5335, then Clash :7874 (fake-IP); `office.test` goes from AdGuard Home to dnsmasq :5453. No cache on the way |
| Clash | instance 1, catch-all, group PROXY with exit-A (selected) and exit-B |
| containers | `docker0` 203.0.113.0/27 and `br-dev0` 203.0.113.32/27 (unknown to netifd), nftables table `ip docker`, ports 8085 and 8086 published |
| VPN | `vpn0`, mark 0x2000, policy rules 1000 and 1010, route table 200, nftables table `inet office_vpn` |
| another office | `tailscale0`, as Tailscale makes it: policy rules 5210 to 5270, route table 52, its chains. 203.0.113.232/29 is behind it; the LAN gets there, the lab does not |
| port forward | port 7087 of the WAN goes to a service of the printer |
| WAN | three DNS servers of the provider, 203.0.113.210 to .212, the last with a route of its own. Software flow offloading is on |
| services on the router | nginx :8088, uhttpd and LuCI :80 |
| test internet | `inside/world.py`: 203.0.113.200 answers with the address it was asked from: .201 exit-A, .202 exit-B, .193 directly. The container has no default route, so nothing leaves it |

It differs from a real office in four ways: the containers are network namespaces with a container
engine's kind of bridges and rules, not dockerd; the VPN and the way to the other office are veth pairs
without encryption; the WAN is a plain Ethernet port, not PPPoE over a VLAN; and there is no Wi-Fi.

## What is compared

`inside/collect.sh` reads the router, `inside/clients.py` asks as the clients do.

| category | what |
|---|---|
| interface, address, route, policy-rule | all of them, every route table, IPv4 and IPv6 |
| nft | every table, chain, rule, set and element |
| process | pid and start time of every procd service, of nginx's and dnsmasq's workers, of procd and ubusd |
| lease | dnsmasq's leases, and what each client gets when it renews |
| ra | the router advertisement each network gets |
| dns | answers through each step of the chain, and past it |
| exit, bypass | the address each client, container and the router itself leaves from, TCP and UDP |
| internal | nginx (IPv4 and IPv6), uhttpd, LuCI, ssh, the published container, and what the lab must not reach |
| config, file | every uci option, the sha256 of every other file in `/etc` |
| listener, sysctl, package, clash | listening sockets, network sysctls, installed packages, each instance's mode and group selection |
| gap, broken | the long-lived traffic |
| firewall | whether firewall4 made its rules anew, which takes OpenClash's rules away for some seconds (`allow_fw4_made "<reason>"`) |
| past | the exit that each answer to the UDP probes and to the new connections by address names: another one than before, and when |
| leak, reached | only beside engineers ([below](#beside-engineers)) |

Meaning is compared, not text. Left out is only what was seen to change while nothing does: nftables
handles and counters, the time left of leases, addresses, routes and bridge timers, the number of
tracked connections, and the order of tables, chains, set elements, leases and routes. Whether something expires at all is compared, and
so are queue lengths and the order of the rules inside a chain. A UDP socket on a port of the kernel's
own range can be a DNS query or a service; `inside/sockets.py` watches each one for up to 100 s, and only
what goes away by itself is left out. A table that was deleted and made again with the same content is
printed as a note. All other differences are printed, one line each, and fail the check.

Seven more things fail it, and nothing can excuse them:

- **No proof.** The operation did not prove that it happened (below).
- **A failed operation.** A command failed, did not end in time or could not be started.
- **A probe without answers at the end.** An interruption may be known; one that lasts may not. A probe
  that is silent when the time is up gets ten more seconds.
- **A restart of the router** that the operation did not prove as its own.
- **Unread.** A source that is missing, empty, cut short or whose command failed is `unread`, also
  when it is unread in both snapshots.
- **An office that did not work before.** The first snapshot has to match `SHAPE` in
  `inside/compare.py` (right exits, blocked ad, bypass and so on).
- **An office that is not steady.** Two snapshots before the operation must be equal.

## Long-lived traffic

Twenty probes ask, most every 50 ms, from 15 s before the operation until 65 s after it (OpenClash's watchdog
acts every 60 s; 20 s for a self-test): TCP, UDP, DNS,
HTTP and new connections, through Clash, past Clash, to a container, over the VPN, to the other office and to the
router (`inside/probes.py`). For each, the report gives the longest time without an answer, when it
began, and whether the connection broke. Two of them open a new connection or a new UDP flow by address each
time and note the exit that the answer names: whoever asks by name while Clash is away gets silence, but whoever asks by
address leaves directly and is answered. Two are the administrator: an ssh session that sends back every
line, and a signed-in LuCI session, asked once a second.

**What it can see.** With nothing happening, no probe was ever silent for more than 0.07 s, and
the DNS chain of the LAN for no more than 0.20 s (about 200 runs of the first twelve probes). The run fails above 0.5 s
(`OFFICE_GAP_LIMIT`; 0.7 s for new UDP flows, which are made every 0.2 s, and 2.5 s for LuCI, because uhttpd alone lets a new connection wait a second now and then), so:

- an interruption longer than 0.5 s always fails the run, and is reported to about 0.05 s for UDP, DNS and new
  connections. TCP waits for its next retransmission, so an interruption of 1 s is reported as 1.5 to
  1.7 s on an open connection (`selftest-gap`);
- every interruption above the limit is a line of its own, not only the longest, and so are broken connections more than 10 s apart;
- a shorter one is visible in the printed table from about 0.1 s (0.2 s for the LAN's DNS chain), but
  does not fail the run;
- a connection that is closed or reset fails the run however short it was.

## Beside engineers

The operations `eng-*` and `life` run with engineers of `openclash-office` in the same office (TXE-13765,
[the plan](../../../../docs/office-system-test.md)). `router/engineers.sh` makes them: the real networks, by `netctl` in the state
directory (`go build -o "$OCVM_DIR/netctl" ./tests/vm/netctl` in `office/`), and instances 11 and up as their cores until the daemon makes those. `office-package` needs the built package as
`office.ipk` there, and so do `office-on` and `office-upgrade`; `eng31-*` and `load-*` need `OC_VM_MEM=4096 OC_VM_CPUS=4`. Each
has a device of its own, `eng1` and on, on VLAN 401 and up, and a profile that sends everything internal out directly, so
that only the router keeps the core away from it.

Everything above holds for the office as before. In addition:

- each device asks all the time, as the other clients do, and for everything it may not reach. An answer is `reached`;
- qemu writes every frame of the router's WAN port, and `inside/leaks.py` reads them. Engineers ask for an address and names that
  nobody else asks for, so what goes there directly is a `leak`. A capture without traffic to their proxy server is
  `unread`: it would show no leak either.

Nothing excuses `leak`, `reached` or an engineer's `past`, a reboot neither. What an operation does to one engineer's own
traffic can be allowed: `engineer_notices <slot> "<reason>"`.

An operation says `ENGINEERS=<n>` when they are there in both snapshots, and `DEVICES=<n>` when they come and go in between. `INSTANCE2=1` adds
instance 2 with a client of its own, and `WATCHED=0` leaves the capture out. `load-0`, `load-2` and `load-31` measure (`router/load.sh`): the numbers are in `load.txt` of the run.

## Adding an operation

An operation is a file in `ops/`. Its name is the name to run, its first line says what it does:

```sh
# an engineer suspended
proves suspended                                           # the evidence op has to give; required
allow "nft inet oc_office set blocked" "the engineer's address is blocked"   # meant to change
prepare() { hot_install "$PACKAGE" && create_engineer; }   # before the first snapshot; optional
op() {                                                     # between the two snapshots
   on_router 60 "oc-office suspend alice"
   prove suspended vm "oc-office show alice | grep 'state: suspended'"
}
```

It starts on a fresh office with stock OpenClash. `$PACKAGE` is the package under test, `$RELEASE` the
release v0.48.002_p1, `$STOCK` stock 0.48.002. `prepare` and `op` run under `set -e`: the first
command that fails ends them and fails the run. `inside/compare.py` enforces the rules below.

**Proof.** `proves <name>...` lists what `op` has to prove, in order. An operation without it is
refused, and one that gives other proofs fails. `prove <name> <command...>` gives one: the command
has to succeed, and what it prints is the evidence. Read the evidence from the router after the fact; the status of the
command that did the work is not evidence. These helpers of `inside/lib.sh` give it themselves:

| helper | proves | evidence |
|---|---|---|
| `hot_install <ipk>`, `opkg_install <ipk> [option]`, `hot_rollback`, `install_with <ipk> <command...>` | `installed` | a new record of opkg with this version, and the package's file on the router |
| `package_remove` | `removed` | opkg's record and the files are gone |
| `instance2_add`, `instance2_restart`, `instance2_remove` | `instance-added`, `-restarted`, `-removed` | the core's process, and that its API answers |
| `reboot_router` | `rebooted` | another boot id, the same one after the office and instance 1 work again; the snapshots have to be from these two boots |
| `install_killed <ipk> [opkg]` | `install-cut` | opkg stopped while it replaces files, before its record says installed and with its database whole; then it and the helper are killed, and are gone |
| `install_power_cut <ipk>` | `install-cut` `rebooted` | the same, then the power cut and another boot id |
| `fill_disk <mount> <file> <KiB left>`, `free_disk <mount> <file>` | `disk-full`, `disk-freed` | the free space; that the file was there until then, and that its space came back |

The operations about a safe install (TXE-13744) also read `router/helpers.sh`:

| helper | proves | evidence |
|---|---|---|
| `hot_refused <ipk> <reason>` | `refused` | status 1, "refused, nothing was changed: (reason)", and opkg's record is the same |
| `healed <ipk>` | `healed` | after a kill nobody does anything, and within a minute the files and opkg's record of this version are back, and nothing of the install is left |
| `evidence` | with `prove` | the line that a script on the router wrote after its own checks |

**Commands on the router.** `on_router <seconds> <command>` runs one detached from ssh and returns its
status; 124 is a timeout, 125 a command that could not be started, 126 a router that restarted, 127 a command the router does not have (its busybox has no `pkill`, `stat` or `usleep`, and `sleep` takes whole seconds only). `vm
<command>` is plain ssh.

**Changes that are meant.** `allow "<category> <item>" "<reason>"`. The text is what the report prints
before the colon, or all of it; `*` matches anything and `<n>` a number. Allow only what the operation is
for.
  - It never covers a loss: that something is gone or does not run has to be in the pattern (`...: gone*`).
    So an allowance for a restarted service (`allow_replaced "<service>/*" "<reason>"`) requires that it runs again.
  - It cannot cover an interruption or a broken connection. Only `reboot_router` and
    `install_power_cut` excuse one, if it began and ended while the router was proven to be away.

**Known failures.** `known "<category> <item>: <what changed>" "<ticket> <reason>" [<count>|<least>-<most>]` records a failure
that has a ticket. The run then ends with `KNOWN` instead of `FAIL`, as long as it is there, exactly as
often (once without a count). **When it is gone the run fails** (`GONE`) until the line is removed.
  - It is one exact symptom. With a `*` it needs the count.
  - For `gap`, `broken` and the answers to the DNS probe it is the whole line without `*`, with the measured numbers as ranges:
    `gap tcp through Clash: <15-20> s without an answer, from <0-3> s`.
  - For a command that is known to end with an error, put `reports` in front of it:
    `reports on_router 60 "..."`. Its status and last line are then `operation reported: rc=1: <line>`, which has to be a
    known failure. A timeout never is.
  - Of all losses only `lost udp through Clash` and `lost udp of the annex` may be known: an open UDP flow that left while Clash's rules were away was
    offloaded, and skips them from then on.
  - `sometimes` is the same for one exact line that does not appear in every run (0-1).

**Self-tests** (`selftest-*.sh`) make one deliberate change and use `want` instead of `proves`. One passes
only if each wanted change was found and nothing else was.

A new kind of state (another daemon's, another table's) goes into `collect.sh` as a section and into
`compare.py` as a reader (and into its `SECTIONS`), with a self-test.
