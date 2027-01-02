# Office network: the test of the whole system

Draft (TXE-13765). What is tested before `openclash-office` goes to a real router, how, and what no
VM can show. The steps on a real router are in [office-rollout.md](office-rollout.md), the design
is in [office-network.md](office-network.md).

The question is always the same one: **does an existing network notice?** So every step is measured the
same way, by the office check of
[`luci-app-openclash/tests/vm/office`](../luci-app-openclash/tests/vm/office/README.md): a snapshot, the
step with long-lived traffic running, a snapshot, and a comparison in which every difference that is
not named beforehand fails. The engineers' side is added to that check, not built beside it.

State of a line: **done** (runs on master today), **now** (can be built with what master has),
**cores** (needs the real cores, TXE-13759), **Wi-Fi** (needs the steps by hand, TXE-13764),
**site** (only on real hardware).

## 1. What is measured around every step

| behaviour | measured how | state |
|---|---|---|
| interfaces, addresses, routes of every table, policy rules, sysctls | compared before and after | done |
| every nftables table, chain, rule, set and element | compared | done |
| process id and start time of every service | compared, so a restart shows | done |
| uci settings, all files in `/etc`, packages, listening sockets | compared | done |
| DHCP: leases, static lease, router advertisements | every client renews before and after | done |
| DNS: AdGuard Home, mosdns, Clash, local names, the lab's own resolver | nine questions before and after; two asked every 50 ms | done |
| exit address of every client, container and the router, TCP and UDP | before and after | done |
| the VLAN that goes past Clash | before and after, and three probes during | done |
| VPN | its exit before and after, one connection during | done |
| containers | published port, direct address, one connection during | done |
| nginx, uhttpd | before and after, one open connection each during | done |
| LuCI, ssh | login page and banner before and after, one session of each during | done |
| connections that stay open | 17 probes, most every 50 ms; above 0.5 s without an answer, or one reset, fails | done |
| mode, group choice and exit of the other OpenClash instances | compared | done |

## 2. What the check does not see yet

In the order in which they matter.

