# Multiple OpenClash instances on one router

This fork (txehq/OpenClash, from upstream 0.48.002) can run several OpenClash
instances at once. Each instance has its own subscriptions, config files, mode,
ports, fake-ip range, rules, dashboard, logs and cron jobs, and serves only the
client source CIDRs you give it. The core binary and the GeoIP/GeoSite/ASN data
are shared.

Linear: TXE-12019; instances above 9: TXE-13739.

## Design

### What an instance is

An instance is a number N from 1 to the instance limit, which is 9 unless it is
raised ("Instances above 9" below). Instance 1 is the instance a stock install
already has, and it keeps every name and path it had in upstream 0.48.002.

| | instance 1 | instance N (from 2) |
|---|---|---|
| UCI package | `openclash` (`/etc/config/openclash`) | `openclash_N` (`/etc/config/openclash_N`) |
| init script / procd service | `/etc/init.d/openclash` | `/etc/init.d/openclash_N` (a generated two-line wrapper that sources `openclash`) |
| home dir (core `-d`) | `/etc/openclash` | `/etc/openclash_N` |
| logs | `/tmp/openclash.log`, `/tmp/openclash_start.log` | `/tmp/openclash_N.log`, `/tmp/openclash_N_start.log` |
| other temp files | `/tmp/openclash*`, `/tmp/yaml_*` | `/tmp/openclash_N*`, `/tmp/yaml_N_*` |
| watchdog procd service | `openclash-watchdog` | `openclash_N-watchdog` |
| cron tag | `#openclash-cron-task` | `#openclash_N-cron-task` |
| nftables objects in `inet fw4` | `openclash*` chains, `localnetwork`, `lan_ac_*`, ... sets | the same names prefixed `ocN_`, comments prefixed `[ocN]` |
| fwmark / route table | `0x162` | `0x162 + N - 1` up to 9; from 10 up its own, in its UCI file |

The instance is carried in one environment variable, `OC_INSTANCE`.

`/etc/init.d/openclash_N` is a generated file, not a symlink: `rc.common` names
the procd service after `readlink` of the script, so a symlink would register
every instance as the service `openclash`. The wrapper is `#!/bin/sh /etc/rc.common`
followed by `. /etc/init.d/openclash`; the code reads N from the wrapper's name.
`/usr/share/openclash/instance.sh` turns it into the names above (`OC_SFX`,
`OC_UCI`, `OC_ETC`, ...); `uci.sh` and `log.sh` source it, so every script of the
app gets the same names. The init script takes the instance from its own file
name (`openclash` = 1, `openclash_N` = N) and exports it, so the procd core,
the watchdog, cron jobs and every helper it runs inherit it. Cron lines carry
`OC_INSTANCE=N` in front of the command.

In LuCI, `luci/openclash_instance.lua` reads the selected instance from the
`oc_instance` cookie, checks that the instance exists (else falls back to 1),
and sets `OC_INSTANCE` in the LuCI process before any page or action runs, so
the shell commands a page starts act on the selected instance. The uhttpd Lua
state lives across requests, so nothing instance-specific is cached at module
level.

### Shared and per-instance files

`/etc/openclash_N` holds the instance's own `config/`, `custom/`, `overwrite/`,
`rule_provider/`, `proxy_provider/`, `history/`, `backup/` and `cache.db`. The
shared files are symlinks into `/etc/openclash`, refreshed at every start:
`core/`, `clash`, `Country.mmdb`, `GeoSite.dat`, `GeoIP.dat`, `geosite.dat`,
`geoip.dat`, `ASN.mmdb`, `GeoLite2-ASN.mmdb`, `Model.bin`,
`china_ip_route.ipset`, `china_ip6_route.ipset`. The scripts that download
shared data (core, GeoIP/GeoSite/ASN, China IP lists, LightGBM model,
dashboards, package update) always write into `/etc/openclash`, and they take
one lock for all instances (`/tmp/lock/openclash_chn.lock` and so on): two
instances starting at once would otherwise rewrite the same file under each
other.

### Source CIDRs

