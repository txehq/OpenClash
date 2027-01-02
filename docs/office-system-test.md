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
| 4 | WAN reconnect, `network reload`, `fw4 reload`, `firewall restart` with the existing networks beside engineers | four steps, each run on stock too: what stock also does is no fault of ours. Stock itself lets clients past Clash for 5 to 8 s in three of them. Nothing of the engineers leaves | **done**; `network restart` is left |
| 5 | A new device that joins during a step | a client without a lease asks for one every few seconds | now |
| 6 | Port forward from the WAN | one in the made-up office, with an open connection through it | now |
| 7 | Load and time: does the LAN get slower? | delay and throughput of the LAN with 0, 2 and 31 engineers under load; memory, CPU, connection table, disk and `/tmp` noted every 5 s | frame now, numbers cores |
| 8 | What grows slowly: memory, log, `/tmp`, connection table | 31 engineers for eight hours with the hourly work going on; the last hour must look like the second | cores |
| 9 | A backup of the router put back (`sysupgrade -b`, `-r`), and a firmware upgrade that keeps settings | backup taken, feature used, turned off and removed, backup put back, reboot, compared. Without removing first, the engineers' cores come back with the boot | backup **done**; firmware upgrade now |
| 10 | A real container engine, which writes its own rules when it restarts | `dockerd` in the VM, one restart beside engineers. Only if a site runs it | now, optional |
| 11 | A VPN with encryption that reconnects, one that takes all traffic, one that makes a host route for a DNS server | WireGuard to a far end in the container; its host route must be reported as the reason | now |
| 12 | Other instances beside engineers: instance 2 with its own clients | instance 2 in the office for every step with engineers | now |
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

- **An office service cannot be allowed while engineers use UDP** (`SetOfficeAccess` in `office/internal/backend/router/network.go`). The first change of the list
  after a start ends every UDP flow of every engineer. One that is in use is back at once, so after 20 tries the change ends with "connections could not be ended",
  and the new service stays shut for everybody. With a packet every 5 ms it failed in 6 of 6 tries; on a busy router the light traffic of two test devices was
  enough, ten tries in a row, in 2 of 3 runs. Nothing leaks. Here it was `netctl`, which is a new start each time; the daemon has it until its first change succeeds. Way
  round: shut the engineers' networks for the moment of the change.
- **A core made without its firewall mark is not held back by any rule.** The router knows what a core sends by `routing-mark` alone. The test's first cores
  had none, and engineers reached a container and the other office through them. The daemon sets the mark and checks it in the running core (TXE-13759); this check will
  show whether it always does.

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
| turn on | nothing; one daemon is new | | now |
| preflight on a router with a conflict, one for each kind | nothing | refused, with the reason | now |
| control instance set up | nothing | | cores |
| engineer added, first and second * | nothing | own exit, own DNS; no LAN, no router but the portal | done by hand, then cores |
| 31st engineer added (31) | nothing | the 32nd is refused | now, then cores |
| stop, start * | nothing | no internet; the portal answers | done by hand, then cores |
| suspend, resume * | nothing | nothing answers; open connections end | done by hand, then cores |
| reload of one, Reload All (31) | nothing | open connections stay | cores |
| another link, a broken link, a profile that is refused | nothing | the last good one stays | cores |
| delete, and the slot given to somebody else * | nothing | nothing of the first one is left | done by hand, then cores |
| office allow-list changed * | nothing | the address answers, and no other. **Open fault:** the first change after a start is refused while any engineer sends UDP, [see below](#found-beside-engineers) | done, one fault open |
| company rules, personal rules, undo, a control choice | nothing | the others keep their rules | cores |
| Wi-Fi password: show, replace, remove | nothing | the step waits for a person | Wi-Fi |
| a core killed *; a core that hangs * | nothing | no internet, no packet past the core, back by itself | done by hand, then cores |
| a core at its memory limit | nothing | the same | now, then cores |
| daemon killed, alone and during each operation | nothing | who is online stays so | cores |
| `fw4 reload`, `firewall restart`, `network reload` * | as with stock | nothing | done |
| `network restart` | as with stock | networks come back by themselves | cores (needs the daemon) |
| WAN away and back * | as with stock | open connections freeze, as everybody's do; new ones work | done |
| reboot * (31) | the reboot, no longer than with stock | nothing leaves before the checks are done | done by hand, then cores |
| power cut during an operation | as a reboot | goes on or is undone, never half open | cores |
| disk full, `/tmp` nearly full, memory short | nothing | no operation half done; no packet past the core | now, then cores |
| upgrade of `luci-app-openclash` with the helper beside engineers * | nothing | their connections stay | done |
| upgrade of `openclash-office`, and one killed half-way | nothing | who is online stays so | now, then cores |
| install killed at any moment, power cut * | nothing, or the reboot | | done without engineers; now with them |
| **turn off** (31) | nothing | nothing is left running; the people stay stored | done by hand in the one life *, then cores |
| **remove `openclash-office`** (31) | nothing; the router compares equal to before the install | everything of theirs is erased | now, then cores |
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
