# The office network (TXE-13741)

A made-up copy of an office network in the test VM, and a check that an operation changed nothing
it was not meant to change: snapshot, operation with long-lived traffic running, snapshot, compare.

```
bash luci-app-openclash/tests/vm/office-up.sh               # build the office image (idempotent)
bash luci-app-openclash/tests/vm/office.sh                  # every operation and self-test
bash luci-app-openclash/tests/vm/office.sh install reboot   # some of them
bash luci-app-openclash/tests/vm/office.sh --package <ipk>  # another package than v0.48.002_p1
bash luci-app-openclash/tests/vm/office.sh --list
python3 luci-app-openclash/tests/vm/office/test_compare.py  # the comparer's tests, no VM
```

`OCVM_DIR` is the state directory, as for `up.sh`. Container names start with its last part, so
setups in different directories run side by side. `down.sh` removes one.

`office.sh` exits 0 only if nothing failed; recorded failures are shown as `KNOWN`. Logs are in `$OCVM_DIR/office-runs/<time>/`:
`summary.txt`, one log per operation, and per operation both snapshots and the raw traffic times.
`--jobs <n>` (default 8) sets how many VMs run at once, `--keep` leaves the containers running.

The results of v0.48.002_p1 are in [first-run.md](first-run.md).

## The network

Every address is a documentation range and every name ends in `.test`.

| | |
|---|---|
| router | OpenWrt 24.10.3 x86_64, firewall4, stock luci-app-openclash 0.48.002 |
| LAN | `br-lan` 192.0.2.1/24; clients `laptop` (dynamic lease) and `printer` (static lease 192.0.2.20); router advertisements for 2001:db8:10::/64, Clash's IPv6 off |
| lab | VLAN 20 on the LAN bridge, 198.51.100.1/24; client `lab`, past Clash (`lan_ac_black_ips`), its DNS is the test internet's |
| DNS of the LAN | AdGuard Home :53, then mosdns 127.0.0.1:5335, then Clash :7874 (fake-IP); `office.test` goes from AdGuard Home to dnsmasq :5453. No cache on the way |
| Clash | instance 1, catch-all, group PROXY with exit-A (selected) and exit-B |
| containers | `docker0` 203.0.113.0/27 and `br-dev0` 203.0.113.32/27 (unknown to netifd), nftables table `ip docker`, ports 8085 and 8086 published |
| VPN | `vpn0`, mark 0x2000, policy rules 1000 and 1010, route table 200, nftables table `inet office_vpn` |
| services on the router | nginx :8088, uhttpd and LuCI :80 |
| test internet | `inside/world.py`: 203.0.113.200 answers with the address it was asked from: .201 exit-A, .202 exit-B, .193 directly. The container has no default route, so nothing leaves it |

It differs from a real office in three ways: the containers are network namespaces with a container
engine's kind of bridges and rules, not dockerd; the VPN is a veth pair without encryption; and
there is no Wi-Fi.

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

Meaning is compared, not text. Not counted as a change: nftables handles and counters, lease expiry
times, IPv6 lifetimes, and the order of tables, chains, set elements, leases and routes. The order
of the rules inside a chain counts, because it decides what happens to a packet. A table that was
deleted and made again with the same content is printed as a note. All other differences are
printed, one line each, and fail the check.

Three more things fail it:

- **Unread.** A source that is missing, empty, cut short or whose command failed is `unread`, also
  when it is unread in both snapshots.
- **An office that did not work before.** The first snapshot has to match `SHAPE` in
  `inside/compare.py` (right exits, blocked ad, bypass and so on).
- **An office that is not steady.** Two snapshots before the operation must be equal.

## Long-lived traffic

Twelve probes ask every 50 ms, from 15 s before the operation until 65 s after it (OpenClash's watchdog
acts every 60 s; 20 s for a self-test): TCP, UDP, DNS,
HTTP and new connections, through Clash, past Clash, to a container, over the VPN and to the
router (`inside/probes.py`). For each, the report gives the longest time without an answer, when it
began, and whether the connection broke.

**What it can see.** With nothing happening, no probe was ever silent for more than 0.07 s, and
the DNS chain of the LAN for no more than 0.20 s (about 200 runs of the twelve probes). The run fails above 0.5 s
(`OFFICE_GAP_LIMIT`), so:

- an interruption longer than 0.5 s always fails the run, and is reported to about 0.05 s for UDP, DNS and new
  connections. TCP waits for its next retransmission, so an interruption of 1 s is reported as 1.5 to
  1.7 s on an open connection (`selftest-gap`);
- a shorter one is visible in the printed table from about 0.1 s (0.2 s for the LAN's DNS chain), but
  does not fail the run;
- a connection that is closed or reset fails the run however short it was.

## Adding an operation

An operation is a file in `ops/`. Its name is the name to run, its first line says what it does:

```sh
# an engineer suspended
allow "nft inet oc_office set blocked" "the engineer's address is blocked"   # meant to change
prepare() { hot_install "$PACKAGE" && create_engineer; }   # before the first snapshot; optional
op() { on_router 60 "oc-office suspend alice"; }           # between the two snapshots
```

- It starts on a fresh office with stock OpenClash. `$PACKAGE` is the package under test,
  `$RELEASE` the release v0.48.002_p1, `$STOCK` stock 0.48.002.
- `op` returns when the operation is done. If it returns non-zero the run fails.
- `on_router <seconds> <command>` runs a command on the router and returns its status. Other
  helpers (`hot_install`, `instance2_add`, `reboot_router`, ...) are in `inside/lib.sh`.
- `allow "<category> <item>" "<reason>"` names a change the operation is meant to make. The text is
  what the report prints before the colon, and `*` matches anything. Allow only what the operation
  is for. An interruption or a restarted service it is not for is a finding. `unread` cannot be
  allowed.
- `known "<category> <item>" "<ticket> <reason>"` records a failure that has a ticket. The run then
  ends with `KNOWN` instead of `FAIL`, as long as it is still there: **when nothing matches a line any
  more, the run fails** (`GONE`; so give what matters a line without a wildcard) until the line is removed, and anything else that changes fails it too. What an
  operation returns is compared as `operation status`. `sometimes` is the same for what does not
  happen in every run: it may be missing.
- A self-test (`selftest-*.sh`) makes one deliberate change and uses `want` instead. It passes only
  if each wanted change was found and nothing else was.

A new kind of state (another daemon's, another table's) goes into `collect.sh` as a section and into
`compare.py` as a reader, with a self-test.