Each instance has a UCI list `config.instance_src_cidr` (IPv4 and IPv6 CIDRs).
When the list is set, every rule the instance puts in a prerouting-side `fw4`
base chain carries `ip saddr @openclash_src` (or `ip6 saddr @openclash_src6`), so
traffic from other sources never reaches the instance. Which rules those are is
one choice (`OC_GUARD_AWK` in `nft.sh`), used when rules are added and when they
are checked: every rule in `dstnat` and `mangle_prerouting` (the jumps to the
instance's chains, the DNS hijack and DNS redirect), and the rejects in `input` and
`forward` (QUIC, ICMP to the fake-ip range). The accept rules there accept traffic
another rule already chose, and the WAN input rule concerns the WAN side.

When the list is empty the instance serves every source, as upstream does; that
is how an upgraded instance 1 behaves. Only instance 1 may stay empty next to
other instances: it is then the catch-all and serves every source except the
CIDRs of the other instances. Those are excluded in place, like upstream's
`lan_ac` return rules: two sets, `openclash_excl` and `openclash_excl6`, and one
return rule per family as the first rule of each of instance 1's prerouting-side
chains (`openclash`, `openclash_mangle`, `openclash_dns_redirect`, `openclash_v6`,
`openclash_mangle_v6`):

```
ip saddr @openclash_excl counter return comment "OpenClash Instance Exclusion"
ip6 saddr @openclash_excl6 counter return comment "OpenClash Instance Exclusion"
```

Its rules directly in fw4's base chains, chosen as above, carry
`ip saddr != @openclash_excl` (or `ip6 saddr != @openclash_excl6`). So its DNS
hijack at the top of `dstnat` (`enable_redirect_dns=1`), its QUIC and ICMP rejects
and its jumps all let the other instances' sources pass to their own instance.
Instance 1 sets the guard as it adds those rules, and `apply-ranges` puts it on a
rule that lacks it, or takes it off when no other instance is left, with
`replace rule`, which keeps the rule's handle and counters.

The sets, return rules and guards exist while any instance N exists
(`/etc/config/openclash_N`). The sets hold what the live source sets of the
instances that are up hold, not what UCI says, so instance 1 never takes the
sources of a running instance, even while a list in UCI is refused. So instance 1
can keep running, without a restart, while instances are added next to it.

At start, an instance is refused, with the reason in its log, when:

* its source CIDRs overlap another instance's (overlaps within its own list are
  fine: nft merges them), or it is an instance from 2 up with an empty list, or another
  instance 2..9 with an empty list runs (one that is only enabled is refused by
  its own check and stands in no one's way);
* any of its ports (redir, tproxy, mixed, socks, http, DNS, API) is used by
  another instance;
* its fake-ip range overlaps another instance's;
* more than one instance would rewrite dnsmasq (`enable_redirect_dns=1`) or
  proxy the router's own traffic (`router_self_proxy=1`);
* it is not instance 1 and uses TUN mode, or runs on iptables (fw3);
* it is an instance from 10 up and one of the further checks in "Instances above 9"
  fails.

The LuCI settings page runs the same check on the values of the form when you
save, so a list that a start or `apply-ranges` would refuse is not saved; that
covers emptying the list of an instance other than 1.

### Live source ranges

Source CIDR changes go into the running instances without a restart:

```
/usr/share/openclash/openclash_instance.sh apply-ranges
/usr/share/openclash/openclash_instance.sh check-ranges
```

`apply-ranges` reads every instance's list from UCI and writes, in one `nft -f`
transaction, the elements of each running instance's `openclash_src` and
`openclash_src6` sets and, for a catch-all instance 1, the exclusion sets, their
return rules and the guards of its base-chain rules. It changes no other rule:
instance 1's rules keep their handles and counters, and no core restarts, so open
connections stay up. When the lists fail the check above it leaves the elements of
the source sets as they are and exits 1, but still makes instance 1's exclusions
follow the live sets. A failure during a firewall setup lands in the instance's
log.

It runs:

* on LuCI's Save & Apply of an instance's settings: rpcd commits the change and
  sends procd a `config.change` event, and every running instance registers a
  trigger for its own config that runs `/etc/init.d/openclash[_N] reload ranges`.
  A plain `reload` still does what upstream's does. A failure lands in the
  instance's log as "Source CIDRs Not Applied";
* when instance N starts, when it stops for good (`stop`, not a restart or a
  firewall reload, during which its core keeps serving its sources), and when it
  is removed (`openclash_instance.sh remove N`): the exclusions of instance 1
  follow;
* at the end of every firewall setup (start, restart, firewall reload), so a
  reboot or `fw4 reload` regenerates the same sets and rules through the same
  code.

An instance N whose core runs but whose source set is gone (a firewall reload
deletes the instance's rules and sets, then adds them again) still counts as up:
an apply-ranges at that moment (another instance's start, a Save & Apply, a
`fw4 reload`) keeps its UCI sources in instance 1's exclusions. Only the stop
of that instance gives them back: it writes `/tmp/lock/openclash_N.stopped`
before its rules go, so every apply-ranges from then on, its own or another's,
leaves its sources to instance 1 although its core still runs a moment; its next
start removes the file (TXE-13008).

Instance 1 is treated the same way: while its core runs without a source list but its chains are
not there yet, an apply-ranges keeps its exclusion sets, because the rules it is about to add name
them (TXE-13739).

`check-ranges` compares the live firewall with what a full regeneration would
produce: each running instance's `openclash_src` elements against its UCI list,
the exclusion sets against the live source sets of the running instances (the UCI
list of one whose core runs while it rebuilds its rules), the
place of the exclusion rules (first in each chain, once per family), and the guard
of every chosen base-chain rule of every instance (so a rule added upstream later
without one shows up). It prints one `DRIFT:` line per difference and exits 1, or
exits 0. IPv4 elements are compared as address intervals, because nft's
`auto-merge` joins adjacent CIDRs (`10.40.0.0/16` and `10.41.0.0/24` are listed as
`10.40.0.0-10.41.0.255`); IPv6 lists go through a scratch nft set first, so they
are compared in nft's form (`2001:DB8::/33` and `2001:db8:8000::/33` are listed as
`2001:db8::/32`).

Limits:

* A change made with the `uci` CLI sends no event: run `apply-ranges` after it.
* Switching instance 1 between "no list" (catch-all) and "a list" changes its
  rules themselves, not only set elements: restart instance 1 for that.
* Instance 1's rules in the router's own chains (`nat_output`, `mangle_output`,
  `output`, `srcnat`) carry no guard: they concern the router's traffic, which only
  one instance may proxy.
* An instance started before this version runs the old firewall code until its
  next start: it has no trigger, so run `apply-ranges` by hand after saving.

### Firewall (nftables / firewall4)

The init script wraps `nft` in a shell function. For instance 1 with no source
CIDRs the wrapper passes every command through unchanged. For instance N it
renames the instance's chains and sets (`openclash_mangle` becomes
`oc2_openclash_mangle`, `@localnetwork` becomes `@oc2_localnetwork`), tags its
comments `[oc2]`, and adds the source guard. `nft -f` files go through the same
rewrite. Stopping an instance deletes only its own rules, chains and sets:
instance 1 removes `openclash`/`OpenClash` objects that carry no `ocN_`/`[ocN]`
tag, instance N removes only the objects tagged `ocN_`/`[ocN]`.

