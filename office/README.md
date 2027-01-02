# openclash-office

The optional package that gives each engineer a network and an OpenClash instance of their own.
What it does and why: [docs/office-network.md](../docs/office-network.md). This page is for
people who change it.

| | |
|---|---|
| `cmd/oc-officed` | the root daemon, only writer of `/etc/oc-office` |
| `cmd/oc-office` | the administrator's command, over `admin.sock` |
| `cmd/oc-portal` | the portal: opens its ports as root, shuts itself in, and serves as user `ocportal` |
| `cmd/oc-officed-fake` | the daemon on a pretend router; not in the package |
| `internal/engine` | what may happen to an engineer, and the journal that carries it out |
| `internal/backend` | the interfaces to the router and the Wi-Fi controller; `fake` is the pretend router |
| `internal/numbering`, `live` | the numbers of a slot, and what on the router clashes with them |
| `internal/api` | the two sockets |
| `internal/portal` | the portal's pages, sign-in and limits |
| `luci` | the administrator's pages in LuCI, and `api.lua`, their way to `admin.sock` |
| `internal/idtoken`, `rules`, `store`, `officelog`, `secret` | sign-in tokens, rule checks, state files, the 90-day log, keeping secrets out of text |

## Adding a part

`backend.Set` has seven parts: `Instances`, `Gate`, `Network`, `WiFi`, `Profiles`, `Rules`, `Follow`. The
shipped daemon has none yet, so it answers, checks the numbers and refuses to set anyone up
(`not_ready`). To add one:

1. Implement its interface. The rules every part follows are at the top of
   `internal/backend/backend.go`: every call can be repeated, success means the result was read
   back, `ctx` is obeyed, and no error holds a secret.
2. Set it in `cmd/oc-officed/main.go`.
3. When the part needs another step, add its name to `kinds` in `internal/engine/engine.go` and
   its call to `step` in `worker.go`. `TestKillAtEveryStep` then kills the daemon around it too.

The fake follows the same rules and refuses what a router would not survive, such as two
engineers on one VLAN. Keep it in step with the interface.

## How the engine works

- **The gate** (`gate.go`) is one switch for each engineer: open, portal only or blocked. Each decision
  raises its epoch. Opening needs the current epoch, which the router's part asks for inside its
  own lock, so late work cannot open what was closed after it began. A close that fails is
  repeated until it works or something newer is decided. It depends on nothing else, so keep
  `backend.Gate` that small.
- **The worker** (`worker.go`) is one goroutine for each engineer, and the only one that touches
  their instance, network, Wi-Fi password and rules. It compares the stored state with what is
  there and takes one step at a time. A request writes what is wanted, closes the gate where it
  must, cancels the current step and wakes the worker. A restart, a failure and a check all
  mean: look again. Do not add a second path.
- **A reload** keeps the gate open: prepare, load, check, keep, or else `back` to the working
  profile. The core is watched during each step (`attended`), and only what `back` can't put right
  closes the gate. A core refuses connections for a moment after a load, so the checks that follow
  ask again for up to 10 seconds (`patient`).
- **The control instance** (`control.go`) has one goroutine, which changes its profile and keeps it
  running. Whoever else changes something there takes the same turn (`holdControl`).
- **A new subscription link** is in the operation (`Op.Link`) until its profile was kept, and only
  then in the engineer's record. `Secrets` covers both, for the logs.
- **Work for everyone** (`shared.go`) gives each worker a job and waits for the results.
- No lock is held during a call to the router, and every call has a time limit.
- There is one call of a method for an instance at a time. While one hangs, the daemon starts no
  other and the answer counts as unknown, so calls cannot pile up (`look` in `engine.go`, and the
  gate). `Gate.Set` counts for each access on its own, so a suspend never waits for the hung call
  of a stop. Every part must honour cancellation (`backend.go`).

## The portal

`internal/portal` keeps nothing. The cookie holds the daemon's session handle, and unfinished work
is in the form of the page, so every button answers with the whole page. It needs no JavaScript and
its policy allows none. Rules when you change it:

- The daemon decides. What the portal checks itself (`checkRule`) is only for a quicker answer.
- "Applied" appears only for the version that the daemon says is in use.
- An answer to a form always contains what was typed, whatever went wrong.
- Text from people goes through `html/template`, and no part of it becomes `template.HTML`.

`bash tests/portal/run.sh bin` starts it with a real Keycloak and the daemon on a pretend router;
`TestKeycloak` signs in through them.

## The LuCI pages

- `luci/api.lua` decides nothing. A new route of the daemon needs one line in its list; `luci_test.go` compares
  the list with the daemon's routes, and the pages' calls with the list.
- **Text.** LuCI's `E()`, `dom.content()` and `ui.showModal()` take a plain string as HTML. Names, rules, nodes and
  messages come from people and profiles, so the pages build everything with `h()` of `common.js`,
  which makes text of every string.