| # | gap | what will be added | state |
|---|---|---|---|
| 1 | **An existing client that leaves past Clash for a moment.** Who asks by name then gets silence, which the check sees. Who asks by address leaves directly and is answered, which it did not see | two probes open a **new** TCP and UDP flow by address each time, and every answer names its exit. Self-test: Clash's rules taken away for 5 s are found. [What it says about the earlier results](#what-gap-1-says-about-the-earlier-results) | **done** |
| 2 | **The administrator's own way in.** Only the login page and the ssh banner were read | an open ssh session and a signed-in LuCI session that ask through the whole step; both have to live. Self-test: both are ended | **done** |
| 3 | **The WAN side.** The office check did not look at it; the engineers' own scenarios do | qemu writes every frame of the WAN port; engineers ask for addresses that nothing else asks for. One packet there that is not their core's fails. Self-test: the router sends one itself | **done** |
| 4 | WAN reconnect, `network reload`, `fw4 reload`, `firewall restart` with the existing networks beside engineers | four steps, each run on stock too: what stock also does is no fault of ours. Stock itself lets clients past Clash for 5 to 8 s in three of them. Nothing of the engineers leaves. `network restart` too: [what it does](#network-restart) | **done** |
| 5 | A new device that joins during a step | a client that starts from nothing every 3 s, in every step: lease, then a local name | **done** |
| 6 | Port forward from the WAN | one in the made-up office, with an open connection and a new one every 50 ms through it, in every step | **done** |
| 7 | Load and time: does the LAN get slower? | delay and throughput of the LAN with 0, 2 and 31 engineers under load; memory, CPU, connection table, disk and `/tmp` noted every 5 s. [The numbers so far](#6-numbers-that-are-recorded) | **done** with small profiles; with the real cores again |
| 8 | What grows slowly: memory, log, `/tmp`, connection table | 31 engineers for eight hours with the hourly work going on; the last hour must look like the second | cores |
| 9 | A backup of the router put back (`sysupgrade -b`, `-r`), and a firmware upgrade that keeps settings | backup taken, feature used, turned off and removed, backup put back, reboot, compared. Without removing first, the engineers' cores come back with the boot. [What a firmware upgrade needs](#firmware-upgrade) | **done** |
| 10 | A real container engine, which writes its own rules when it restarts | `dockerd` in the VM, one restart beside engineers. Only if a site runs it | now, optional |
| 11 | A VPN with encryption that reconnects, one that takes all traffic, one that makes a host route for a DNS server | WireGuard to a far end in the container; its host route is the reason that a core may not ask that server any more, and `ip route show table all match` shows it | **done** |
| 12 | Other instances beside engineers: instance 2 with its own clients | instance 2, with a client of its own, beside two engineers: do nothing, reboot, upgrade, a core killed, firewall reload, `network restart`, WAN away. And an instance added while engineers are there | **done** |
| 13 | Sign-in on the portal from an engineer's device, through their own core | the made-up sign-in service behind the made-up internet | cores |

### What gap 1 says about the earlier results

All 62 operations that existed ran again with the new probes, on master 41106ab67, three times each (the four that always fail, stock's own and the removals, once). **The earlier results hold:**
in no install, upgrade or way back through the helper did an existing client leave past Clash, also where it was killed half-way, and no ssh or
LuCI session ended. They leave directly, with the office's own address, only where it was known that Clash is away:

| | for how long |
|---|---|
| plain `opkg` over stock, over our version, or back to stock | 17 to 19 s |
| plain `opkg` over the release v0.48.002_p1 | the same, and in some runs 3 s more half a minute later |
| the package removed | until it is back; stock does the same |
| a reboot | 7 to 14 s before the router goes down, and about 16 s after the network is back; stock does the same |
| the firewall reloaded or restarted, and after the WAN was away | 5 to 8 s; stock does the same |

New, and only visible since software flow offloading is on: **an open UDP flow can stay past Clash after Clash is back.** While the rules are away
the router offloads it, and an offloaded flow skips every rule until it pauses. In 3 of 3 self-tests and 3 of 4 rollbacks with plain `opkg` it did not
come back while the test ran; with offloading off, in none of 6. It is OpenClash's own behaviour, stock included. Engineers are not
affected: their connections are never offloaded.

### Found beside engineers

- **An office service could not be allowed while engineers used UDP. Repaired** (TXE-13749, pull request 27); `eng-allow-list` now checks the right behaviour, and fails with the
  version before. The first change of the list
  after a start ends every UDP flow of every engineer. One that is in use is back at once, so after 20 tries the change ends with "connections could not be ended",
  and the new service stays shut for everybody. With a packet every 5 ms it failed in 6 of 6 tries; on a busy router the light traffic of two test devices was
  enough, ten tries in a row, in 2 of 3 runs. Nothing leaked.
- **A core made without its firewall mark is not held back by any rule.** The router knows what a core sends by `routing-mark` alone. The test's first cores
  had none, and engineers reached a container and the other office through them. The daemon sets the mark and checks it in the running core (TXE-13759); this check will
  show whether it always does.
- **At a `network restart` answers for an engineer could leave through the WAN. Repaired** (TXE-13749, pull request 28). In 4 of 22 runs (`eng-net-restart`, `eng-i2-net-restart`) one TCP packet for one engineer
  or for both went to the provider, with the engineer's private address as its destination. While an engineer's interface is down and still has its address, their core can answer, and without the engineer's own
  route the way is the default route; the policy rules do not hold that back. Answers of office services could leave the same way. Now the router drops what goes to engineers' networks by any other interface.
  With that, 22 runs of the two steps had no such packet, and in 3 of them the counter shows that the new rule dropped one. In two of the 22 a single question to an engineer's exit, two minutes after the
  restart, was not answered. The constant probes of both engineers had no gap then, the new rules had dropped nothing, and it was seen before them too; the cause is not known.
- **After a restart of the office's dnsmasq an engineer's DHCP server is not heard when it is asked directly.** Both listen on port 67, and what a device sends to the
  router's address goes to whoever opened the port last. A device renews that way after half of its hour and gets no answer; at 52 minutes it asks everybody, gets
  the same address and goes on. So nobody notices, unless the device sleeps through the last 7 minutes. Stopping or removing an OpenClash instance restarts that dnsmasq.
- **Instance 2, added after engineers, is refused:** its usual fake-IP range is inside theirs. The message names both. With a free range (or as instance 9, whose range is free here) it works.
- **Two instances that start at the same moment** can leave a link `/etc/openclash/core/core` that points to itself (`oc_instance_link_shared`). Nothing uses it.

### Found in OpenClash's package

- **`opkg install --force-reinstall` could lose all settings when `opkg` alone was killed at one moment. Repaired** (TXE-13744). The `postrm` looked for a running `opkg` to tell a reinstall from a
  removal. With `opkg` killed just as the `postrm` began it found none, and deleted the settings of every instance and the copy in `/etc/openclash.keep` that was made for this case.
  It happened by itself in 1 of 17 runs of `plain-reinstall`, and in each run where that moment was brought about. Now the `postrm` trusts the note of the `prerm`, and what puts everything back
  waits for scripts that outlive their `opkg`. `plain-reinstall-postrm`, `reinstall-cut-scripts` and `reinstall-cut-files` kill `opkg` at ten moments; `remove-after-cut` shows that a removal
  still takes everything, with such a note left from before. The release v0.48.002_p1 has none of this:
  there `--force-reinstall` is a removal, with the settings only in `/tmp` meanwhile.
- **Open, small: after `opkg remove luci-app-openclash` the helper does not bring back profiles and cores.** It uses the settings and lists that the removal left in `/tmp`; a plain `opkg install` brings back
  all of it, until the router restarts.

**Seen once, cause unknown:** in 1 of 17 runs of `eng-i2-wan-away` the open connection over the VPN stood still for 6.8 s, from the moment the WAN was back. Nothing else paused then.

### Who reloads the firewall

Each time firewall4 makes its rules anew, existing clients are past Clash for 5 to 8 s. The check now sees it in every step. **None of our own steps does it:** not the install with the
helper, not engineers set up, stopped or removed, not `openclash-office` installed, turned on, off, upgraded or removed, and not "Save & Apply" in LuCI after any of them. It happens when

- **an OpenClash instance from 2 to 9 was added or removed**: it has an entry in the firewall's settings, and the next "Save & Apply" on any page of LuCI reloads the firewall because of
  it, perhaps days later. Instances from 10 up, the engineers' ones, have none;
- a network of OpenWrt comes up: the WAN after a reconnect, a WireGuard VPN that is started;
- somebody changes the firewall, restarts the network or the router.

With instance 2 its clients are away for longer than those of instance 1, up to 16 s: its rules come last.

### `network restart`

It is no small thing, with stock the same. Everybody is without the network for 2 to 3 s, and the firewall is made anew two or three times, so existing clients are past Clash for two or three times 7 to 9 s within
half a minute. **It also deletes every policy rule that others made**, such as a VPN's and Tailscale's: their networks cannot be reached until those programs are started again. Engineers' networks
are gone until they are made again. Nothing of theirs leaves meanwhile.

### Firmware upgrade

Every package is gone after it, and only what a package calls a setting stays. Tried with stock and with two engineers who were not turned off. Nothing of theirs left, as without the packages neither their networks nor
their cores exist. But four things need care, and the first one destroys settings without a word:

- **`sysupgrade` puts the kept settings on the boot partition, and cuts them off when they do not fit.** That partition has 10 MB free, and one OpenClash core takes more. Only without the cores did they fit (4 MB);
- the image as published has a smaller second partition than a router whose disk was enlarged. Then the whole disk is written anew and has the small size again;
- own programs, `/etc/sysctl.d` and own scripts are not kept unless `/etc/sysupgrade.conf` names them;
- an installation of OpenClash on the new firmware **turns every instance off**, stock the same.

**Not possible in the VM:** the switch, the access point and its private passwords, the router's real network
card and its offloading, its processor, its disk, the real provider, and real proxy servers. These are
checks of a person in the rollout plan.

## 3. The network under test

One topology for everything: the made-up office as it is (LAN, lab VLAN, AdGuard Home to mosdns to Clash,
containers, VPN, nginx, LuCI, stock OpenClash as catch-all), and added to it:

- the "switch" carries the engineers' VLANs to the router, and to the engineers' devices only;
- two engineers' devices, then 31, each in a namespace of its own, with DHCP as real ones do;
- on the made-up internet one proxy server with an exit address for each engineer and for the control instance, so a
  wrong exit is seen at once;
- software flow offloading on, for the existing clients as on many routers (**built**);
- a way to another office as Tailscale makes it: its policy rules 5210 to 5270, its route table 52 and its chains (**built**).
  The LAN reaches the other office, the lab does not. No address there is private, so a core that is kept away is kept away by the route
  alone. No engineer gets there, through the core or around it;
- three DNS servers of the provider, one with a route of its own (**built**): the router can ask it, a core cannot;
- one ordinary LAN client that tags its frames with an engineer's VLAN, on a port that does not carry it: it must get nothing.

Every step starts from a fresh copy of the router, so a fault belongs to one step. In addition there
is **one life in one piece**: stock, install, turn on, 2 engineers, 31, every operation, upgrade, reboot,
turn off, remove, back to stock. It is compared after each step, and its end with its beginning. That
comparison is the proof of the rollback.

Until the cores are merged, the engineers' networks are made by `netctl`, the real network part without the
daemon, in front of instances from 10 up with small profiles. The steps stay the same when the daemon
makes them; only the commands behind them change. Everything that only says something about the real cores is
marked, and runs again then.

## 4. The steps

"Nothing" means: for everybody who was there before. Steps marked * exist. Each runs beside 2 engineers;
those marked 31 run again beside 31. "By hand": with the real networks, and cores that the test makes until the daemon does.

| step | what existing users may notice | and for the engineers | state |
|---|---|---|---|
| do nothing * (31) | nothing | | done |
| hot install over stock * | nothing | | done |
| install `openclash-office`, turned off, and remove it * | nothing; only its own files and user are new | nothing runs | done |
| turn on, with nobody set up, and off * | nothing; one daemon is new | | done |
| preflight on a router with a conflict, one for each kind * | nothing | refused, with the reason | done: 10 conflicts named, 6 networks refused |
| control instance set up | nothing | | cores |
| engineer added, first and second * | nothing | own exit, own DNS; no LAN, no router but the portal | done by hand, then cores |
| 31st engineer added (31) | nothing | the 32nd is refused | cores: the daemon counts them |
| stop, start * | nothing | no internet; the portal answers | done by hand, then cores |
| suspend, resume * | nothing | nothing answers; open connections end | done by hand, then cores |
| reload of one, Reload All (31) | nothing | open connections stay | cores |
| another link, a broken link, a profile that is refused | nothing | the last good one stays | cores |
| delete, and the slot given to somebody else * | nothing | nothing of the first one is left | done by hand, then cores |
| office allow-list changed * | nothing | the address answers, and no other, also while an engineer is in a call | done by hand, then cores |
| company rules, personal rules, undo, a control choice | nothing | the others keep their rules | cores |
| Wi-Fi password: show, replace, remove | nothing | the step waits for a person | Wi-Fi |
| a core killed *; a core that hangs * | nothing | no internet, no packet past the core, back by itself | done by hand, then cores |
| a core at its memory limit * | nothing | the same | done by hand, then cores |
| daemon killed, alone and during each operation | nothing | who is online stays so | cores |
| `fw4 reload`, `firewall restart`, `network reload` * | as with stock | nothing | done |
| `network restart` * | as with stock | nothing leaves; networks come back by themselves. | done by hand; by themselves: cores (needs the daemon) |
| a VPN with WireGuard reconnects, or takes all traffic for a while * | as with stock | the VPN stays shut to them; their exit stays their own, open connections end once when the way changes | done |
| instance 2 or 9 added and removed * | nothing | nothing | done |
| a firmware upgrade that keeps settings * | as with stock | nothing leaves; networks come back when the packages are there | done by hand, then cores |
| daemon restarted, `openclash-office` upgraded, **while several engineers send UDP all the time** | nothing | who is online stays so | cores |
| WAN away and back * | as with stock | open connections freeze, as everybody's do; new ones work | done |
| reboot * (31) | the reboot, no longer than with stock | nothing leaves before the checks are done | done by hand, then cores |
| power cut during an operation | as a reboot | goes on or is undone, never half open | cores |
| disk full and a core killed meanwhile * | nothing | it comes back; no packet past the core | done by hand, then cores |
| `/tmp` nearly full, memory of the router short | nothing | no operation half done | cores |
| upgrade of `luci-app-openclash` with the helper beside engineers * | nothing | their connections stay | done |
| upgrade of `openclash-office` with nobody set up * | nothing | | done |
| the same with engineers, and one killed half-way | nothing | who is online stays so | cores |
| install killed at any moment, power cut * | nothing, or the reboot | | done, also beside engineers |
| **turn off** (31) | nothing | nothing is left running; the people stay stored | done by hand in the one life *, then cores |
| **remove `openclash-office`** (31) | nothing; the router compares equal to before the install | everything of theirs is erased | done with nobody set up *, then cores |
| **back to stock OpenClash with the helper** * | open connections to uhttpd and nginx close once | | done, also after engineers were there |
| **backup put back** * | a reboot | | done |

### Refused by design

These are tested to be refused, each with the router unchanged: a VLAN, network, port, mark, route table or
fake-IP range in use; a LAN bridge that filters VLANs; `auto_includes 0`; a policy rule that decides before
ours; removing `luci-app-openclash` while `openclash-office` needs it; stock with the helper while another
instance exists.

## 5. Leaks

On the WAN port, for the whole length of every step with engineers, a packet fails the run when it

- has an engineer's address as its source, or an IPv6 address of their device;
- goes to an address that only engineers ask for and was not sent to their proxy server;
- is a DNS question for a name that only engineers ask for, to anybody but their core's own servers.

On the LAN side, an engineer's device asks all the time for the router's LuCI and ssh, the printer, the lab, a container,
the VPN and the other engineers. One answer fails the run, unless the allow-list has it.

## 6. Numbers that are recorded

For 0, 2 and 31 engineers, idle and under the same load, **each load for at least three minutes** (closed connections count for two, so a
table that is too small looks fine for the first 20 s) and with a connection table of 262,144. A device that uses one source port for two
addresses loses a connection now and then with OpenClash alone too, so each failure is looked at before it counts. Recorded: memory in all and of each core, CPU, delay to the
first byte (median and 99%), throughput, entries in the connection table, disk and `/tmp`. For each step: how long it took and
the longest pause of each probe. They go into the rollout plan, each with the run it comes from.

**So far, in the VM** (`load-0`, `load-2`, `load-31`; three runs each, 2 January 2027; the range is over the runs). Four processors of a server and 4 GB, cores made by the test with
small profiles: good for comparing 0, 2 and 31 with each other, not for saying what the real router will show. The load, for 200 s: a laptop through Clash and a device past Clash,
each with 25 new connections/s and 20 Mbit/s each way, and each engineer with 5 new connections/s and 2 Mbit/s each way.

| | no engineer | 2 | 31 |
|---|---|---|---|
| idle, laptop: first byte, median | 2.4 to 2.9 ms | 2.8 to 3.0 | 2.7 to 3.7 |
| load, laptop: median / 99% | 3.7 to 3.9 / 5.9 to 6.4 ms | 3.6 to 4.0 / 5.8 to 6.8 | 4.8 to 4.9 / **45 to 50** |
| load, past Clash: median / 99% | 2.3 to 2.5 / 4.1 to 4.3 ms | 2.5 to 2.6 / 4.2 to 4.9 | 3.1 to 3.4 / **36 to 43** |
| load, engineers: median / 99% | | 3.7 to 3.9 / 5.6 to 7.0 ms | 5.9 to 6.3 / 19 to 21 |
| laptop: connections that failed, of 5,000 in each run | 3, 0, 0 | 1, 4, 1 | 0, 0, 1 |
| engineers: connections that failed, in each run | | 0 of 2,000 | 4, 3, 2 of 31,000 |
| most throughput of the laptop, each way | 720 to 754 Mbit/s | 719 to 726 | 729 to 748 |
| processor under load | 3 to 10% | 3 to 5% | 13 to 17% |
| least memory available under load | 3,698 MiB | 3,672 | 3,175 |
| connection table, most entries | 24,361 | 25,928 | 49,593 |
| disk / `/tmp` used | 185 / 11 MiB | 199 / 12 | 204 / 17 |

Each engineer's core takes 46 to 47 MiB, the office's 89 to 90. With 31 engineers one connection in a hundred of the office waits about 40 ms longer; the cause is not
looked into. The few connections that failed timed out, with no engineer there too. Past Clash none failed.


## 7. What "done" needs, and where it comes from

| the ticket asks | shown by |
|---|---|
| add, stop, suspend, resume, reload, delete up to 31, through the real pages and the portal | section 4, run through LuCI's own calls and the portal; the command line for the rest |
| clients, DNS, exits, firewall, routes, containers, VPN and other instances the same; long connections open | sections 1 and 2 around every step |
| no traffic past the proxy in reloads, crashes, reboots, a full disk, low memory, a WAN reconnect | section 5, in those steps |
| invalid profiles, a crashed core, partial setup, an interrupted upgrade | section 4; the partial setup by killing the daemon at each step of its journal |
| turning off, removing and going back to stock each restore what was there | the three steps in bold, and the one life |
| a rollout plan with every interruption | [office-rollout.md](office-rollout.md) |

## 8. How sure a pass is

- Every new probe and every new comparison gets a self-test: a deliberate fault that it has to find.
- A step that passes runs three times in the end, those with a kill or a power cut at least ten times, at
  different moments. The report gives the number of runs, not only "passed".
- A fault that stock has too is recorded as such and only then allowed.
- The final run uses the packages that CI built from master, and names their sha256.

## 9. Order of work

1. The probes of gaps 1 and 2, with their self-tests. They also say whether the results so far hold.
2. The capture on the WAN port, two engineers, the steps marked "now".
3. 31 engineers, the one life, backup.
4. The steps marked "cores" and "Wi-Fi" as soon as those are merged; then everything again on that master.
5. The numbers into the rollout plan, and the plan itself walked through in the VM, command by command.
