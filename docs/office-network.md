# Office network

`openclash-office` is an optional package. It gives each engineer a network of their own, with
their own OpenClash instance, subscription and exit address; a page in LuCI to add and remove
people; and a portal where they edit their personal rules.

This document is the agreed design. The source is in [`office/`](../office/README.md). Built so
far: the daemon, its state and journal, the numbering checks, both sockets, the command line, the
engineers' networks, the portal and the LuCI pages.
The other parts that change a router (instances, Wi-Fi passwords, profile import, rules, selection
follow) come later. Until they are there the daemon
refuses to set anyone up.

## Hard rules

1. Nothing that exists changes: interfaces, bridges, VLANs, Wi-Fi, DHCP, firewall, NAT, routes,
   policy rules, other DNS services, the OpenClash instances that are there and their
   selections, containers, VPN, administrator access.
2. Installing does nothing until an administrator turns the feature on. Removing it restores the
   previous behaviour.
3. Check before changing. A VLAN, network, port, mark, route table or fake-IP pool that clashes
   with anything live is refused, with the reason. Nothing is silently overwritten or renumbered.
4. No shared service restarts. dnsmasq, other DNS services, firewall4 and the other instances
   keep their process ids, and firewall4 is never flushed or fully reloaded.
5. Fail closed. An engineer whose instance is stopped, crashed, starting or unhealthy has no
   internet. They can only open the portal, to see why. A reload alone is no reason to block: their traffic still leaves only through their
   own core, with the company rules in force. They never reach another profile, instance 1 or a direct route.

## Parts

- `luci-app-openclash`: instance numbers above 9. Instances 1 to 9 keep every port, name, mark
  and range they have.
- `openclash-office`:
  - `oc-officed`, the root daemon and only writer of the office state. It has two sockets in
    `/var/run/oc-office`: `admin.sock` (root, 0600) for LuCI and the `oc-office` command, and
    `portal.sock` (group `ocportal`, 0660) for the portal.
  - `oc-portal`, the HTTPS portal, running as user `ocportal`. It has no access to the state,
    LuCI, a core's API or the admin socket.
  - LuCI pages: Engineers, Control, Company rules, Reload.

State is in `/etc/oc-office` (0700). A file is written to a temporary name, synced, then renamed.
An operation of several steps is a journal entry. A person, their slot and their journal entry
are one write, so a crash cannot leave a slot without an operation or give it out twice. After a
crash or reboot the daemon goes on from the step that was cut off; every step can be repeated.
An operation that ends with an open network starts over from its first step, because a reboot may
have undone the earlier ones.

A restart of the daemon interrupts nobody. The access is a state of the kernel, so it holds
while the daemon is down. When it starts it takes over what is there. An engineer stays online,
untouched, when the kernel's boot id is the one their network was opened under, the network is open,
the core is the same process with the same configuration, and the stored rules are in force. Only
their exit is checked again, in the background, and only they are blocked if that fails. A full disk
is no such failure: what cannot be written is logged, and the network stays as it is. An engineer
for whom something differs, cannot be read or was in the middle of a change is blocked until they
have been checked. After a reboot that is everyone. Each is checked on their own, so one whose
instance hangs delays nobody else. The office allow-list is the one thing all
share, see below for when it cannot be set.

## Numbering

`/etc/config/oc-office`, section `office`:

| option | default | |
|---|---|---|
| `enabled` | 0 | |
| `max_engineers` | 31 | up to 254 |
| `vlan_base` | 400 | slot s has VLAN `vlan_base` + s |
| `cidr_base` | 10.40.0.0/16 | slot s has the s-th /24 |
| `port_base` | 20000 | ten ports for each instance from 10 up |
| `mark_base` | 0x4000 | one mark and route table for each instance from 10 up; the same numbers + 0x10000 and `mark_base` + 0x20000 are marks too |
| `fakeip_pool` (list) | 198.19.0.0/16 | |
| `fakeip_prefix` | 21 | the size of one instance's pool |
| `max_connections` | 0 | open connections of one engineer; 0: from the router's table, [below](#limits-of-connections) |
| `max_connections_all` | 0 | the same for all engineers together, with what their instances open |
| `issuer`, `client_id` | empty | the OpenID Connect sign-in of the portal |
| `portal_host` | empty | the portal's name |

The portal's own section is [below](#portal).

- Instance 10 is the control instance; it serves nobody and is where an administrator makes
  choices that others follow. Engineer slot s uses instance 10 + s.
- 198.19.0.0/16 holds 32 pools of /21: control and 31 engineers. Instances 2 to 9 already own
  fixed /19 ranges of it. The range of each one that is configured is skipped. If too little is
  left, or the limit is raised, the check says so and asks for another range in `fakeip_pool`.