- **State** comes from the daemon. The pages count and translate what it reports. The one thing they
  work out is "Never used" in the list of company rules that is being edited.
- **Order.** Answers can come late, or after a newer click, and two administrators may work at once. `latest()`,
  `alive()` and `watch()` of `common.js` are for that. `luci/testdata/pages.test.mjs` runs the pages in Node against a
  daemon in memory, with answers in the wrong order. `go test ./luci` starts it, and skips it outside CI when there is
  no Node.
- `tests/vm/luci.sh` uses `api.lua` on the VM with three accounts. Looking at the pages is done by hand: install the
  package on a test VM, put `oc-officed-fake` in place of `/usr/sbin/oc-officed`, and turn it on.

## Trying the API

```
go build -o bin/ ./cmd/...
printf "config office 'office'\n\toption enabled '1'\n" > /tmp/oc-office
OC_FAKE_WORLD=/tmp/world.json bin/oc-officed-fake -config /tmp/oc-office -state /tmp/office -run /tmp/office-run &
echo https://sub.example.net/feed | bin/oc-office -run /tmp/office-run -wait add Alex alex@example.com
```

Put `{"Gate.Close": "message"}` under `fail` in the world file to make that call fail.

## Tests

```
go test -race ./...                                       # includes a SIGKILL at every step
OC_STORM_SEEDS=2000 go test -run '^TestStorm$' ./internal/engine
bash ci/build-package.sh out                              # the package, with the OpenWrt SDK
CGO_ENABLED=0 go build -o bin/ ./cmd/oc-officed-fake ./tests/vm/netctl
bash tests/vm/run.sh out/openclash-office_*.ipk bin/oc-officed-fake bin/netctl
bash tests/vm/network.sh <luci-app-openclash.ipk> bin/netctl        # the engineers' networks
```

`TestStorm` runs random requests for several engineers on a fake clock, while calls fail, hang,
ignore their cancellation or finish late, cores die or refuse connections after a load, profiles turn
out bad or need a restart, the disk fills up, and the daemon is killed and started
again. It checks all the time that nobody passes who must not, and at the end that everyone is as
wanted. Run it with many seeds after every change of the engine. A failure prints its seed:
`OC_STORM_SEEDS=7-7` runs only that one, `OC_STORM_TRACE=1` shows every event, and `-count=20`
helps when it depends on the scheduler.

`tests/vm/run.sh` installs the package on an OpenWrt VM and compares the whole router before, during
and after (`tests/vm/inside.sh`). It needs Docker and `/dev/kvm`. It uses the harness of
`luci-app-openclash/tests/vm` with a state directory and container names of its own, so both can
run on one host.

`tests/vm/network.sh` tests the real network part (`internal/backend/router`) with two engineers'
devices on tagged interfaces, which stand in for the access point, and real cores. Each scenario of
`tests/vm/network/` has its own VM. Whether something left directly is read from a capture of the WAN
port outside the router, not from what the client sees.

| scenario | |
|---|---|
| reloads | fw4 reload and restart, network reload, WAN reconnect, under traffic |
| core | no core yet, and nothing else of the router gets its packets; a core that dies |
| dnsmasq | the router's own dnsmasq keeps its process and configuration, whatever an instance does |
| isolation | other engineers, the office LAN and the router; TCP, UDP, ICMP, IPv6, forged packets; the table or all of fw4 missing |
| beside-instance-1 | instance 1 stopped, as a catch-all and as the router's own proxy; strict source checks |
| reboot | from the first packet after a reboot, without a daemon |
| gateway-address | an engineer's gateway address from the LAN, WAN, VPN, a container network and another engineer; what a core may reach |
| gone | the interfaces go down or away during open connections, the policy rules too: no answer to an engineer leaves by the WAN, and the connections go on afterwards |
| gate | closing ends open connections of that engineer only, offloaded ones too; a command that hangs; no table |
| router | existing clients and services, refusals, DHCP, portal, removal |
| limits-long | not in the list that runs by itself: the new TCP connections a second that a table carries for five minutes (`RATE`, `TABLE`) |
| steady | UDP without a pause, as in calls, while the office list changes, the daemon starts again, and gates close: each is carried out, others notice at most a short pause, nothing gets through. With the real engine |
| limits-large | as limits, on a table of 262,144 with sixteen engineers: the numbers each gets, and half stays free |
| limits | one device and then ten with as many connections as they can, TCP and UDP; the LAN and other engineers meanwhile |
| offload | fw4's software offloading, a flow rule of someone else, a connection that becomes an office connection |
| ways | the cores' ports from the LAN, a VPN and over IPv6; where a core can go, with several WANs, a VPN, a gateway in the LAN, internal networks behind the same gateway, and 10,000 routes |
| owners | things of someone else with our names; every missing part is noticed; questions while a command hangs |

The office check of `luci-app-openclash/tests/vm/office` has the operations `engineer-network` and
`engineer-network-stays`, which use `netctl` too.
