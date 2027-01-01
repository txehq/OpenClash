# openclash-office

The optional package that gives each engineer a network and an OpenClash instance of their own.
What it does and why: [docs/office-network.md](../docs/office-network.md). This page is for
people who change it.

| | |
|---|---|
| `cmd/oc-officed` | the root daemon, only writer of `/etc/oc-office` |
| `cmd/oc-office` | the administrator's command, over `admin.sock` |
| `cmd/oc-portal` | a stub of the portal: it checks, as user `ocportal`, what it can reach, and listens nowhere |
| `cmd/oc-officed-fake` | the daemon on a pretend router; not in the package |
| `internal/engine` | what may happen to an engineer, and the journal that carries it out |
| `internal/backend` | the interfaces to the router and the Wi-Fi controller; `fake` is the pretend router |
| `internal/numbering`, `live` | the numbers of a slot, and what on the router clashes with them |
| `internal/api` | the two sockets |
| `internal/idtoken`, `rules`, `store`, `officelog`, `secret` | sign-in tokens, rule checks, state files, the 90-day log, keeping secrets out of text |

## Adding a part

`backend.Set` has six parts: `Instances`, `Network`, `WiFi`, `Profiles`, `Rules`, `Follow`. The
shipped daemon has none yet, so it answers, checks the numbers and refuses to set anyone up
(`not_ready`). To add one:

1. Implement its interface. The rules every part follows are at the top of
   `internal/backend/backend.go`: every call can be repeated, success means the result was read
   back, `ctx` is obeyed, and no error holds a secret.
2. Set it in `cmd/oc-officed/main.go`.
3. When the part needs another step, add its name to `kinds` in `internal/engine/engine.go` and
   its call to `step`. `TestKillAtEveryStep` then kills the daemon around it too.

The fake follows the same rules and refuses what a router would not survive, such as two
engineers on one VLAN. Keep it in step with the interface.

## Trying the API

```
go build -o bin/ ./cmd/...
printf "config office 'office'\n\toption enabled '1'\n" > /tmp/oc-office
OC_FAKE_WORLD=/tmp/world.json bin/oc-officed-fake -config /tmp/oc-office -state /tmp/office -run /tmp/office-run &
echo https://sub.example.net/feed | bin/oc-office -run /tmp/office-run -wait add Alex alex@example.com
```

Put `{"Network.Block": "message"}` under `fail` in the world file to make that call fail.

## Tests

```
go test -race ./...                                       # includes a SIGKILL at every step
bash ci/build-package.sh out                              # the package, with the OpenWrt SDK
bash tests/vm/run.sh out/openclash-office_*.ipk bin/oc-officed-fake
```

The last one installs the package on an OpenWrt VM and compares the whole router before, during
and after (`tests/vm/inside.sh`). It needs Docker and `/dev/kvm`. It uses the harness of
`luci-app-openclash/tests/vm` with a state directory and container names of its own, so both can
run on one host.
