# Office network

`openclash-office` is an optional package. It gives each engineer a network of their own, with
their own OpenClash instance, subscription and exit address; a page in LuCI to add and remove
people; and a portal where they edit their personal rules.

This document is the agreed design. The source is in [`office/`](../office/README.md). Built so
far: the daemon, its state and journal, the numbering checks, both sockets, the command line and the
portal.
The parts that change a router (instances, networks, Wi-Fi passwords, profile import, rules,
selection follow) and the LuCI pages come later. Until they are there the daemon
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
| `mark_base` | 0x4000 | one mark and route table for each instance from 10 up |
| `fakeip_pool` (list) | 198.19.0.0/16 | |
| `fakeip_prefix` | 21 | the size of one instance's pool |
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
- What the feature itself has made is not a clash: its firewall table, rules with a comment that
  starts with `oc-office`, policy rules for its interfaces, and the portal's sockets, which are
  known by their user.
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
  router gives it to the Wi-Fi controller, or shows an administrator what to enter there
  ([Wi-Fi passwords by hand](#wi-fi-passwords-by-hand)). An engineer with wired or tagged devices
  only needs none.
- An administrator can see a password once, and after that only replace it. A replaced password may
  be known to others, so the daemon repeats the change until the controller has it, and the new one
  can't be seen before. For someone suspended it waits until they are resumed.

## Profiles, rules, follow

- A profile comes from a subscription link, one for each engineer. Only proxies, proxy groups and
  rules are taken from it. Listeners, controller, DNS, TUN, providers with local paths and
  scripts are replaced or refused. A failed refresh keeps the last working profile and warns.
- The real exit address is checked before a network is opened, after a reboot too. Two engineers
  online with the same exit address are reported to administrators (`same_exit`). That blocks
  nobody, and the portal doesn't show it.
- The core of everyone who is online is looked at every minute. One that has died, was started
  again by something else, or twice in a row does not answer is blocked and brought back.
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
    lists. Each try has two minutes.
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

## Socket API

JSON over HTTP. An error is `{"error":{"code","message","field?"}}`. A long operation answers 202
with `{"op":"<id>"}`.

### admin.sock

| | |
|---|---|
| `GET /v1/engineers`, `GET /v1/engineers/{id}` | |
| `POST /v1/engineers` | `{name,email,subscription,follow,wifi?}`; answers `{op,id}`. `wifi` is true when absent; false is for wired or tagged devices only |
| `POST /v1/engineers/{id}/{stop,start,suspend,resume,reload,retry}` | |
| `PUT /v1/engineers/{id}/follow` | `{follow}` |
| `PUT /v1/engineers/{id}/subscription` | `{subscription}`; stored once it has passed the checks |
| `POST /v1/engineers/{id}/wifi-password/show` | answers `{password}`, once for each password; by hand `{password,step}`, as long as it has to be entered |
| `POST /v1/engineers/{id}/wifi-password/replace` | makes a new one; who had none gets one |
| `POST /v1/engineers/{id}/wifi-step/confirm` | `{step}`: a person has done the step with this `id` in Omada. Answers `{op}` when an operation waited for it |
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
`wifi_password` says `pending` (the controller does not have it yet), `ready`, `shown` or `none`. Each
`show` is in the 90-day log, without the password.

`wifi_step` of an engineer is what a person has to do in Omada, and absent when there is nothing:
`{id,do,wifi_name,vlan,entry,until,todo,confirm}`. `do` is `add`, `replace` or `remove`, `until` says
what is so as long as it is not confirmed, `todo` is the list of steps and `confirm` the text of the
button. The state of an operation, and of a step in it, can be `waiting`: the router's part is done and
a person has to do theirs.

`may_still_work` of an engineer lists what they should not be able to use any more and perhaps can:
`network`, `wifi_password`, both or nothing. An empty list says that the router, or for a password by
hand a person, has confirmed that nothing works. It is there for everyone stopped, suspended, being
deleted or not set up yet, and for who is online with a fault; it changes when a later try succeeds. It is absent
while it is not known, which is right after the daemon has started. When stopped, the Wi-Fi password
is meant to work and is not listed.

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
- Suspend: no internet, Wi-Fi password off, portal blocked, data kept. By hand, the password works
  until a person has removed it; internet and portal do not wait for that.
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

## Wi-Fi passwords by hand

`wifi_passwords` is `manual` (the default) or `automatic`, and `wifi_name` is the network name the
passwords are for. By hand, the router never talks to the Wi-Fi controller. It says what to do in
Omada and waits until an administrator confirms it. The list of engineers and the page of the engineer
show the step, and so does `oc-office show <id>`; `oc-office wifi-done <id> <step>` confirms it.

| | The router does at once | A person does in Omada | Until that is confirmed |
|---|---|---|---|
| Setup | everything, and opens the network | adds the entry | the password counts as not there |
| Suspend | blocks internet and portal | deletes the entry | the password still works on the Wi-Fi |
| Resume | opens the network | adds the entry again, with the same password | the password counts as not there |
| Replace | makes a new password | changes the entry | the old password still works |
| Delete | blocks, erases everything | deletes the entry | the password still works, and the slot and its VLAN are not given out again |

- **The network opens before the password is confirmed.** Without the password nobody can get into that
  VLAN over Wi-Fi, so waiting would protect nothing. It lets wired and tagged devices start, and the
  exit address and the rules are checked before anybody touches Omada.
- **A step that waits is not running and not failed.** It holds nothing, survives a restart, and only
  its own engineer waits for it. They can still be stopped, suspended or deleted, and everyone else
  goes on.
- **What nobody has seen is not in Omada.** The daemon shows the password only for the step that needs
  it, and remembers that it did. Before that, a suspend or a deletion has nothing to wait for, and the
  step cannot be confirmed. Afterwards the password counts as being there until somebody confirms that
  it was removed.
- **A confirmation is for one step.** When the password was replaced or the engineer suspended since the
  page was opened, it is refused.
- Every showing and every confirmation is in the 90-day log, without the password.

The entry is called `oc-<vlan>-<six characters>`. It is the same in both ways, and a later engineer
with the same VLAN has another.

**Changing the setting** takes effect when the service restarts.

- From automatic to by hand always works, also when the controller does not answer. A password the
  controller had stays as it is. Where a change was not finished, and for everyone suspended, there is
  a step.
- From by hand to automatic an engineer changes only when Omada surely has nothing of theirs: nobody
  has seen the password, or its removal was confirmed. An entry that a person made could have another
  name, and then the router could neither change nor remove it. Everyone else stays by hand. To
  change them, suspend them, remove the entry, confirm, and resume.
- A version that cannot reach the controller refuses `automatic`: preflight says so, passwords go on by
  hand, and nobody is added until the setting is changed.

**In Omada**, the steps use the words of its documentation for PPSK without RADIUS: "How to
Configure PPSK Without RADIUS Using PPSK Profile on Omada Controller v6.1" and the release notes of
6.4.0.53. Set up once: a PPSK profile (Network Config > Profile > PPSK) and the network name (Network
Config > Network Settings > WLAN) with the security PPSK without RADIUS and that profile. It works on
2.4 and 5 GHz, not on 6 GHz. An entry has a name, a passphrase and a VLAN Assignment. The documentation
has no way to turn one off, so a suspend deletes it.

Not checked on a real controller:

- the exact words of 6.4 for editing an entry and saving the profile, for which only the guide of 6.1
  was found;
- whether a device that is connected stays so after its entry was changed or deleted. The steps
  therefore say to disconnect the devices on that VLAN under Clients;
- whether a PPSK profile may be empty, which it is before the first engineer and after the last.

## Turning it on and removing it

`oc-office preflight --offline` lists what stands in the way before anything is turned on. It needs no
daemon and changes nothing. `oc-office preflight` asks the daemon the same, which runs when
`oc-office.office.enabled` is 1 and changes nothing by itself. Removing the package first takes
down every engineer's network, instance and Wi-Fi password, then erases the state. If that fails
the package stays, so that no network is left without the program that knows it. It also stays while a
password that was entered by hand may still work: after another installation its VLAN could belong to
somebody else. The router is taken down by then, and the message names the entries. Remove them in
Omada, start the office network, confirm each, and remove the package again. An upgrade keeps
the state.
