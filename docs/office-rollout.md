# Office network: putting it on a real router

Draft (TXE-13765), for the person who does it. **Not ready for use:** the engineers' real cores (TXE-13759) and the
Wi-Fi steps (TXE-13764) are not merged, and the test of the whole system
([office-system-test.md](office-system-test.md)) has run in part only, with cores that the test made by hand. Names and addresses here are made up; write the real ones into
a private copy.

Where a number comes from:

- **[VM]** measured on the test VM with what is on master. A slower router takes longer.
- **[branch]** measured in the VM with TXE-13759, which is not merged. It can still change.
- **[design]** how it is built, tested in part or not yet.
- **[open]** nobody knows yet. Step or person that will find out is named.

## The plan in short

| step | who can notice | how long | way back |
|---|---|---|---|
| 0. look, without changing anything | nobody | | |
| 1. backup and baseline | nobody | | |
| 2. our OpenClash over stock, with the helper | nobody [VM] | install about 4 s [VM] | helper with stock: open pages of LuCI and nginx close once [VM] |
| 3. one planned reboot | **everybody** | 20 s without network, 50 s without Clash [VM] | |
| 4. `openclash-office`, turned off | nobody [VM] | | remove it: nobody notices [VM] |
| 5. one switch port for the test engineer | depends on the switch [open] | | port back as it was |
| 6. turn on, control, one test engineer by cable | nobody [design; the network part VM] | | turn off |
| 7. the engineers' Wi-Fi name | **perhaps everybody on Wi-Fi** [open] | | delete the name |
| 8. second engineer, then 5, 10, all | nobody | | suspend, or turn off |

Steps 2 and 3 are done days before step 4, so that a problem has one possible cause. At least one working
day between steps 3, 4, 6 and 8. Steps 3, 5 and 7 need an announced quiet hour.

**Go on only when every check of a step is right. "Probably fine" is a stop.**

## Stop at once when

The limits here, and the days between the steps, are a proposal with some margin, not measured.

- any existing client has no internet, another exit address, no DNS or no lease;
- an engineer's device shows an exit address that is not its own, or reaches the LAN;
- LuCI or ssh does not answer;
- less than 300 MB of memory is available, or less than 60 MB of disk, or less than 8 MB in `/tmp`;
- the connection table is more than three quarters full;
- the check (`oc-office preflight`) reports a problem that was not there before.

