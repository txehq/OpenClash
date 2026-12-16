# Multiple OpenClash instances on one router

This fork (txehq/OpenClash, from upstream 0.48.002) can run several OpenClash
instances at once. Each instance has its own subscriptions, config files, mode,
ports, fake-ip range, rules, dashboard, logs and cron jobs, and serves only the
client source CIDRs you give it. The core binary and the GeoIP/GeoSite/ASN data
are shared.

Linear: TXE-12019.

## Design

### What an instance is

An instance is a number N from 1 to 9. Instance 1 is the instance a stock install
already has, and it keeps every name and path it had in upstream 0.48.002.

| | instance 1 | instance N (2..9) |
|---|---|---|
| UCI package | `openclash` (`/etc/config/openclash`) | `openclash_N` (`/etc/config/openclash_N`) |
| init script / procd service | `/etc/init.d/openclash` | `/etc/init.d/openclash_N` (a generated two-line wrapper that sources `openclash`) |
| home dir (core `-d`) | `/etc/openclash` | `/etc/openclash_N` |
| logs | `/tmp/openclash.log`, `/tmp/openclash_start.log` | `/tmp/openclash_N.log`, `/tmp/openclash_N_start.log` |
| other temp files | `/tmp/openclash*`, `/tmp/yaml_*` | `/tmp/openclash_N*`, `/tmp/yaml_N_*` |
| watchdog procd service | `openclash-watchdog` | `openclash_N-watchdog` |
| cron tag | `#openclash-cron-task` | `#openclash_N-cron-task` |
| nftables objects in `inet fw4` | `openclash*` chains, `localnetwork`, `lan_ac_*`, ... sets | the same names prefixed `ocN_`, comments prefixed `[ocN]` |
| fwmark / route table | `0x162` | `0x162 + N - 1` |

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
When the list is empty the instance serves every source, as upstream does; that
is how an upgraded instance 1 behaves. When it is set, every rule the instance
puts in a prerouting-side `fw4` chain (`dstnat`, `mangle_prerouting`, `forward`,
and its QUIC reject in `input`) carries `ip saddr @openclash_src` (or
`ip6 saddr @openclash_src6`), so traffic from other sources never reaches the
instance's chains.

At start, an instance is refused, with the reason in its log, when:

* two instances' source CIDRs overlap, or another instance with an empty list
  (that is, serving everything) is enabled;
* any of its ports (redir, tproxy, mixed, socks, http, DNS, API) is used by
  another instance;
* its fake-ip range overlaps another instance's;
* more than one instance would rewrite dnsmasq (`enable_redirect_dns=1`) or
  proxy the router's own traffic (`router_self_proxy=1`);
* it is instance 2..9 and uses TUN mode, or runs on iptables (fw3).

The LuCI settings page runs the same check when you save.

### Firewall (nftables / firewall4)

The init script wraps `nft` in a shell function. For instance 1 with no source
CIDRs the wrapper passes every command through unchanged. For instance N it
renames the instance's chains and sets (`openclash_mangle` becomes
`oc2_openclash_mangle`, `@localnetwork` becomes `@oc2_localnetwork`), tags its
comments `[oc2]`, and adds the source guard. `nft -f` files go through the same
rewrite. Stopping an instance deletes only its own rules, chains and sets:
instance 1 removes `openclash`/`OpenClash` objects that carry no `ocN_`/`[ocN]`
tag, instance N removes only the objects tagged `ocN_`/`[ocN]`.

The iptables (fw3) path is unchanged for instance 1. Instances 2..9 are not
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
refused on instances 2..9, and the core backup always archives
`/etc/openclash/core`.

### LuCI

The Overview page shows an instance selector with every instance and its state,
and buttons to add and remove instances. The selection is a cookie, so each
browser has its own. Every page of the app, and the start, stop, reload,
update, log and dashboard controls, act on the selected instance. Instance 1
cannot be removed.

## Upgrade from upstream 0.48.002

Nothing to do. Instance 1 keeps `/etc/config/openclash`, `/etc/openclash`, its
ports, its firewall rule names and its logs. While its source CIDR list is
empty, the `nft` wrapper passes its rules through unchanged, so it writes the
upstream rules under the upstream names.

### Later package upgrades

An opkg upgrade or reinstall runs the package's `postrm`, which deletes every
file of the app, extra instances included. As upstream does for instance 1,
`preinst` and `prerm` first copy instances 2..9 (UCI file, home, enabled flag)
to `/tmp/openclash_instances.bak`, and `uci-defaults` puts them back with
`openclash_instance.sh restore`, writes their init wrappers again and restarts
the enabled ones. A sysupgrade keeps them through
`/lib/upgrade/keep.d/luci-app-openclash_N`. Removing the package removes every
instance.

## Known limitations

- Instances 2..9 need firewall4 (nftables) and the redirect/TPROXY modes; TUN
  and mix modes, and the iptables path, are instance 1 only.
- At most one instance may proxy the router's own traffic (`router_self_proxy`)
  and at most one may use the dnsmasq redirect (`enable_redirect_dns=1`); the
  firewall redirect (`enable_redirect_dns=2`) works per instance, scoped to its
  source CIDRs.
- The nginx same-origin dashboard proxy (`/oc-api/`) points at instance 1; open
  another instance's dashboard on its own port.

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