The iptables (fw3) path is unchanged for instance 1. The other instances are not
supported on fw3 and refuse to start there.

### DNS

Every instance runs its own Clash DNS on its own port with its own fake-ip
range. No instance forces a port-53 hijack. The upstream options stay per
instance:

* `enable_redirect_dns=2` (firewall redirect): the instance redirects port 53
  to its DNS port, only for its own source CIDRs. Several instances can use it.
* `enable_redirect_dns=1` (dnsmasq upstream): dnsmasq is shared, so at most one
  instance may use it.
* `enable_redirect_dns=0`: the instance only listens on its DNS port; you wire
  your resolver to it (below). This is the office setup.

### Defaults for a new instance

A new instance starts from the package's default UCI file, disabled, with every
port moved by `100 * (N - 1)` (instance 2: redir 7992, tproxy 7995, mixed 7993,
socks 7991, http 7990, DNS 7974, API 9190), its own /19 of `198.19.0.0/16` as
fake-ip range (`198.19.((N - 2) * 32).1/19`: instance 2 `198.19.0.1/19`, instance 9
`198.19.224.1/19`; instance 1 keeps `198.18.0.1/16`), `router_self_proxy=0` and
`enable_redirect_dns=0`. Its `custom/` and `overwrite/` start as copies of
instance 1's, except the custom firewall script, which starts as the stock empty
one (below). "Restore defaults" on instance N (`openclash_instance.sh reset N`)
returns to these defaults and keeps the source CIDRs.

That is for instances 2..9. An instance from 10 up gets its numbers as the next
section says; everything else is the same.

### Instances above 9