- The check reads interfaces, addresses, routes in every table, policy rules, open ports,
  firewall marks, `/etc/config/network` and every OpenClash instance. When one of these cannot
  be read, nobody is set up. A new engineer gets the lowest free slot; if that one clashes, they
  are refused and the slot is not skipped.
- The firewall adds the bit 0x10000 to an engineer's mark for connections, and 0x20000 to the control
  instance's. The check tries these marks too, and refuses a `mark_base` that has one of the bits.
- The ports of the portal are checked while it is turned on.
- What the feature itself has made is not a clash. It is known by a mark, never by its name
  ([ownership](#what-is-ours)); the portal's sockets are known by their user. Something of someone
  else that has one of the names or numbers is a clash, also for the slots still free.
- `port_base` cannot change while there is a control instance: the firewall closes its ports by it.
- A problem with `note` true is only a remark, as for a small table of connections. It stops nothing, and
  `ok` stays true.
- The portal finds the engineer networks by `cidr_base` and `max_engineers`. When one was changed so
  that an engineer's network is no longer where the portal looks, the check says so for each of them.
  Nobody is moved and others can still be added.
- An engineer has a permanent random id. Slot, instance, VLAN and network are replaceable and are
  stored with the person, so a changed setting moves nobody. Rules and sessions belong to the id.

## Network

- Each engineer network is an 802.1Q interface on the existing LAN bridge, IPv4 only. Router
  advertisements, DHCPv6 and IPv6 forwarding are off on it.
- Filtering is in a table of its own, `inet oc_office`. Traffic from an engineer interface is
  never forwarded, except to the office allow-list: single addresses with protocol and port, set
  by an administrator. The router itself and the engineer networks cannot be on that list.
  Internet traffic reaches the WAN only through the engineer's own core, Direct included, so a
  dead core means no internet. The bypass for Chinese addresses is off for these instances.
- A packet must come from the right interface and the right network.
- Port 53, TCP and UDP, goes to the engineer's own instance. Other DNS services are not involved.
  The portal's name resolves there to the router, outside fake-IP.
- Wi-Fi: one network name with a private password for each person, which leads to their VLAN. The
  router asks the Wi-Fi controller for it; a guided manual step is the fallback.
- An administrator can see a password once, and after that only replace it. A replaced password may
  be known to others, so the daemon repeats the change until the controller has it, and the new one
  can't be seen before. For someone suspended it waits until they are resumed.

### How a packet goes

All rules for engineer interfaces (`oceng1` and so on) are in `inet oc_office`, and who may pass is an
element in its sets. OpenClash instances from 10 up make no firewall rules of their own
(`external_firewall`, [multi-instance.md](multi-instance.md)).

- The table marks a packet that may go to the core with the engineer's mark, and one that may go to an
  office service, the portal or DHCP with one mark for all, `mark_base` + 0x20000. TCP and DNS are
  redirected to the core on the gateway address, other UDP goes to it by TPROXY.
- While no core listens, such as just after a crash, TCP and DNS are refused and other UDP is dropped and counted. No
  other service of the router gets them, also one that listens on every address. But a program on
  exactly the TCP or DNS port of a core that is down gets what is meant for that core. The preflight reports one that
  listens there before the engineer is added.
- Each interface has three policy rules: the engineer's mark leads to the core, the other mark to the
  router's own routes, and everything else is `prohibit`. So without the table there is no route either.
  Three more rules (404 to 406) do the same for packets to the engineer's network from elsewhere. A policy
  rule of someone else up to number 403 that matches every destination would decide before all of them:
  then the network is refused, or reported as broken. One for certain destinations only is left alone.
  A network that is not there yet, as after a boot, forwards nothing: its VLAN has no interface. The
  daemon makes the table first, then the policy rules, then the address.
- Packets to an engineer's address leave by an engineer's interface or not at all, whoever sends them: a core,
  an office service or the router. The table drops them while the interface is down or gone, as at a restart of the network,
  because the router's default route would take them to the WAN. The policy rules do not stop those.
- A drop in one table is final and an accept is not, so firewall4 has to agree as well. Three rules in its
  `input` and `forward` chains accept packets of an engineer interface with that second mark. They
  are files in `/usr/share/nftables.d/chain-pre/`, so each reload makes them again, and are put into the
  running firewall one by one: nothing is reloaded. They come when the first network is made and go
  with the last one, when the feature is turned off and when the package is removed. With
  `auto_includes` 0 in `/etc/config/firewall` they cannot work, and every network is refused.
- Only this table gives the second mark. It clears it on packets that come in from anywhere else, and
  the three rules also ask for an engineer interface. If something else on the router sets the same
  mark on an engineer's packet later, firewall4 accepts it and this table, which looks by itself
  again, still drops it. The preflight refuses a mark that is already used.
- The engineer's gateway address answers that engineer only. From the LAN, WAN, a VPN, containers and other
  engineers, packets to it are dropped.
- A core marks what it sends itself with the engineer's mark + 0x10000. With that mark it
  cannot reach private ranges or the router, and it can leave only [through a way out](#where-a-core-can-go).
  Loopback packets carry no mark, so the core's own rules have to
  refuse 127.0.0.0/8 too.
- The ports of the instances from 10 up are closed on every address of the router, IPv4 and IPv6, from
  everywhere, whatever address a core listens on. Only loopback reaches them, and what the table itself
  redirects to them.
- Connections of engineers are never offloaded, software or hardware, by fw4's `flow_offloading` or by a
  rule of anyone else. An offloaded connection skips every table, this one too. firewall4 has its
  `flow add` rule before everything a file can add, so no place for our rule would be early enough.
  Instead each such connection gets, before any forward chain, a connection helper that does nothing (the
  object `never-offload`); the kernel does not offload a connection with a helper. Other clients'
  connections are offloaded as before.
- A service that joins the allow-list can have connections that went to the core until then, without that helper.
  So it stays shut until the engineers' connections to it are ended, a few milliseconds. If that is
  cut off, it stays shut until the daemon has done it. Nobody else's connections are touched.
- When a UDP service leaves the allow-list, and with the first list after a start of the daemon (then for all UDP of engineers), the connections
  end once. The next packet of a device makes them again, by the rules that are in force then, so a call goes on:
  with a packet every 5 ms the longest pause measured was 0.01 s. A device that only listens hears nothing until it sends again.
- An answer is forwarded to a device only from a service that is on the list. So one that left it is not heard any more, even
  if it goes on sending.
- A gate that closes is different: nothing of it may come back, so the daemon looks until nothing is there. DNS to
  the portal and renewing an address are still allowed then, and are not waited for.
- `mark_base` cannot change while there are engineers: the table knows one base.
- DHCP is one small dnsmasq for each network, run by procd, next to the router's own. Both hold port 67;
  each answers on its own interfaces only. While an engineer has no instance to ask, it also answers the
  portal's name, for 5 seconds at a time, and refuses every other name. It gives out addresses also while
  the network is blocked, so that a device works at once when it is opened.
- Closing ends the engineer's open connections: their entries in the kernel's connection table are
  deleted, offloaded ones too. They do not come back when the network is opened again.

### Where a core can go

A rule with the target Direct makes the core itself connect, and an office host can have a public address,
perhaps behind the same gateway as the internet. So a core may go only where nothing but a default route leads:

1. Every destination that another route names is refused, in every route table, IPv4 and IPv6: the router's own
   networks, and those behind another router, whichever gateway or interface they use. A `throw` route leads
   nowhere and does not count.
2. What is left may leave only by a default route: to its gateway on its interface, or through its
   interface when it has no gateway, such as PPPoE or a VPN.

With several WANs, each default route counts, also those in tables of their own (mwan3). Two halves (0.0.0.0/1 and
128.0.0.0/1, as VPNs set them) count as a default route, and so do IPv6 routes of /3 or wider. Where the
gateway is itself a host in the LAN, packets through it may leave, and packets to it or its neighbours may
not. An internal network that this router has no route for, behind its default gateway, looks like the
internet: give the router a route to it.

What this refuses that somebody could miss, for engineers only, and for proxy servers as well as Direct:

- The provider's own segment: its gateway, and a DNS or proxy server there.
- A DNS server of the provider with a route of its own, which some providers and WAN set-ups add. The router
  itself can still ask it, so names work everywhere but in the cores that use it.
- A server that a VPN client made a host route for, such as the VPN's own endpoint.
- Everything in a list of networks that is kept as routes, such as the Chinese networks sent to a second WAN.
  Such lists as firewall sets or policy rules do no harm.
- Nearly everything, when a VPN takes all traffic by many routes smaller than halves. Then the cores cannot
  connect and nobody is let out some other way. Let such a VPN set a default route or its two halves, or keep
  its list as a firewall set.

Neither the check nor the log names the route that keeps a core from one of its servers. To see it, ask the router
about the server's address:

```sh
ip route show table all match 192.0.2.53
```

Any line but those that begin with `default`, `local default`, `throw`, `0.0.0.0/1` or `128.0.0.0/1` (IPv6: a
range of /3 or wider) is a route that keeps cores away. Use another DNS server for the cores, or remove the route if nothing needs it.

The daemon follows changes of the routes within about 0.2 seconds, and looks every minute besides. A connection that is open
is refused as well from then on. Routes within others are left out and neighbours put together. 10,000 routes took
about a second. With more than 65,536 left, or when the routes cannot be read, no core gets out, and
the log says why; the daemon tries again every second.

While the daemon is not running, a new gateway is not known: then the cores cannot connect until it is back. A new
route to an internal network behind a gateway that is known is not refused until then.

### Limits of connections

The router has one table for the connections of everybody (`nf_conntrack_max`), and a connection through a
core takes two or three entries. One device that opens hundreds a second fills the usual 65,536 in under a
minute, and then nobody gets a new one. So engineers have limits, in a table of their own
(`inet oc_office_limits`), worked out from the router's limit when networks are made:

| | of the router's table | 65,536 | 262,144 |
|---|---|---|---|
| all engineers, with what their cores open | half | 32,768 | 131,072 |
| one engineer, open TCP and UDP | 1/32 | 2,048 | 8,192 |
| what one engineer's core opens | 9/4 of that | 4,608 | 18,432 |
| new TCP connections of one engineer, for long | a quarter of the limit a minute | 8.5 a second | 34 a second |
| and at once | half of the limit, at most 1,024 | 1,024 | 1,024 |
| new TCP connections of all engineers through their cores, for long | | 57 a second | 229 a second |
| engineers who work at the same time, with 4 a second each | | 14 | 57 |

- Half stays free of engineers, whatever they do and however many there are. At most three quarters can be
  given to them by `max_connections_all`.
- Busy people need far less than 2,048: 600 entries each were measured with a page a second all the time.
- A core may open more than twice what its engineer may, because each UDP flow through a SOCKS5 server takes two
  connections. So three or four engineers who take all they can fill what may be open for engineers. Then new connections of other
  engineers are refused too; nobody else is affected.
- A closed TCP connection counts for two minutes. That is why the number for long is so much lower than the number at once.
- Above a limit new connections are refused (TCP reset, UDP dropped), and open ones stay. DNS and the portal
  have a small share of their own, so they work at the limit.
- The half for all is divided: open connections, TCP connections that are new or were just closed, and DNS
  and the portal. The kernel keeps a closed one for two minutes, and its own counter leaves those out. That
  is why short ones are counted apart.
- The daemon never changes `nf_conntrack_max`. The check has a note when the table is small for
  `max_engineers`, and says how many engineers it is good for and which size would do. It counts on 4 new TCP
  connections a second for each, averaged over two minutes, when all work at the same time.
- New connections, not open ones, decide how many engineers a table carries: 7/32 of the table is for TCP connections that are
  new or were just closed, each counts for 125 seconds, and one through a core counts twice. Above that rate new connections of
  all engineers fail in waves; the LAN is not affected. Measured for five minutes, with two cores and the limit of one engineer
  raised:

  | table | new a second | failed |
  |---|---|---|
  | 65,536 | 50 | 0 of 15,025 |
  | 65,536 | 60 | 4% |
  | 262,144 | 219 | 9 of 65,956 |
  | 262,144 | 228 | 239 of 68,954 |
  | 262,144 | 238 | 4% |
  | 262,144 | 298 | 20% |

  The 9 are not refused by a limit. When a device has the same source port open to another address, both are the same connection after the
  redirect to the core, and the second fails. OpenClash itself has that too.
- Open connections are counted by the kernel, so a count is right after a reload, a closed gate or a restart of the
  daemon. When the limits themselves change, or the table was deleted, the counters are made anew: the kernel
  keeps the old number in each. An open connection is then counted with its next packet and never
  refused. One that is open and silent is not counted until it sends something, and TCP connections that were closed in the last
  two minutes are not counted any more. A deleted engineer's counters go when the last connection has ended.
- After an engineer was at the limit, the kernel forgets ended connections eight at a time, so a few attempts can still be refused.
- Both tables are loaded in one step: there is no moment with the rules and without the limits.
- The kernel walks a whole list for each new connection, so the lists are cut into parts of about 512. An
  engineer is refused at about the limit, not exactly there: some new connections a little below it, and under
  heavy load up to 4% more were open.
- Measured on four virtual CPUs and a table of 262,144: about 1% while a device at its limit tries 700 new
  connections a second. With sixteen engineers who together tried 4,800 UDP flows a second and filled their half,
  115,000 entries were in the table and no connection from the LAN failed.

### What is ours

Nothing that the feature did not make is changed or deleted, whatever it is called. What it makes carries a
mark from the first moment: interfaces the link group 28515, routes and policy rules the protocol
204 and the exact form of one of ours (priority, mark and route table from `mark_base`, interface or engineer
network, and nothing else, such as a metric), firewall tables a comment (`made by openclash-office`), its files their first line, a directory it
made a file `.made-by-openclash-office`. DHCP servers are its own procd service. If something without the mark has
a name or number it needs, the network is refused with a message that says what it is, it stays as it
is, and the check reports it. Turning off and removing leave it alone too, and no set in a table of someone else
is read to end connections. A policy rule that only has the number 204 gets a note. When a route of someone
else comes before one of ours and the kernel cannot tell the two apart in a delete command, nothing is deleted
and the message names it.

No network is made while an interface of someone else has a name that begins with `oceng`, on whatever slot. If
one comes later it keeps working: the firewall knows engineer interfaces by their group, which the kernel
sets in the step that makes them.

### Asking often

The daemon asks about each network, the gate and the office list about once a minute. These questions wait for no
change of another engineer, and many at once share one look at the router, at most two seconds old. With 254
networks the longest took 73 ms, 67 ms during firewall reloads, and 537 ms with eight busy processes on four
CPUs. The same office list again changes nothing and ends no connection.

Good to know:

- A reload of firewall4 or of the network leaves connections through the proxy open. When the WAN
  goes down and comes up, open TCP connections freeze, as they do for every other client of the router:
  OpenWrt deletes their entries. New ones work at once.
- While the firewall is stopped, an engineer has no internet and no office, but can reach LuCI and ssh on
  their gateway address.
- `/etc/init.d/network restart` takes the LAN bridge down and the engineers' interfaces with it. The daemon
  makes them again; until then those networks do not exist.
- A wired device on the LAN can tag its frames with an engineer's VLAN and is then in that network. A
  switch port that should not must not carry those VLANs.
- The LAN bridge must not filter VLANs (`vlan_filtering`); the networks are refused if it does.

## Profiles, rules, follow

- A profile comes from a subscription link, one for each engineer. Only proxies, proxy groups and
  rules are taken from it. Listeners, controller, DNS, TUN, providers with local paths and
  scripts are replaced or refused. A failed refresh keeps the last working profile and warns.
- The real exit address is checked before a network is opened, after a reboot too. Two engineers
  online with the same exit address are reported to administrators (`same_exit`). That blocks
  nobody, and the portal doesn't show it.
- The core of everyone who is online is looked at every minute. One that has died, was started
  again by something else, or twice in a row does not answer is blocked and brought back.
- Everyone's network and gate are looked at every minute too, also of those who are stopped or
  suspended: a restart of the network, or somebody who flushes a firewall table, can change them.
  Each engineer is looked at separately, and one answer that is slow delays nobody else. The looks are
  spread over the minute by slot, and at most 16 are made at once; one that takes longer than a second
  does not count for that. Waiting for a place is not a missing answer.
  - More access than was decided is closed at once.
  - When something is missing, or there is less access, only this engineer's network is made again.
    Their core goes on running when it is still the one that was checked. A repair that fails is tried
    again every minute, and the network stays closed until then.
  - A look that gets no answer is repeated after five to ten seconds. After three in a row without one,
    an open network is closed: nobody knows then what it allows. It opens again once it can be read. For
    somebody who is stopped or suspended the page shows a warning.
  - The page shows it while it lasts, and the 90-day log has what was done.
- The allow-list is set again every minute, in case something outside has changed it. One failure
  changes nothing. After three in a row nobody knows which list is in force: from then on no network opens,
  and the daemon tries to empty the list. Networks that are open stay so for the ten seconds this
  may take. If it fails or gives no answer, everyone is blocked until one of the two lists is set.
- When something outside has changed a network, the allow-list may have changed with it. So nothing opens,
  not that network nor any other, before the list was set again after that. Any network that was not
  there counts as such a change, also a new engineer's.
- An online engineer for whom something failed is blocked, the page says why, and the daemon tries
  to bring them back every minute until it works. A failed reload alone is not such a case.
- The office allow-list: when the daemon starts, or after a change that failed, it sets the stored
  list. If that fails it sets an empty one. Then nobody reaches the office, everyone keeps their
  internet, and it tries the stored list again every minute (`in_force` is false meanwhile).
  - This is safe: a list counts as set only when it was read back, an empty one allows less than any
    other, and setting a list is one step. So the router has the empty or the stored list, and never
    one that was withdrawn.
  - If not even an empty list can be set, nobody knows which one is in force, and everyone is
    blocked. No network is opened before one of the two is known to be there.
  - While a change is under way, networks that are open stay open: an administrator has set both
    lists. That change has two minutes.
- Company rules come first, then personal rules, then the profile's. In a list the first match
  wins, in the order shown.
- Rule types are `domain`, `domain_suffix` (the name and everything below it) and `ip_cidr`
  (IPv4). Targets are `proxy` (one main group of the profile) and `direct`. A personal range is
  /24 or smaller and may not cover private, router or engineer networks. A range matches
  addresses, not names that resolve into it.
- A domain can resolve to a private address, which would let a rule lead an engineer through
  their own core to the office network or the router. So destinations in private, router, engineer
  and fake-IP ranges are rejected ahead of every rule, by resolved address, and the feature's
  firewall table keeps the cores' own traffic away from them too. The allow-list is the only way.
- A core can accept a broken rule list and drop its rules. So every apply validates, writes,
  applies, reads the rules back and compares, then checks DNS and traffic. A failure restores the
  last working version and says so. If that fails too, the network is blocked. Company rules are
  for everyone or nobody: one failure restores them for all.
- Personal rules take effect at once and keep their last 20 versions for undo.
- Follow copies the control instance's choices by group and node name. Where a name is missing
  the last choice stays and `follow_missing` names the group. Turning follow on catches up at
  once, and so does a restart or reload.
- A reload leaves the network open. The new profile is fetched and tested beside the running one,
  then loaded into the running core together with the rules, in one step. Then the daemon checks the
  core, the rules, DNS and the exit address. Only a profile that passes replaces the last working
  one. Otherwise that one is loaded again, and the operation fails with the reason.
  - Open connections stay. New ones can fail for a moment while the core applies a profile (0.16
    seconds at most in a test with 3,000 rules, not on a router).
  - While the new profile is checked, it already carries the engineer's traffic.
  - The network closes only when the core has to restart, stops answering or is replaced, or when
    the last working profile can't be restored. The result says so.
  - A stop, suspend or delete during a reload blocks at once.
  - A daemon that was killed in a reload loads the last working profile, then repeats the reload.
- A new subscription link goes the same way as a reload, with the new link. It replaces the stored one
  only when its profile has passed every check; otherwise the link and the profile stay as they
  were. For someone stopped or suspended the core runs behind the closed network for the checks, and
  is stopped again. For someone whose set-up failed, the set-up is repeated with the new link.
- The control instance has a subscription link of its own, with the same checks. It serves nobody, so
  it may restart for them. The daemon starts it after a boot and when it has died. While it is down,
  followers keep their choices. A change of its profile changes nobody's choices by itself: they are
  copied at the next choice, start or reload.
- Reload All does the same for everyone online and reports each result. Two profiles at a time are
  fetched or loaded. One that hangs gives up its place after 15 seconds.

## Identity

- An administrator enters a work email. At the first sign-in a verified email that matches binds
  the profile to the issuer and subject of the token. From then on only these count.
- The portal passes the ID token to `oc-officed`, which checks signature, algorithm (RS256 or
  ES256), issuer, audience, expiry and nonce, and accepts each token once, also across
  restarts and when the router starts with its clock behind. It accepts 20 sign-ins of one account
  within about an hour and remembers 5,120 in all (about 400 KB). It answers with a
  random session handle. Each later call carries the handle, and the daemon finds the engineer
  from it. The portal never names an engineer, so a portal that was taken over cannot pick
  another person.
- A session lasts 8 hours at most and ends at once on suspend and delete. It is kept in memory: a
  restart of the daemon signs everyone out. When the sign-in service is down, nobody new can sign
  in, and the networks keep working.

## Portal

The section `portal` of `/etc/config/oc-office` turns it on:

| option | default | |
|---|---|---|
| `enabled` | 0 | the portal runs when this and `office.enabled` are 1 |
| `certificate`, `key` | empty | PEM files, in a directory with nothing else in it |
| `port`, `http_port` | 19443, 19080 | its ports on the router's address in each engineer network |
| `dns_port` | 19053 | the same for DNS |
| `listen`, `listen_http` (lists) | empty | more addresses with a port, such as 192.0.2.1:8443; the check covers them too |

- **Address.** It is at `https://<portal_host>`. It listens on the router's address of every slot,
  taken or not, from its start, so a new engineer needs no restart. It never listens on all
  addresses. LuCI has 443 and 80 on every address, and then nobody else can have them on one; so
  the engineer networks lead these two to the portal's own ports. Plain HTTP only redirects. An
  engineer set up before a change of `cidr_base` keeps the old network: add its address to `listen`.
- **Certificate.** The group `ocportal` must be able to read the key (`chgrp ocportal`, `chmod
  640`). Put real files there, not links that lead out of the directory. A replaced pair is used
  within seconds; while the new one cannot be used, the old one stays.
- **Keycloak.** A public client with the standard flow only, PKCE `S256` required, and the one
  redirect address `https://<portal_host>/callback`. There is no client secret.
- **Sign-in.** Authorization code with PKCE, state and nonce. The portal hands the ID token to the
  daemon and forgets it; it reads no access or refresh token. The browser gets the daemon's session
  handle in a cookie that is `HttpOnly`, `Secure`, `SameSite=Lax` and bound to this one name.
  Signing out ends the session in the daemon, not the one in Keycloak.
- **A disabled Keycloak account** can go on using the portal until its session ends, at most 8 hours
  after the sign-in, because the daemon does not ask Keycloak again. Their network is not affected
  at all. To cut someone off at once, suspend them.
- **What it can reach.** It starts as root, opens its ports, and becomes the user `ocportal` for
  good, without any capability. Its view of the disk holds only the sockets' directory, the
  directories of the certificate and the key, the list of certificate authorities, `hosts` and
  `resolv.conf`, all read-only. So it cannot read the configuration or the API secret of any core.
- **Limits.** 256 KB for a form, 30 sign-in steps a minute, 8 requests and 2 changes at once and 32
  connections for each engineer network, 256 connections in all. A change keeps its place until the
  daemon has answered, even when the browser has gone. A request has 340 seconds, and sending its
  page 20 more.
- **Links from other pages** lead to `https://<portal_host>/`. `/signin` opens only from the portal's
  own pages or when typed; from elsewhere it leads to the first page and does not count as a step.
- **Two windows.** A change made elsewhere is shown next to the person's own, and nothing is
  replaced until they apply one of the two. The same happens with a page from an earlier
  sign-in, which may have been another person's.

## Pages in LuCI

Services > Office Network: Engineers, Control, Company rules, Reload.

- **The entry appears without a restart.** LuCI rebuilds its menu when a file in
  `/usr/share/luci/menu.d` comes or goes. The rights of an account are read at its login, so whoever is
  signed in during the install stays signed in and sees the entry after the next login. `uhttpd`
  and `rpcd` keep running. Removing the package removes the entry the same way.
- **Who may use them.** The package has an access right of its own, `openclash-office`. `root` and every
  account with all rights have it. In `/etc/config/rpcd` an account can get it as `read`, which shows
  everything but the secrets, or as `write`. Someone with `write` has what the admin socket gives.
  LuCI itself needs `unauthenticated` and `luci-base` as `read` too, or it says "Session expired" on every
  page.
- **How they reach the daemon.** Every request is a POST to one address with LuCI's request token, so
  another site can neither read nor change anything. `/usr/lib/lua/luci/openclash_office.lua` checks
  the right, looks the call up in a fixed list, checks the form of the id, and passes the JSON between
  the browser and `admin.sock`. It puts no value from a request into a command. The daemon's
  90-day log gets the name of the LuCI account.
- **Secrets.** A Wi-Fi password is fetched by a click, once, and is in the page until Hide or until the
  page is left. A subscription link goes in and never comes out; leaving the page empties its field. Neither is in an address, a log
  or the browser's storage. LuCI has plain HTTP by default, which anyone on the same network can
  read: use it over HTTPS.
- **While `enabled` is 0** the pages say what turning it on does, show the check of the router, and
  have a button for it. Nothing else can be done there.
- **Operations** belong to the daemon. They go on when the page is closed, and the page shows them
  again later.
- **Off only when it is done.** An engineer's state says what is wanted. Until the operation behind it is `done`, the
  pages call a stop, suspension or deletion unfinished and show the daemon's message, which says what
  may still work. An operation the daemon no longer has is "Unknown", and a part of somebody who is gone
  is "Deleted", never "Done".

## Socket API

JSON over HTTP. An error is `{"error":{"code","message","field?"}}`. A long operation answers 202
with `{"op":"<id>"}`.

### admin.sock

| | |
|---|---|
| `GET /v1/engineers`, `GET /v1/engineers/{id}` | |
| `POST /v1/engineers` | `{name,email,subscription,follow}`; answers `{op,id}` |
| `POST /v1/engineers/{id}/{stop,start,suspend,resume,reload,retry}` | |
| `PUT /v1/engineers/{id}/follow` | `{follow}` |
| `PUT /v1/engineers/{id}/subscription` | `{subscription}`; stored once it has passed the checks |
| `POST /v1/engineers/{id}/wifi-password/show` | answers `{password}`, once for each password |
| `POST /v1/engineers/{id}/wifi-password/replace` | makes a new one |
| `GET /v1/engineers/{id}/delete-preview` | what goes and what stays |
| `DELETE /v1/engineers/{id}` | `{confirm_name}` |
| `GET /v1/control` | `{state,exit_ip,fault}`; the state is `not_set_up`, `online` or `unhealthy` |
| `PUT /v1/control/profile` | `{subscription}`; sets the control instance up, or changes its link |
| `GET /v1/control/selections` | `{groups:[{name,now,options}]}` |
| `PUT /v1/control/selections` | `{group,node}` |
| `GET`, `PUT /v1/company-rules` | `{rev,rules:[{type,value,target}]}` |
| `POST /v1/reload-all` | |
| `GET`, `PUT /v1/office-access` | `{rev,rules:[{address,protocol,port}]}`; `GET` adds `in_force` |
| `GET /v1/preflight` | `{ok,problems:[{code,field?,slot?,message}]}` |
| `GET /v1/ops` | `{ops:[...]}`: what runs, and of each kind that concerns everyone the last that ended |
| `GET /v1/ops/{id}` | `{state,steps:[{name,state,message?}]}`, kept for a day |
| `GET /v1/log` | `{entries:[{time,who,who_id,by,action,result}]}` |

A caller may name the administrator for the log in the header `X-Office-Actor`. The subscription
link is never returned. The Wi-Fi password is returned by `show` only; an engineer's
`wifi_password` says `pending` (the controller does not have it yet), `ready` or `shown`. Each
`show` is in the 90-day log, without the password.

`devices` of an engineer is the number of connected devices. It is absent when that is not known.

`retry` after a failed change of the link tries the new link again. Only a change of follow or of the
Wi-Fi password in between leaves that possible.

Engineer states: `setup_incomplete`, `online`, `stopped`, `suspended`, `deleting`, `unhealthy`.
Operation states: `running`, `done`, `failed`, `blocked` (failed, and the person stays cut off
until a retry succeeds).

Codes: `bad_request`, `not_found`, `wrong_state`, `busy`, `stale_rev`, `invalid_rule`,
`target_not_allowed`, `email_in_use`, `confirm_mismatch`, `password_pending`, `already_shown`, `unfinished`, `nothing_to_retry`, `instance_down`,
`no_free_slot`, `clash`, `capacity`, `config`, `live_read_failed`, `not_ready`, `restarting`,
`too_many_sign_ins`, `forbidden`, `internal`.

### portal.sock

Every call but the first carries `Authorization: Bearer <session>`.

| | |
|---|---|
| `POST /v1/session` | `{id_token,nonce}`; answers `{session,expires}` |
| `DELETE /v1/session` | |
| `GET /v1/me` | `{name,exit_ip,state,rules_rev}` |
| `GET /v1/me/rules` | `{company,personal,rev,history:[{rev,time,rules}]}` |
| `PUT /v1/me/rules` | `{rev,rules}` |
| `POST /v1/me/rules/undo` | `{rev}` |
| `GET /v1/me/check?host=` | `{target,layer,rule?}`; the layer is `company`, `personal` or `profile` |

Codes: `invalid_token`, `sign_in_unavailable`, `no_profile`, `suspended`, `session_expired`,
`stale_rev`, `invalid_rule`, `target_not_allowed`, `apply_failed_restored`, `instance_down`,
`nothing_to_undo`, `busy`, `bad_request`, `not_found`, `live_read_failed`, `not_ready`, `internal`.

## Stop, suspend, delete

- The firewall gives each engineer network one of three kinds of access: open, portal only, or
  blocked. Stopped, starting and every fault are portal only. Suspended, being deleted and not set
  up yet are blocked. Going down never waits, and only what was decided last can go up.
- Stop: no internet; the Wi-Fi password stays; the portal shows and changes nothing. Keycloak
  cannot be reached either, so this is for those who are signed in already.
- Suspend: no internet, Wi-Fi password off, portal blocked, data kept.
- Delete: block traffic and close connections, end sessions, delete the Wi-Fi password, erase
  files, release the slot. Where nothing was made yet, nothing of the router is touched. A failed step leaves the person blocked and the slot reserved until a
  retry succeeds. The sign-in account and shared settings are never deleted.
- When blocking the traffic fails, the core is still stopped and, for suspend and delete, the
  Wi-Fi password still turned off. The block is repeated every second until it works.
- These three do not wait for whatever is running for the person, work in the background included:
  they cancel it. The traffic is blocked at once, even when that work does not stop, and nothing
  that was begun before can open it again.
- What stays after a deletion is a log for 90 days: who, by whom, when, the action and its result.
  No link, password, rule or profile.

## Turning it on and removing it

`oc-office preflight --offline` lists what stands in the way before anything is turned on. It needs no
daemon and changes nothing. `oc-office preflight` asks the daemon the same, which runs when
`oc-office.office.enabled` is 1 and changes nothing by itself. Removing the package first takes
down every engineer's network, instance and Wi-Fi password, then erases the state. If that fails
the package stays, so that no network is left without the program that knows it. An upgrade keeps
the state.
