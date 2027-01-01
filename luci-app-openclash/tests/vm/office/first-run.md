# First run: v0.48.002_p1 on the office network (TXE-13741, 2027-01-01)

Package `luci-app-openclash_0.48.002_p1_all.ipk`, sha256 `3a0b1fca…`, on the office VM with stock
0.48.002. `office.sh` repeats it. Everything below is recorded in `ops/` as a known failure, so a run
fails when one of these goes away or changes, and when anything else changes.

## Hot install over stock

Five runs gave the same result; the install takes 3.1 s.

**Not interrupted:** open TCP connections, UDP, DNS and new connections through Clash, past Clash, to a
container and over the VPN. No connection broke, the longest time without an answer was 0.07 s,
and 0.15 s in the LAN's DNS chain, both as long as when nothing happens, or close to it. Instance 1
keeps its process, its selected exit and its settings. Addresses, routes, policy rules, nftables rules,
leases, DNS answers, exits and the lab's bypass are the same.

**Interrupted or changed:**

- **uhttpd restarts.** An open connection to it is closed. The next one was answered within 0.15 s.
- **nginx gets new workers** (a reload). An open connection to it is closed, then also answered within
  0.15 s. The site asked was the office's own, not OpenClash's.
- **nginx gets two new files**, `conf.d/openclash.conf` and `.locations`. An install of stock
  writes them too; the office image got nginx after OpenClash.

## Everything else

"Clash" is traffic through Clash. Times are the longest without an answer.

| operation | result | ticket |
|---|---|---|
| second instance added, restarted, removed | no interruption, but **dnsmasq restarts each time**, although the instance does not use it (`enable_redirect_dns=0`) | TXE-13739 |
| core of instance 2 killed | nothing else notices | |
| instance 2 over its memory limit | killed by the kernel; no interruption, dnsmasq restarts | TXE-13739 |
| upgrade to a next version, two instances | as the hot install: uhttpd and nginx connections close | TXE-13741 |
| upgrade killed half-way, not repaired | traffic goes on; OpenClash's settings and files are gone until it is repeated | TXE-13741 |
| upgrade killed half-way, then repeated | works again, but **instance 1's boot links are gone**: it does not start at the next boot. Stock keeps them | TXE-13744 |
| **reboot with a second instance** | **instance 2 does not run.** Its boot link acts as instance 1, whose core then belongs to the service `openclash_2`; `openclash_2 restart` stops instance 1. The same after a power cut during an upgrade. The reboot of stock changes nothing | TXE-13739 |
| the same | in 1 of 16 reboots `firewall.openclash` lost its `path` setting; not with stock (6 runs). Cause not known | TXE-13741 |
| back to stock with `opkg` | the core restarts: Clash is away for 16 to 18 s | TXE-13741 |
| back to stock with the hot install | no interruption but uhttpd and nginx; the helper ends with an error, because stock replaces the `cache.db` the core holds open | TXE-13741 |
| installed, second instance added and removed, back to stock | the same two, and the dnsmasq restart; procd keeps an empty `openclash_2-watchdog` entry. No setting is left behind | TXE-13739, TXE-13741 |
| removed with `opkg` | clients behind Clash lose its DNS and leave directly, as with stock | TXE-13741 |
| **install on a full disk** | traffic goes on, the helper reports success, but **the OpenClash settings are reset** (`enable` 0, the bypass range gone). Within a minute the watchdog then empties `/etc/config/dhcp`: **no more DHCP and local names** | TXE-13744 |
| the same with stock | the settings and DHCP stay, but the profile is emptied and Clash is off | TXE-13744 |
| **install with a full `/tmp`** | the OpenClash settings are reset every time. In 4 of 14 runs **the router restarted** (kernel panic: procd, process 1, died of a bus error) and came back without Clash; in the others traffic went on | TXE-13741 |
| the same with stock | did not restart in 11 runs (too few to say that it cannot), but the profile and the core are emptied and Clash is off | TXE-13741 |

Controls, all without a change: nothing for a minute, a full disk and a full `/tmp` with no install,
and a reboot of stock (only what a reboot does by itself).

The deliberate changes (`selftest-*`): a firewall rule, a route, a policy rule, a lease, a DNS answer,
the exit, a service restart, one second without traffic and an unreadable source are each found, and
nothing else is.