Instances 1..9 have fixed numbers. Instances from 10 up take theirs from blocks in
`/etc/config/openclash_instances`. The package does not ship the file; without it the
limit is 9 and nothing differs from before.

```
config instances 'settings'
	option limit '41'              # highest instance number: 9 (default) to 264
	option port_base '20000'       # instance N: 10 ports from port_base + 10 * (N - 10)
	option mark_base '0x4000'      # instance N: fwmark mark_base + N - 10
	option table_base '0x4000'     # instance N: route table table_base + N - 10
	option fakeip_prefix '21'      # size of each fake-ip range
	list fakeip_pool '198.19.0.0/16'   # ranges they are cut from, in this order
```

The values shown are the defaults, except `limit`. Of its ten ports an instance uses the first
seven, in this order: http, socks, redir (`proxy_port`), mixed, DNS, tproxy, API (`cn_port`).

* **Numbers are given once.** `add N` works out the numbers and writes them into
  `/etc/config/openclash_N`: the ports, `fakeip_range`, `instance_fwmark` and
  `instance_route_table`. A later change of the settings renumbers no instance, and the
  numbers go with the UCI file through upgrades, backup and restore. In the UCI file of an
  instance 1..9 the last two options mean nothing. `reset N` gives the numbers of the
  present settings, and keeps the fake-ip range while it is still a free one of the pool.
* **Fake-ip ranges** are the first free ones of the pool, next to those of every configured
  instance. The default pool is also where instances 2..9 have their /19 each, so each of
  those that exists takes the room of eight /21. `settings` says when the pool cannot hold
  every instance up to the limit, and who takes the room: add another range then.
* **Rules from elsewhere.** `config.external_firewall` 1 on an instance from 10 up means that someone
  else brings the firewall rules, the policy rule and the route table that lead to its core, as
  `openclash-office` does. The instance then sets none and removes none, and instance 1 as a catch-all
  leaves its sources alone also while it is stopped. Off by default; instances 1..9 ignore it. Change it
  only while the instance is stopped: a stop removes the rules the option allows at that moment.
* **Port block.** Keep it out of the router's range for outgoing connections (32768-60999 unless
  `net.ipv4.ip_local_port_range` says otherwise), where a port can be taken at any moment.
* **A wrong setting** (out of range, a block that meets a fixed number of instances 1..9 or a
  system route table) is refused with its reason when an instance from 10 up is added.
* **Lowering the limit** removes nothing. An instance above it keeps running, can be stopped and
  removed, and is refused at its next start.

`add` of an instance from 10 up, and its every start, are refused with the reason when:

* it is above the limit;
* a port, its mark, its route table or its fake-ip range is another configured instance's,
  enabled or not for `add`, enabled or running for a start;
* one of its ports already has a listener on the router, a routing rule uses its mark or
  table, its table holds a route this app did not put there, or its fake-ip range overlaps a
  route of the main table (a rule with an inverted mark, "not fwmark", is no clash);
* (start only) it has `enable_redirect_dns=1`, which rewrites dnsmasq;
* (start only) its source CIDR list is empty, has an entry wider than a /8, or overlaps another
  instance's.

`add` of an instance 2..9 is also refused when its fixed numbers meet those of an instance from
10 up: with the default pool its /19 may be taken. Add those first, or give the
instances from 10 up a pool of their own.

An instance from 10 up never serves every source. Its rules always carry the source guard:
with an empty list its source set is empty, so after a firewall reload it serves nobody.

An instance from 10 up never restarts, reloads or rewrites dnsmasq. The domains of its China
bypass list (`openclash_custom_chnroute_pass.list`), which work through dnsmasq on the other
instances, therefore have no effect on it; addresses in the list do. Instances 2..9 restart
dnsmasq at a start or stop only when they changed its configuration: with
`enable_redirect_dns=1`, or with a bypass list file for it. Instance 1 always does, as upstream.

#### Commands for another program

`openclash_instance.sh` in `/usr/share/openclash`; a refusal prints its reasons on stderr (`plan`
and `check`: on stdout), one per line, and exits 1.