Then go to [Going back](#going-back), to the first line that ends the trouble. Save `logread`, `oc-office ops` and
`oc-office log` before any reboot: the system log is gone after one.

## 0. Look, without changing anything

Everything here only reads. Write the answers down; each has a reason to stop.

| look | command on the router | stop when |
|---|---|---|
| firmware and processor | `cat /etc/openwrt_release; opkg print-architecture` | not OpenWrt 24.10 with `opkg`, or not `x86_64`: no other package is built so far |
| firewall | `fw4 check; uci -q get firewall.@defaults[0].auto_includes` | no firewall4, or `auto_includes` is 0: the networks are refused |
| the LAN bridge | `cat /sys/class/net/br-lan/bridge/vlan_filtering` | not 0: the networks are refused |
| numbers in use | `ip -br addr; ip route show table all; ip rule` | something uses VLAN 401 to 431, 10.40.0.0/16, or a VPN's far side does. Choose others in `/etc/config/oc-office` **before** the first engineer |
| policy rules before ours | `ip rule` | a rule with a number up to 403 that matches every destination: the networks are refused |
| disk | `df -k /overlay /` | below [what is needed](#disk) |
| `/tmp` and memory | `df -k /tmp; free -m` | below [what is needed](#memory) |
| connection table | `cat /proc/sys/net/netfilter/nf_conntrack_max /proc/sys/net/netfilter/nf_conntrack_count` at a busy hour | see [below](#the-connection-table) |
| DNS servers of the cores | see [below](#dns-servers-of-the-cores) | no server that the cores can reach |
| other OpenClash instances | `ls /etc/config/openclash*` | instances 2 to 9 take room from the fake-IP range: with any of them, 31 engineers need a second range. One that is added **later** needs a fake-IP range of its own, outside 198.19.0.0/16, or it is refused [VM]. And: [who reloads the firewall](office-system-test.md#who-reloads-the-firewall) |
| ways to other offices (a VPN such as Tailscale) | `ip rule; ip route show table all \| grep -v '^default'` | the other side uses 10.40.0.0/16. Otherwise nothing: its policy rules may stay, and a network it has a route for is refused to engineers by itself |
| offloading | `uci show firewall \| grep flow_offloading` | never: engineers are not offloaded. Note it, for step 3 |
| VPN that takes all traffic | `ip route show table all` | many routes that together cover everything: no core would get out |
| packages | `opkg list-installed \| grep kmod-nft`, and whether `opkg update` works | the kernel modules come from the feed of exactly this firmware; a self-built one may not have them |

### The switch

**This is the one protection that the router cannot give.** Whoever can put a frame with an engineer's VLAN number on
the wire is in that engineer's network: no password is asked for, and it gets that engineer's internet and exit address.

- Draw every cable: router port, switch, access point, wall sockets. An engineer VLAN (401 to 431) may be carried,
  tagged, only between router, switch and access point, and to a test socket while it is needed.
- All other ports: ordinary access ports that **drop** tagged frames. Many switches pass unknown tags by default.
- A switch without VLAN settings passes everything. Anything plugged into it can tag. Then stop here.
- The same is true for free LAN ports **on the router itself**: its bridge does not filter VLANs and must not.
  Nothing but the switch may be plugged in there.
- The engineer VLANs must not exist yet for something else, and the VLANs in use stay as they are.

Prove it, in step 6, when the first network exists. On a Linux laptop at an ordinary socket, and once more at
each kind of socket. First at the test socket, where it has to get a lease: otherwise the test proves nothing.

```sh
sudo ip link add link eth0 name test401 type vlan id 401 && sudo ip link set test401 up
sudo busybox udhcpc -i test401 -n -q -s /bin/true     # must say "no lease"
sudo ip link del test401
```

### Disk

| | free space needed |
|---|---|
| our OpenClash over stock, with the helper | 35 to 45 MB in the tests, during the install only [VM]. The helper prints the numbers for your router and refuses if there is less |
| `openclash-office` | 27 MB installed, 11 MB for its package file [VM]. A compressed overlay needs less |
| each engineer's stored profile | at most 12 MiB, usually far less; it is stored only while 32 MiB stay free [branch] |

Plan 100 MB free for one engineer and 500 MB for 31. Package files go to `/tmp`, which is memory: two of 11 MB.
Never let `/tmp` fill up: OpenWrt itself then restarts the router [VM].

### Memory

| | |
|---|---|
| one core with a large profile (4,000 rules, lists of 164,000 entries) | 80 MiB, up to 190 for a moment while it loads [branch] |
| control and 31 engineers with such profiles | 2.5 GiB. **2 GiB in the router are not enough, 4 GiB are** [branch] |
| the daemon while it prepares the largest profile it accepts | 200 MiB [branch] |

For control and one engineer, 800 MB should be available (`free -m`, last column) before step 6. That is two cores,
one of them loading, the daemon at work, and 300 MB left.

### The connection table

All clients of the router share one table. One connection through a core takes two or three entries. Engineers get
half of it at most, whatever they do, so the other half must be enough for everybody else at the busiest hour.

| size (`nf_conntrack_max`) | all engineers | each | good for |
|---|---|---|---|
| 65,536 (usual) | 32,768 | 2,048 | the first two engineers. **Not for more:** see below |
| 262,144 | 131,072 | 8,192 | 31 |

What ends first is not the number of open connections but of new ones, because a closed one counts for two minutes:

- **65,536:** about 50 new TCP connections a second for all engineers together, which is 14 engineers with 4 a second each [VM]. 31 such engineers
  were fine for 20 s; after three minutes more than half of the new connections failed [branch].
- **262,144:** 219 a second for five minutes, about 57 such engineers. 9 of 65,956 failed [VM].
- Now and then one new connection fails at any size: when a device uses one source port for two addresses at a time. OpenClash does that
  without engineers too, and the device tries again after a second [VM].
- One engineer alone gets 34 new TCP connections a second for long with the larger table, 8.5 with the usual one ([the limits](office-network.md#limits-of-connections)).

**262,144 is a condition for going from two engineers to five** (step 8). If the count at the busy hour is more than a third of
the size today, make the table larger before the first engineer. The feature never changes the
size, it is the administrator's choice. To change it, not in the same step as anything else:

```sh
echo 'net.netfilter.nf_conntrack_max=262144' > /etc/sysctl.d/90-conntrack.conf
sysctl -p /etc/sysctl.d/90-conntrack.conf
```

A full table of this size takes roughly 80 MB (an estimate, not measured). Nobody's connection is touched. Back: delete the
file and set the old number.

### DNS servers of the cores

A core may only go where nothing but a default route leads. So a DNS server that has a route of its own is refused,
for engineers only, and their names do not resolve while everybody else's do. Providers and VPN programs add such routes.
AdGuard Home or mosdns on the router or the LAN cannot be used either. Find out which servers the cores will ask (those
of the WAN, unless set otherwise), and for each:

```sh
ip route show table all match 192.0.2.53
```

Good: only lines that begin with `default`, `local default`, `throw`, `0.0.0.0/1` or `128.0.0.0/1`. Any other line keeps the cores away:
choose another public server for them (`dns` in `/etc/config/oc-office` [branch]). Ask the same about the
address of each engineer's **proxy server**. Look again after a change of provider or VPN.

## 1. Backup and baseline

- `sysupgrade -b /tmp/before.tar.gz`, and **copy it off the router**. It holds passwords and links: keep it as you keep
  those. Keep the firmware image of the installed version as well.
- Have a second way in that does not need the network: a screen and keyboard or a serial cable, tried out. Somebody is on site for steps 3, 5 and 7.
- Have the stock package file, `luci-app-openclash` 0.48.002, on the router's disk or on your laptop.
- Save the state as text, off the router: `nft -s list ruleset`, `ip addr`, `ip route show table all`, `ip rule`, `uci show`
  (secrets again), `ls /etc/rc.d`, `opkg list-installed`, `netstat -lntup`, `free`, `df`.
- From one client **of each existing network**, note: address and DNS server from DHCP, the exit address, one foreign and one
  domestic site, an internal name, the printer, the VPN, each container service. This list is called "**the round**" below. It takes a
  few minutes and is done again after every step.

**Check:** the backup can be opened on your laptop and holds `/etc/config/openclash`.

## 2. Our OpenClash over stock, with the helper

**The first upgrade goes through the helper, never through a plain `opkg install` and never through the
page "Update".** The scripts of the *installed* version decide what an upgrade stops. Stock's and v0.48.002_p1's stop
Clash: everybody is without it for 13 to 30 s, and meanwhile whoever asks by address leaves with the office's own address [VM]. From v0.48.002_p1 UDP was away once more
for about 3 s, half a minute later, in 2 of 4 runs [VM]. If the power fails meanwhile, OpenClash stays off until the
helper has run. Later versions update themselves through the helper.

**Not with the release v0.48.002_p1.** Its helper is the old one, which can reset all settings when the disk is full and restart the
router when `/tmp` is. Use 0.48.002_p2 or later. That release comes after the test of the whole system, in two steps of their own: a
pull request that only raises the version (a build of master still calls itself 0.48.002_p1, so nobody could tell the two
apart on the router), and then the release itself.

```sh
cd /tmp
sha256sum luci-app-openclash.ipk        # the same as in SHA256SUMS of the release
tar -xzOf luci-app-openclash.ipk ./data.tar.gz \
  | tar -xzO ./usr/share/openclash/openclash_hot_install.sh > /tmp/oc-hot.sh
sh /tmp/oc-hot.sh --check luci-app-openclash.ipk    # changes nothing
pidof clash
sh /tmp/oc-hot.sh luci-app-openclash.ipk
pidof clash                              # the same numbers
```

- **Interrupted:** nothing. Cores, connections, LuCI and nginx go on [VM]. If nginx is installed the helper can say that a
  reload of it is due; do that in a quiet moment. It closes the open connections to nginx.
- **Stop** when `--check` or the install prints `refused, nothing was changed`. It says what is missing. Don't use
  `--without-rollback` for the first upgrade; free some space instead.
- **No step of this plan reloads the firewall** [VM]: not this one, not step 4, not an engineer set up or removed. Only an instance from 2 to 9, added or removed, does, at the next "Save & Apply" in LuCI.
- **If it is cut short:** do nothing for a minute. The version that was there comes back by itself, after a power cut with the
  next boot [VM: 30 installs killed at different moments, all 30 came back].
- **Check:** the round; `opkg list-installed | grep openclash`; LuCI shows the same settings and the same choice of node.
- **Back:** the same helper with the stock package. Clash goes on; open connections to uhttpd and nginx close once [VM].

## 3. One planned reboot

The next reboot would start the new version anyway, perhaps at a bad moment. Do it now, while somebody is there.

- **Interrupted: everybody.** In the VM everything was away for 20 s, DNS for 27 s, traffic through Clash for 48 to 53 s with two instances
  (41 to 45 s with stock and one; 12 runs each). For about two minutes more a new connection may fail for a moment [VM]. All open
  connections break. A real router adds the time its firmware needs to start.
- **For about 16 s of it, existing clients leave past Clash**, with the office's own address: the network is back, and Clash's rules are
  not yet. Only what asks by address, as names don't resolve yet. Stock does the same at every reboot, as long [VM].
  The same happens before the router goes down: OpenClash stops first, and the network goes on for about 14 s more with two instances, 7 s with stock and one [VM].
  Who must never show that address should be told before. It does not hold for engineers: their networks don't exist until their core was checked.
- **With software flow offloading on** (`uci -q get firewall.@defaults[0].flow_offloading`) a UDP flow that begins or goes on in those 16 s, such as a call, can stay past Clash
  until it pauses: an offloaded flow skips the rules that come later. In the VM it lasted 19 s in one run and more than 86 s, until the
  measurement ended, in another; the second was stock [VM]. Ending and starting the call helps.
- **Check:** the round, and the list of step 1 compared with its first version.
- **Stop:** not back after 5 minutes: the second way in, then [Going back](#going-back).

## 4. `openclash-office`, still turned off

```sh
opkg update
opkg install --noaction /tmp/openclash-office.ipk   # what would come with it
opkg install /tmp/openclash-office.ipk
oc-office preflight --offline
```

- **Interrupted:** nothing. Only its own files, its user `ocportal` and the kernel modules it needs are new. Nothing of it runs [VM].
- **Stop** when `--noaction` wants to upgrade or remove anything, or a kernel module is missing.
- **Check:** every line of the preflight. It names each conflict: VLAN, network, port, mark, route table, fake-IP range.
  A line with `"note": true` is only a remark. Change the numbers now: some cannot be changed once somebody is set up. The round.
- **Back:** `opkg remove openclash-office`. The router is as before, down to the last rule [VM]. Never add `--autoremove`: other programs, OpenClash
  too, may use the same kernel modules.
- **Never `opkg install --force-reinstall` for this package**, from now on: for opkg that is a removal, and with it goes [everything of the engineers](#what-removing-takes-with-it) [VM]. A plain `opkg install` of a newer version keeps it all.

## 5. One switch port for the test engineer

Carry VLAN 401, tagged, from the router's port to one test socket. Only that VLAN and only there.

- **Interrupted:** depends on the switch [open]. Many apply a change without a pause, some restart the port or all
  of it. Find out on a spare switch or from its manual, and do it in a quiet hour. Never touch the management VLAN or
  the port you are connected through.
- **Check:** the round. **Back:** the port as it was.

## 6. Turned on, with one test engineer

The test engineer is someone from the team, at the test socket, with their usual work on **another** network, so nothing
depends on the test. Their subscription link is a spare one with its own exit address.

1. LuCI, Services > Office Network: turn on. Or `uci set oc-office.office.enabled=1; uci commit oc-office; /etc/init.d/oc-office restart`.
   **Check:** preflight without a problem; the round.
2. The control profile. **Check:** it is `online`. It serves nobody.
3. The engineer. Setting up checks the exit before the network is opened. **Check:** state `online`; the round.
4. At the engineer's device (a laptop with VLAN 401, or an ordinary one when the switch takes the tag off at that socket):

| ask | right answer |
|---|---|
| address and DNS from DHCP | 10.40.1.x, both from 10.40.1.1 |
| exit address, in a browser and with UDP (a call, a speed test) | their own one, not that of the office |
| IPv6 test page | no IPv6 |
| LuCI, ssh, the printer, a container, another network, the VPN's far side | none answers |
| one service on the allow-list, when there is one | answers; its neighbour does not. Also while an engineer is in a call [VM] |
| the portal | opens, signs in, a personal rule works and can be undone |
| the test at an ordinary socket from [The switch](#the-switch) | no lease |

5. Now the faults, while the engineer's device downloads something and a colleague on the LAN does too:

| do | the engineer sees | everybody else |
|---|---|---|
| Reload | nothing; a new connection may wait a moment (57 ms at most [branch]) | nothing |
| stop, start | no internet, the portal opens; then back | nothing |
| suspend, resume | nothing answers; then back | nothing |
| kill their core (`kill -9` of the process with `openclash_11`) | no internet, **never the office's exit address**; back within about a minute | nothing |
| delete, and set up again | everything is new | nothing |

6. Leave it for at least two working days, with one planned reboot in between. After a reboot nobody has access until their exit was checked: the engineer waits longer than everybody else [design; the time follows from the system test].

- **Also true from now on, for the engineer only:** `/etc/init.d/network restart` takes their network away until the
  daemon has made it again; while the firewall is stopped they have no internet, but reach LuCI and ssh on
  10.40.1.1.
- **`/etc/init.d/network restart` is for emergencies only**, with stock too: everybody is away for 2 to 3 s, then past Clash for about 20 s in all, and the policy rules of VPN programs
  such as Tailscale are gone until those are restarted [VM].
- **For everybody else, as before with stock:** each time the firewall is reloaded (any change on a firewall page of LuCI does it) and each time **the WAN
  reconnects**, firewall4 makes its rules anew, and OpenClash adds its own some seconds later. For those 5 to 8 s existing clients leave past Clash with the
  office's own address when they ask by address, and get no new connection when they ask by name; open connections stay [VM]. A UDP flow can stay past Clash
  for longer, as in step 3. Engineers are not affected: their rules are in a table of their own, and nothing of theirs left past their core [VM].
  A provider that reconnects every night does this every night.
- **A reboot takes longer with many engineers.** With 31, the existing clients were without Clash for 56 to 68 s in 8 runs, with two for 45 to 51. 18 to 29 s of it
  instead of about 10 are before the router goes down: the existing core stops first, then the others, and the network still works meanwhile.
  The engineers were back after 66 to 81 s, with two of them after 41 to 45 [VM, cores made by hand; again with the daemon].
- **Check after two days:** the round; memory, disk, `/tmp` and connection table against step 0; `oc-office log`.
- **Back:** suspend (one person, at once) or turn off.

## 7. The engineers' Wi-Fi name

One new name with a private password for each person, in the controller of the access points. Existing names are not changed.

- **Interrupted:** not known whether adding a name drops the clients of the existing ones for some seconds
  [open: a trial on a test site]. Until then, count on everybody on Wi-Fi losing the connection, and do it in a quiet hour.
- The access point's switch port has to carry the engineer VLANs, tagged, **and keep what it carries now**. Do that first, as step 5.
- The password is put in by hand, as the page says. It is shown for that step only.
- **Check:** the round from a phone on each existing name; the engineer's phone on the new name gets 10.40.1.x and
  their exit; a second engineer's password leads to the other network; a phone cannot reach another engineer's.
- **Back:** delete the new name in the controller, and the VLANs from the port. Count on the same short loss.

## 8. More engineers

| then | before | look at |
|---|---|---|
| the second | | each has their own exit; neither reaches the other |
| 5 | two quiet working days with two, and **a connection table of 262,144** | memory for each one more, connection table at the busy hour |
| 10 | a quiet week | the same |
| all | a quiet week | 4 GiB of memory when there are more than about 15 with large profiles |

Before each group, count: available memory now, less 110 MB for each new engineer, less 500 MB. Below zero is a stop. Carry only the
VLANs on the switch that are in use.

**Later upgrades:** OpenClash from its update page or with the helper, `openclash-office` with `opkg install`. Neither with `--force-reinstall`: one
loses the engineers, the other stops
OpenClash, and before the repair of TXE-13744 [could lose its settings](office-system-test.md#found-in-openclashs-package). It keeps the
state, and who is online stays online [design]. One at a time, one day apart, with the round after each.

**A new firmware** is not an upgrade like these: everybody is away for minutes, and every package is gone. On a router with a large disk partition it is a day of its own, with somebody on site:

1. Engineers off (b below). Then a backup, off the router, and a copy of `/etc/openclash/core`.
2. `/etc/sysupgrade.conf` names what no package knows: own start scripts, `/etc/sysctl.d/`, settings of programs put in by hand. Note which instances are on.
3. **The settings have to fit on the boot partition.** `sysupgrade` does not say when they don't, and cuts them off [VM]. Delete the files in `/etc/openclash/core` (what runs goes on), then compare
   `sysupgrade -b /tmp/b.tgz; ls -l /tmp/b.tgz` with `df -k /boot`. Not clearly smaller: stop.
4. Use an image with the partition sizes of this router. With the one as published the disk is small again, and the packages do not fit.
5. After it: the packages, the core back in its place **before** OpenClash is installed, OpenClash, `openclash-office`. Turn on again every instance that was on: the installation turns them all off [VM]. One more reboot, then the round.

## Going back

From small to large. Take the first line that ends the trouble. No line needs the ones above it, unless it says so.

| | do | existing users notice | engineers | what is lost |
|---|---|---|---|---|
| a | suspend one engineer | nothing | that one is cut off at once | nothing |
| b | turn off: `uci set oc-office.office.enabled=0; uci commit oc-office; /etc/init.d/oc-office restart` | nothing [VM, with 31 networks; cores made by hand] | all without network | nothing: people, links and choices stay for when it is turned on again [branch] |
| c | `opkg remove openclash-office` | nothing [VM for the networks] | as b | **everything of the engineers**, see below |
| d | stock OpenClash with the helper. Needs c, and no instance but the first: `/usr/share/openclash/openclash_instance.sh remove <n>` | open connections to uhttpd and nginx close once [VM] | | the other instances that were removed |
| e | **first b and c**, and d where stock is wanted. Then the backup of step 1: `sysupgrade -r before.tar.gz; reboot` | a reboot (step 3) | as c | every setting changed since step 1. **It does not remove engineers, see below** |
| f | the firmware image, settings from the backup | minutes, and packages are installed anew | as b | as e |

**A backup put back does not remove engineers.** It brings old settings back and deletes nothing: what is newer than the backup stays, packages too. Put back while engineers are there, their
cores start again with the reboot [VM]. So, in this order: turn off (b); `opkg remove openclash-office` (c); see that `ls /etc/config/openclash*` shows only what was there in step 1; then the backup.

After b and c, set the switch ports and the Wi-Fi name back too: an empty VLAN harms nobody, but a forgotten one
is open to the next use of the number.

**If the removal is refused** ("an engineer's network could not be taken down"), the package stays on purpose. Turn off (b), look at
`logread`, try again. Don't force it: then nothing is left that knows how to take the rest away.

### What removing takes with it

`opkg remove openclash-office`:

- **goes:** all engineers with their links, profiles, personal rules and versions, company rules, the office allow-list, the control
  profile and its choices, the 90-day log, `/etc/config/oc-office`, the user `ocportal`, every network, rule, route and core of theirs, and
  passwords that the router gave to the Wi-Fi controller itself;
- **stays, and a person has to see to it:** Wi-Fi passwords that were put in by hand (they go on working on the Wi-Fi and lead into an empty
  network), the Wi-Fi name, the VLANs on the switch, the accounts of the sign-in service, the subscriptions at the
  provider, the portal's certificate and its name in the DNS, a larger connection table, the kernel modules;
- **to keep any of it**, copy `/etc/oc-office`, `/etc/config/oc-office` and the output of `oc-office log` off the router first. They hold secrets.

**`opkg remove luci-app-openclash` is not a way back.** opkg should refuse it while `openclash-office` is installed [design]. After that it takes every
instance, the first one too. Everybody behind it then has **no DNS** if their DNS goes through Clash, and leaves directly where
it does not [VM]. Stock does the same. Go back to stock with the helper (d) instead.

## Still open

| question | who finds out |
|---|---|
| the version raised to 0.48.002_p2, in a pull request of its own; then the release (step 2) | after the system test, before step 2 |
| all lines marked [branch] and [design] | the system test, on master |
| does a change on the switch or a new Wi-Fi name interrupt others | a trial on a test site |
| how long the first router needs to boot, and to bring the engineer back | step 3 and step 6 |
| a WAN that is PPPoE over a VLAN: the VM has a plain Ethernet port. How long existing clients are past Clash after a reconnect there | step 3: pull the WAN cable once, and look at the exit address |
| does stopping 31 cores at a reboot take as long with the daemon | the system test, once the cores are merged |
| offloading in the router's network card | the system test covers software offloading; the card itself only step 6 |
| what 31 engineers cost on this processor | step 8, from 5 on; [in the VM](office-system-test.md#6-numbers-that-are-recorded) about 1 ms more delay for the office in the median, and about 40 ms for one connection in a hundred |
