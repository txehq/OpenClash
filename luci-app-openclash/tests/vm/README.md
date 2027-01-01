# OpenWrt test VM (TXE-12963)

The VM tests of the OpenClash package (`../multi-instance`, `../release`) run on an OpenWrt
24.10.3 x86/64 VM with stock OpenClash 0.48.002, two client networks and local test exits. This
directory builds that setup from nothing, on remote-dev or any Linux host with Docker and
`/dev/kvm`, and runs every test on one package.

```
bash luci-app-openclash/tests/vm/up.sh                 # build the setup (idempotent; --rebuild for a new stock image)
bash luci-app-openclash/tests/vm/run.sh <package.ipk>  # all tests; exit 0 only if every check passed
bash luci-app-openclash/tests/vm/above9.sh <package.ipk>  # instance numbers above 9 (TXE-13739), same exit rule
bash luci-app-openclash/tests/vm/down.sh               # remove exactly what up.sh and run.sh made
```

From the Mac: `rx bash luci-app-openclash/tests/vm/run.sh <path>` with the package copied into the
worktree's remote copy, or `ssh remote-dev` in a checkout.

## What runs where

Nothing runs on the host itself. qemu, the client networks and the test exits run inside test
containers (image `oc-vm-host:<hash>`, from `inside/provision.sh` over a pinned Debian), each
with its own network namespace and `/dev/kvm`:

| in each container | |
|---|---|
| the VM | 2 vCPUs, 1 GiB (`OC_VM_CPUS`, `OC_VM_MEM`); eth0 lan 10.0.0.1/24, eth2 lanb 10.40.0.1/24, eth1 wan on qemu's user network: ssh, LuCI and the core's port 9090 on the container's 127.0.0.1 (2222, 8081, 9090) |
| client networks | netns `ocA` 10.0.0.100 on bridge `ocbrA` (VM eth0), netns `ocB` 10.40.0.100 on `ocbrB` (VM eth2) |
| test exits | `inside/exits.py`: SOCKS5 exit-A 10801 and exit-B 10802, reached by the VM at 10.0.2.2; they connect only to their own echo servers (8097 UDP, 8098 slow stream, 8099 HTTP), so nothing leaves the container |
| configs | `inside/a.yaml` (instance 1, exit-A, UDP on), `inside/b.yaml` (instance 2, exit-B); no credentials |

`up.sh` writes only `$OCVM_DIR` (default `~/oc-vm`), containers labelled `oc-vm=$OCVM_DIR`,
and the images it pulled or built; it lists them in `$OCVM_DIR/.created`, which `down.sh`
reads. No host package, interface, namespace, firewall rule or sysctl. The containers publish no
port, except `run.sh --keep`, which gives container a's dashboard port on the host's 127.0.0.1.

## Downloads

`pins` holds every file the VM gets, with its sha256: the OpenWrt image (from the release's
`sha256sums`), stock OpenClash 0.48.002 and the mihomo core (their GitHub release digests), and
the OpenWrt packages OpenClash needs, each from the 24.10.3 feeds with the SHA256sum of the
feed's index. `up.sh` refuses a file whose sha256 differs. The VM installs them from files and
fetches nothing. `up.sh --pkgs` prints the package lines anew (`inside/pkgs.sh`: a VM installs
the list from the live feeds once). The container image is a Debian base by digest with packages
from a fixed snapshot.debian.org date, checked by apt against that snapshot's signed index; the
apk check uses `alpine:edge` by digest.

## The stock image

`inside/build-base.sh` (run by `up.sh`): the OpenWrt image grown to 2 GiB, the test ssh key and
network written into it with e2fsprogs (`inside/prepare-image.sh`, no loop device), first boot,
the pinned packages, stock OpenClash 0.48.002, the core at `/etc/openclash/core/clash_meta`,
instance 1 enabled on `a.yaml` with DNS redirect off; then powered off as
`$OCVM_DIR/base/owrt-stock.img`. Every test part boots its own copy.

## run.sh

Three containers, one VM each on a fresh copy of the stock image, in parallel
(`inside/suite.sh <part>`), and the apk check:

| part | checks |
|---|---|
| a release | `version-scheme.sh` on stock (reported, not gated: stock's `version_compare` predates the scheme); `updater-source.sh` on stock must be red, u01-u07 FAIL; `multi-instance/host/rollout.sh`: hot install over stock, then steps b-e, with its verdict (instance 1's core pid and rules kept, 0 TCP resets and 0 UDP lost, clients of instance 2 through exit-B, LuCI Save & Apply, fw4 table identical after a reload); the installed version is the package's; both release tests green; `release/server-names.sh`: "Skip Proxy Address" looks up only whole, valid server names; `release/plain-profile.sh`: a profile is loaded as plain data, one with a tag for another kind of object is refused; `inside/dash_check.py`: metacubexd and zashboard at `:9090/ui/<name>/` as LuCI opens them, the index and every asset it references return 200 |
| b suite | hot install over stock, `multi-instance/setup.sh`, `run.sh`: t01-t17 each reported, `DONE failures=0` |
| c catchall | hot install over stock, `run-catchall.sh` c01, a client of instance 2 on port 53, then c02-c07: each reported, `DONE failures=0` |
| apk | `version-scheme.sh` in `alpine:edge` (apk-tools 3) against the package's `openclash_update.sh` |

Part a also runs `release/one-line-fields.sh`: "Read Config" writes each value of a profile as one value.

It prints one line per check and `RUN PASS`, or `RUN FAIL` and exits 1: a FAIL, a check that
did not report, or a part that exited non-zero. Logs: `$OCVM_DIR/runs/<time>/` (`summary.txt`,
one log per part, `rollout.log`).

A run takes about 25 minutes, set by part a: on stock, `updater-source.sh`'s updater runs a
real `opkg update` per case, which fails behind the test exits, and retries it. `up.sh` on a
clean host takes about 2 minutes.

Container names start with the name of `$OCVM_DIR`, so setups in different directories do not
remove each other's containers. Two runs at once on one setup need a different `OC_VM_PREFIX` each.

## above9.sh

Five more containers on the same setup, in parallel; `above9.sh <package> <part...>` runs some:

| part | checks |
|---|---|
| above9 | hot install over stock, then `multi-instance/run-above9.sh` with instances 1, 2, 9, 10, 13, 20 and 21 running together (2 GiB VM): numbers, LuCI, refusals, settings, no catch-all, a full fw4 reload, a stop during it, one procd service per instance (again after the reboot), dnsmasq left alone, removal of 2. Between them a client of each instance asks DNS and fetches a page: the fake-ip must be of its own instance's range and the page come through its own exit. Last a plain reinstall (backup and restore) and a reboot, each with every number unchanged |
| stock | hot install over stock, plain reinstall, reboot: instance 1 as before, the limit 9; then instances 2 to 9 started together five times: no firewall include is lost |
| p1 | stock to v0.48.002_p1 (pinned) with instances 1 and 2, then the same three steps with this package, and one procd service per instance after the reboot |
| update | the updater of the installed package installs a later version (this package with another version number, served by `release/curl-stub.sh`) with instances 2, 10, 13, 20 and 21: same settings, files, boot links and numbers; a disabled instance stays off; then a reboot |
| reboots (only when named) | `REBOOTS` reboots (8) with instances 1, 2 and 10, each followed by a comparison of the whole firewall config; several VMs at once with different `OC_VM_PREFIX` |
| scale | instances 1 and 10 to 41 (8 vCPUs, 4 GiB VM): started at once, a reboot, three restarted and two removed while every client holds an open stream, a full fw4 reload. Each client has its own exit (`inside/scale-clients.py`). Prints times and memory |

To look at the dashboards in a browser: `run.sh --keep <package>` prints container a's port
(`127.0.0.1:<port>` on remote-dev); `ssh -N -L 19090:127.0.0.1:<port> remote-dev`, then open
`http://127.0.0.1:19090/ui/metacubexd/` and `/ui/zashboard/` (backend `127.0.0.1:19090`, secret
from `uci get openclash.config.dashboard_password` on the VM). Then `docker rm -f` the three containers it named.

## The office network

`office-up.sh` and `office.sh` build a made-up office network on this VM and check that installing,
using and removing the package changes nothing that existed: [office/README.md](office/README.md).