| | |
|---|---|
| `settings` | the settings in force as `key=value`; errors in them, or a pool that is too small for the limit, on stderr and exit 1 |
| `plan N` | the numbers `add N` would give now, as `key=value`; changes nothing |
| `add N` | creates instance N, disabled, and prints N. One `add` runs at a time |
| `check N` | why a start of N would be refused; exit 0 and no output when it would not |
| `remove N` | stops N and deletes its files, rules and UCI file; can be run again after a failure |
| `reset N` | back to the defaults, keeping the source CIDRs |
| `apply-ranges`, `check-ranges` | after a change of `instance_src_cidr` with `uci`; see above |

Create and start instance 12 with its own client range:

```
S=/usr/share/openclash/openclash_instance.sh
uci set openclash_instances.settings.limit=41; uci commit openclash_instances   # once
sh $S add 12
cp config.yaml /etc/openclash_12/config/config.yaml
uci set openclash_12.config.config_path=/etc/openclash_12/config/config.yaml
uci add_list openclash_12.config.instance_src_cidr=192.0.2.16/28
uci set openclash_12.config.enable_redirect_dns=2   # its clients' port 53 to its own DNS
uci set openclash_12.config.enable=1
uci commit openclash_12
sh $S check 12 && /etc/init.d/openclash_12 start
```

(The file needs its section once: `touch /etc/config/openclash_instances; uci set
openclash_instances.settings=instances`.) The init script's exit code does not say whether
the instance runs: a refused start exits 0 and writes "Not Started" with the reason to
`/tmp/openclash_12.log`. A start is complete when that log ends with "OpenClash Start
Successful!". Stop and keep it: `uci set openclash_12.config.enable=0; uci commit openclash_12;
/etc/init.d/openclash_12 stop`.

LuCI's "add instance" button only takes a free number from 2 to 9, whatever the limit is, so it
never takes one of the other program's. `openclash_instance.sh add` without a number takes the
smallest free one up to the limit.

A full fw4 reload (`fw4 reload`, and the one OpenWrt does when WAN comes up) wipes the rules of
every instance. fw4 then reloads instances 1..9 one after another, about 6 s each, as before;
those from 10 up reload in the background (their cores keep running), so the last one does not wait for
all others. Until its rules are back, an instance's clients are not proxied. A `stop` or
`remove` waits for a reload of that instance that is under way.

Instances from 10 up add their rules in a few nft transactions, one instance at a time. Measured
on the test VM (8 vCPUs) with instances 1 and 10 to 41: started at once, all work after about
80 s; after a reboot, 65 to 80 s after the kernel starts; after a full fw4 reload, within 46 s. The 33 cores and the system use about
430 MiB. The cores use little memory there because their configs are small; large rule sets need more.

After a plain package upgrade, and after an update in the app, enabled instances from 10 up
start one after another, those below 10 at the same time as before.

### Custom firewall rules

`custom/openclash_custom_firewall_rules.sh` runs as its own process. The init
script starts it with `/usr/share/openclash/nft-bin` first on `PATH`, so its
`nft` commands go through the same mapping as the init script's own (`nft.sh`):
on instance N, chains and sets get the `ocN_` prefix, comments the `[ocN]` tag,
and rules added to the prerouting-side fw4 chains the source guard. Write the
script with instance 1 names (`localnetwork`, `openclash`, ...) for every
instance. A new instance starts with the stock script, not instance 1's, so
instance 1's custom rules are not copied to it.

### Shared core

The core in `/etc/openclash/core` serves every instance. "Remove all cores" is
refused on every other instance, and the core backup always archives
`/etc/openclash/core`.

### LuCI

The Overview page shows an instance selector with every instance and its state,
and buttons to add and remove instances. The selection is a cookie, so each
browser has its own. Every page of the app, and the start, stop, reload,
update, log and dashboard controls, act on the selected instance. Instance 1
cannot be removed.

## Upgrade from upstream 0.48.002

Instance 1 keeps `/etc/config/openclash`, `/etc/openclash`, its ports, its
firewall rule names and its logs. While its source CIDR list is empty, the `nft`
wrapper passes its rules through unchanged, so it writes the upstream rules under
the upstream names. It can stay that way: add instance 2 with its own source
CIDRs, start it, and instance 1 serves every other source.

### Hot install

A plain `opkg install` over a running OpenClash stops it: opkg runs the
maintainer scripts of the package that is installed now, and those of upstream
0.48.002 (and of this fork's earlier builds) stop OpenClash in `prerm` and
delete `/etc/openclash` and `/etc/config/openclash` in `postrm`. The new package
cannot change that, because its own scripts run after the old ones.

To install or upgrade without stopping anything, use the hot install helper from
the new package:

```
tar -xzOf luci-app-openclash.ipk ./data.tar.gz \
  | tar -xzO ./usr/share/openclash/openclash_hot_install.sh > /tmp/oc-hot.sh
