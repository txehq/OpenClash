# Results on the office network (TXE-13741, 2 January 2027)

Two packages, on the office VM with stock 0.48.002:

- **p1**: the released `luci-app-openclash_0.48.002_p1_all.ipk`, sha256 `3a0b1fca…`
- **master**: CI's package of master with PR #6 (TXE-13739), sha256 `d7662164…`

The check was made stricter after its first run, so some numbers of 1 January no longer hold:
[below](#what-no-longer-holds). Everything marked "known" is recorded in `ops/`; the run fails when it goes away or
changes, and when anything else changes.

## Hot install over stock

**Not interrupted:** open TCP connections, UDP, DNS and new connections through Clash, past Clash, to a
container and over the VPN. Instance 1 keeps its process, its selected exit and its settings. Addresses, routes,
policy rules, nftables rules, leases, DNS answers, exits and the lab's bypass are the same.

**Interrupted or changed**, with both packages:

- **uhttpd restarts.** An open connection to it is closed.
- **nginx gets new workers** (a reload). An open connection to it is closed. The site asked was the
  office's own, not OpenClash's.
- **nginx gets two new files**, `conf.d/openclash.conf` and `.locations`. An install of stock
  writes them too; the office image got nginx after OpenClash.

## Everything else

"Clash" is traffic through Clash.

| operation | result | ticket |
|---|---|---|
| second instance added | p1 restarts dnsmasq, although the instance does not use it. **Master does not** | TXE-13739 |
| second instance restarted or removed | dnsmasq restarts, with master too: it skips the restart only if dnsmasq resolves `www.apple.com`, and this office's dnsmasq answers only local names. Nothing else notices | TXE-13739 |
| core of instance 2 killed | procd starts it again; nothing else notices | |
| instance 2 over its memory limit | killed by the kernel, and started again when there is memory; nothing else notices. Under a limit that stays, procd gives up and instance 2 stays off | |
| upgrade to a next version, two instances | as the hot install | TXE-13741 |
| upgrade killed half-way, not repaired | traffic goes on; all 304 settings of OpenClash and up to 24 of its files are gone until it is repeated | TXE-13744 |
| upgrade killed half-way, then repeated | works again, but **instance 1's boot links are gone**: it does not start at the next boot. Stock keeps them, but Clash is away for about 20 s | TXE-13744 |
| **reboot with a second instance** | p1: **instance 2 does not run**, and two starts of instance 1 run at the same moment (next section). **Master: everything comes back** | TXE-13739 |
| power cut during an upgrade from p1 | as the reboot of p1, with master too: the boot script that runs is still p1's | TXE-13739 |
| back to stock with `opkg` | the core restarts: Clash is away for 16 to 18 s | TXE-13741 |
| back to stock with the hot install | no interruption but uhttpd and nginx; the helper ends with an error, because stock replaces the `cache.db` the core holds open | TXE-13741 |
| installed, second instance added and removed, back to stock | the same two, and the dnsmasq restart; procd keeps an empty `openclash_2-watchdog` entry. No setting is left behind | TXE-13741 |
| **install on a full disk** | traffic goes on, the helper reports success, but **the OpenClash settings are reset** (`enable` 0, the bypass range gone). Within a minute the watchdog then empties `/etc/config/dhcp`: **no more DHCP and local names** | TXE-13744 |

After Clash started again (a reboot, a rollback), some new connections through it fail for a moment during about
two minutes, never for longer than 1.3 s. Stock does the same.

**Five operations always fail the check**, because a probe does not recover, and that is never a known failure:

| operation | what does not come back | ticket |
|---|---|---|
| removed with `opkg`, ours and stock's | clients behind Clash lose its DNS and leave directly | TXE-13741 |
| stock installed on a full disk | the profile is emptied and Clash is off; the settings and DHCP stay | TXE-13744 |
| stock installed with a full `/tmp` | the profile and the core are emptied and Clash is off | TXE-13741 |
| **ours installed with a full `/tmp`** | **the router panics and restarts without Clash**; its settings are reset | TXE-13741 |

## What does not happen every time

Counted in the kept logs (`$OCVM_DIR/office-runs`). The watchdog row counts operations with a hot install; all seven hits were in
`upgrade-repaired`.

| | p1 | master | stock |
|---|---|---|---|
| kernel panic when installed with a full `/tmp` (procd, process 1, dies) | 20 of 20 | 4 of 4 | 0 of 21 |
| after a reboot `firewall.openclash` has lost its `path` or `type`; fw4 then refuses the whole config at the next boot | 2 of 20 | 0 of 6 | 0 of 21 |
| after a reboot instance 1's rules are there twice | 2 of 20 | 0 of 6 | 0 of 21 |
| a hot install points dnsmasq at Clash (`dhcp.@dnsmasq[0].server: new: '127.0.0.1#7874'`, `cachesize` 0, no `resolvfile`): the watchdog, which wakes every 60 s, read the package's default settings. TXE-13744 | 6 of 87 | 1 of 24 | |

The two about the reboot have one cause: the boot link of instance 2 acts as instance 1, so two starts run at the same moment
and both write. `/tmp/openclash_start.log` shows them side by side. PR #6 fixes it. Its reboots here are few; that PR has
more.

**opkg can damage its own database.** It writes `/usr/lib/opkg/status` anew in place while it replaces the
files. Two of eight upgrades killed at that very moment left it cut short ("Missing new line character at end of
file"), and after that opkg refused to install anything, so the upgrade could not be repeated. This is opkg's
fault, for any package. A repair that wants to cover it has to restore that file (TXE-13744). The operations here interrupt opkg
just after, when its database is whole.

## What no longer holds

| 1 January | now |
|---|---|
| 34 operations, none failed | five always fail (above): traffic that never came back was recorded as known |
| panic with a full `/tmp` in 4 of 14 runs | every run (above). The logs of those 14 were not kept, so why ten of them did not panic cannot be said |
| lost `path` in 1 of 16 reboots, cause not known | the table above, and the cause is known |
| instance 2 over its memory limit: dnsmasq restarts | it does not. The old check also did not see that instance 2 stays off under a limit that stays |
| upgrade killed half-way | the old run killed `opkg` but not the helper (the router has no `pkill`). Now both are killed, and each is proven gone. The results are the same |

Controls, all without an unexpected change: nothing for a minute, a full disk and a full `/tmp` with no install, and a
reboot of stock.

The deliberate changes (`selftest-*`): a firewall rule, a route, a policy rule, a lease, a DNS answer,
the exit, a service restart, one second without traffic and an unreadable source are each found, and
nothing else is.