sh /tmp/oc-hot.sh luci-app-openclash.ipk
```

The same command upgrades and rolls back. In order:

1. **Check.** The package is read to its end, then the free space on the disk, in `/tmp` and
   in memory is compared with what the install needs at its worst moment, and opkg is asked
   with `--noaction`. If anything is missing it prints `refused, nothing was changed: ...` and
   exits 1. `--check <ipk>` does only this. While the router is still booting, or an instance is
   starting or stopping, the install waits for that, for up to 90 seconds.
2. **Keep.** The settings (`/etc/config/openclash`, the custom lists and overwrite modules),
   the boot link, `/etc/config/{firewall,dhcp,uhttpd,ucitrack}` and opkg's list of installed
   packages (which opkg cuts off when the disk fills up) are copied to `/etc/openclash.keep`, on
   the disk, with the installed version's own files, the data files and the dashboards (about
   30 MB). They are copies, not hard links: a running core may write its geo files in place. They
   don't raise the space needed by as much, as opkg deletes the installed files before it
   unpacks the new ones. Only root can enter the directory: the settings hold
   subscription links and passwords. It is removed when the install is over.
3. **Install.** The installed package's `prerm` and `postrm` are replaced with ones that do
   nothing, and `opkg install --force-reinstall` runs with `OC_HOT_INSTALL=1`, which makes the
   new `uci-defaults` restart nothing. OpenClash's watchdogs are paused meanwhile: for a moment
   the package's default settings are in place, and a watchdog that read them would make Clash
   the DNS server of the router. opkg ignores write errors and reports success, so the
   helper compares every installed file with the package itself.
4. **Put back.** Each kept file that differs is written beside the live one, synced, compared
   and renamed. Homes of other instances and every file the package does not bring stay as
   they are. Last, every core must still have its pid and every `cache.db` its inode.

An install that does not come to its end leaves the version that was installed, whole, with its
settings and boot link, and nobody has to do anything for it:

- a write fails in step 3: the helper puts it back and exits 1;
- the helper is killed: a guard process that it started does that within seconds, and wakes the
  watchdogs (if the guard is killed too, the next run or the next boot does);
- the power fails: the next boot does, before OpenClash starts
  (`/etc/uci-defaults/00_openclash_keep`, removed afterwards).

This may itself be cut short: marks in `/etc/openclash.keep` say how far the install and the recovery
got, and the next boot goes on from there. Until the recovery has succeeded the guard tries again
every 30 seconds, and the boot script stays. Whether the files are complete is decided by their
checksums (`/usr/share/openclash/files.md5`, part of the package). Only one install or recovery runs at
a time.

A copy never replaces newer settings: settings changed after a failed install has put them back stay,
and so do those of a router that was repaired by hand more than ten minutes after the install was cut
short. Then the copy is removed.

Then run the install again.

**opkg's list of installed packages** (`/usr/lib/opkg/status`) is written in place, so an opkg that is
killed just then, with any package, can leave it cut off, and then opkg installs nothing. When the helper's
own opkg was killed, the kept copy comes back. Otherwise the helper makes the missing entries anew, from
the files opkg has for each package (`/usr/lib/opkg/info`) and the list of the firmware
(`/rom/usr/lib/opkg/status`), and says which. They lose three notes: when the package was installed,
whether you or the firmware installed it, and whether it was held back from upgrades (`opkg flag hold`;
set that again). While another opkg is at work the helper waits for it, for up to a minute, and then
refuses. If one starts just after that, the install fails: the helper waits until the other one has
ended, and then puts the installed version back. So on a router where opkg says "Missing new line
character at end of file", run the helper, with `--check` too.

**Instances above 9** stay when the new package knows them. One that knows only 1 to 9 (v0.48.002_p1)
is refused while there is one; remove it first.

**With too little disk space** for both versions (35 to 45 MB in the tests; step 1 prints the numbers) the helper
refuses, and so does the in-app updater. Free some space, or run the helper with less protection:

```
sh /tmp/oc-hot.sh --without-rollback luci-app-openclash.ipk
```

The data files and dashboards are then kept in `/tmp`, the installed version's files are not kept, and
after a failure only the settings are put back. In that case, run the helper again before the next
reboot; after a power cut OpenClash stays off until you do, and the data files and dashboards are those
of the package.

No nft rule of any instance is touched, and the connections of the web servers stay open:
uhttpd and nginx are neither restarted nor reloaded. When the package changes one of their
settings (the first install over stock adds `/etc/nginx/conf.d/openclash.conf`), it says so, and
`/etc/init.d/nginx reload` can wait for a quiet moment.

It is an explicit opt-in, not what `opkg install` does, because only the
installed package's scripts decide what an upgrade stops: the new package cannot
reach them. Plain opkg stops the cores, as upstream's package does.

The running cores keep the code and rules they were started with; the new code
applies at each instance's next start, restart or firewall reload. Run the
helper from a copy outside `/usr/share/openclash`, which opkg replaces. It needs
opkg; apk-based releases are not covered.

**A full `/tmp` restarts the router**, whoever fills it. OpenWrt's procd (process 1) keeps a
debug ring buffer in `/tmp/shm`, a sparse file mapped into memory. When it touches a page of it
that has no memory yet and `/tmp` is full, the kernel sends it SIGBUS, and the death of process
1 is a kernel panic (`Attempted to kill init! exitcode=0x00000007`). Adding and removing 150
services on stock OpenWrt 24.10.3 with 0 kB left in `/tmp`, and no package being installed, is
enough; with 4 MB left nothing happened. v0.48.002_p1's hot install filled `/tmp` with its backups and
left them there, with every core running. The helper keeps its copies on the disk and refuses with less than 8 MB left in `/tmp`.

**Rolling back to upstream's package** with the helper exits 0 and keeps the cores running, but
upstream's own `uci-defaults` restarts uhttpd and reloads nginx, which closes the open
connections to both. That script belongs to the package being installed. Upstream's package
knows one instance, so the helper refuses it while others exist: remove them first
(`openclash_instance.sh remove <n>`).

### What protects which upgrade

The scripts of the *installed* version run first, so the way matters when you come from
upstream 0.48.002 or from v0.48.002_p1:

| | hot install helper of the new package | plain `opkg install`, from stock or v0.48.002_p1 | plain `opkg install`, from a later version |
| --- | --- | --- | --- |
| cores keep running | yes | no | no |
| too little disk space | refused | refused, and OpenClash is started again | refused, and OpenClash is started again |
| too little space in `/tmp` | refused | refused when the old scripts' copy is incomplete, but those scripts fill `/tmp` first, which can restart the router | settings are kept on the disk |
| killed or power cut half-way | the installed version comes back by itself | all settings are on the disk, in `/etc/openclash.legacy`. Cut late, the next boot finishes the install; cut early, OpenClash stays off: run the helper, which finishes it | the installed version comes back by itself |
| `--force-reinstall` of the same version | safe | a removal for the package scripts: not checked, and the settings are only in `/tmp` meanwhile | treated like an upgrade: refused without space, and the installed version comes back by itself |

While `/etc/openclash.legacy` waits for that, the helper refuses stock and v0.48.002_p1, which can't put
it back. Finish the upgrade with the new version first, then go back.

`/etc/openclash.legacy` is made by the new package's `preinst`: copies of the settings and homes of all
instances, only for root, with links to the cores. It is removed when the install is complete. So while it is there, some settings may
be missing even when OpenClash runs: run the helper, which puts back all of them and starts OpenClash anew. An
upgrade that has no room for it is refused. If the settings, custom lists, overwrites or profiles of any
instance have been changed more than ten minutes after it was made, what is there stays, and it becomes `/etc/openclash.legacy.old`: it holds subscription links and passwords, so
delete it when you don't need it.

So use the helper from the new package, above all for the first upgrade. The in-app updater of
v0.48.002_p1 still uses plain opkg; later ones use the helper.

### Later package upgrades

The in-app updater installs this fork's own releases, never upstream's package: see
[releases.md](releases.md).

Since TXE-13744 a plain opkg upgrade keeps the settings in `/etc/openclash.keep`, and `postrm`
deletes nothing; the same goes for `--force-reinstall`, also when `opkg` is killed: the `prerm` leaves the note
`/etc/openclash.keep/plain` for the `postrm`, and the `prerm` of a removal takes it away. What follows is for an upgrade from an earlier
version.

An opkg upgrade or reinstall runs the package's `postrm`, which deletes every
file of the app, extra instances included. As upstream does for instance 1,
`preinst` and `prerm` first copy every extra instance (UCI file, home, enabled flag)
and `/etc/config/openclash_instances` to `/tmp/openclash_instances.bak`, and `uci-defaults` puts them back with
`openclash_instance.sh restore`, writes their init wrappers again and restarts
the enabled ones (the hot install above leaves them running instead). A
sysupgrade keeps them through
`/lib/upgrade/keep.d/luci-app-openclash_N`. Removing the package removes every
instance.

## Tests

The checks run on the OpenWrt 24.10.3 test VM, never on a production router:
`luci-app-openclash/tests/multi-instance/run.sh` (one check per review finding of PR #1),
`run-catchall.sh` (a catch-all instance 1 next to instance 2), `run-above9.sh` (instances 1, 2, 9,
10, 13, 20 and 21 together) and `host/rollout.sh` (hot install
over a running stock build with a TCP and a UDP flow through instance 1, then instance 2 added,
widened, applied through LuCI and removed, and a full fw4 reload). `luci-app-openclash/tests/vm`
builds the VM, its client networks and test exits from pinned downloads, and
`tests/vm/run.sh <package>` runs all of them, with the release tests, on one package
(`tests/vm/README.md`); `tests/vm/above9.sh <package>` runs those of instances above 9, and the
upgrades from stock and from v0.48.002_p1.

## Known limitations

- Every instance but 1 needs firewall4 (nftables) and the redirect/TPROXY modes; TUN
  and mix modes, and the iptables path, are instance 1 only.
- At most one instance may proxy the router's own traffic (`router_self_proxy`)
  and at most one may use the dnsmasq redirect (`enable_redirect_dns=1`); the
  firewall redirect (`enable_redirect_dns=2`) works per instance, scoped to its
  source CIDRs.
- The nginx same-origin dashboard proxy (`/oc-api/`) points at instance 1; open
  another instance's dashboard on its own port.
- Live source ranges and the hot install have the limits listed in their
  sections above.

## Wiring DNS per subnet

Each instance answers DNS on its own port (instance 1: 7874, instance 2: 7974
by default; see Plugin Settings > DNS of each instance). Point each subnet's
resolver at its instance.

### AdGuard Home: per-client upstreams

In AdGuard Home, Settings > Client settings, add one persistent client per
subnet, with the CIDR as its identifier, and turn off "Use global upstream
servers" for it:

```yaml
# AdGuardHome.yaml (excerpt)
clients:
  persistent:
    - name: office-lan
      ids: [10.0.0.0/16]
      use_global_settings: true
      upstreams: [127.0.0.1:5335]      # mosdns for instance 1
    - name: lab-40
      ids: [10.40.0.0/16]
      upstreams: [127.0.0.1:5336]      # mosdns listener for instance 2
```

AdGuard Home matches the client by the source address of the query, so this
works as long as clients query AdGuard Home directly.

### mosdns: one listener per instance

Keep one mosdns listener per instance, each forwarding foreign names to its own
instance's Clash DNS:

```yaml
plugins:
  - tag: clash_1
    type: forward
    args: { upstreams: [{ addr: "udp://127.0.0.1:7874" }] }
  - tag: clash_2
    type: forward
    args: { upstreams: [{ addr: "udp://127.0.0.1:7974" }] }
  # ... the existing domestic/foreign split, once per instance, ending in
  #     clash_1 for the :5335 listener and clash_2 for the :5336 listener
  - tag: udp_5335
    type: udp_server
    args: { entry: main_1, listen: "127.0.0.1:5335" }
  - tag: udp_5336
    type: udp_server
    args: { entry: main_2, listen: "127.0.0.1:5336" }
```

### mosdns alone: `client_ip`

If mosdns receives the queries straight from clients (no AdGuard Home in front),
one listener can split by client address instead:

```yaml
  - tag: main
    type: sequence
    args:
      - matches: "client_ip 10.40.0.0/16"
        exec: $clash_2
      - exec: $clash_1
```

`client_ip` sees the address that sent the query to mosdns. Behind AdGuard Home
that is AdGuard Home itself (127.0.0.1), so use the per-client upstreams above
in that setup.

A client must get its fake-ips from the instance that serves its subnet: a
fake-ip from another instance's range is not hijacked for that client and fails.
