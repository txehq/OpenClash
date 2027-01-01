# Releases of this fork

This fork (txehq/OpenClash) publishes its own `luci-app-openclash` package as GitHub
Releases of this repository, and its in-app updater installs only those. Upstream's package
(vernesong/OpenClash, `package` branch) is never offered. The clash/mihomo cores, GeoIP,
GeoSite and the rule data still update from upstream's sources, as before.

## Version scheme

`PKG_VERSION` in `luci-app-openclash/Makefile` is `<upstream version>_p<n>`: the upstream
version this fork is based on, and this fork's release number on top of it, from 1. The first
release is `0.48.002_p1`; the tag of a release is `v` and the version, `v0.48.002_p1`.

- After a merge of upstream 0.48.003, the version becomes `0.48.003_p1`.
- Each further release on the same base raises `n`: `0.48.002_p2`, and so on.

Why `_p<n>` and not `-txe<n>`: the version has to be one that both package managers accept,
because the same `PKG_VERSION` is built into the ipk (opkg) and the apk (apk-tools 3, OpenWrt
from 25.x). apk-tools 3 rejects `0.48.002-txe1`; it accepts `_p<n>` ("patch level"), which
upstream has never used, so a `_p` version is always this fork's. It is set in `PKG_VERSION`
and not with `PKG_RELEASE`, because the SDKs spell `PKG_RELEASE` differently
(`0.48.002-1` on 22.03, `0.48.002-r1` on 24.10 and later), while `PKG_VERSION` comes out the
same in every SDK and in both package formats.

How each comparison orders the versions (`luci-app-openclash/tests/release/version-scheme.sh`,
run on the OpenWrt 24.10.3 test VM for opkg and in `alpine:edge` for apk-tools 3.0.11):

| left | right | opkg compare-versions | apk version -t | updater's version_compare |
|---|---|---|---|---|
| 0.48.002 (stock) | 0.48.002_p1 | < | < | < (offers ours) |
| 0.48.002_p1 | 0.48.002_p2 | < | < | < |
| 0.48.002_p9 | 0.48.002_p10 | < | < | < |
| 0.48.002_p1 | 0.48.003 (upstream) | < | < | < |
| 0.48.003 | 0.48.003_p1 | < | < | < |
| 0.48.022 (upstream dev) | 0.48.002_p1 | > | > | > |

So ours is newer than the stock package it is based on (opkg treats stock to ours as an
upgrade), and older than the next upstream version. That is deliberate: the updater never
compares with upstream at all (it reads only this repository's releases, see below), so an
upstream 0.48.003 is never offered to a router running `0.48.002_p1`. The day this fork
merges 0.48.003 its version becomes `0.48.003_p1`, above upstream again.

`version_compare` in `openclash_update.sh` now asks the package manager (`opkg
compare-versions`, or `apk version -t`). Its older fallbacks remain for a system with
neither: `sort -V` orders these versions correctly, the last awk fallback (a busybox without
`sort -V`) does not (it puts `_p9` after `_p10`), and is not reached on OpenWrt. LuCI's
"new version" dot (`compareVersions` in `status.js`) counts `_p<n>` as one more part.

## What a release holds

The workflow `.github/workflows/txe_package.yml` builds the package the way upstream's
`compile_new_ipk.yml` does, with its steps copied: the OpenWrt 22.03.0 SDK for the ipk and
the snapshot SDK for the apk, the MetaCubeXD and ZashBoard dashboards, `GeoSite.dat`,
`Country.mmdb` and the China route lists bundled, and the frontend bundled and minified. The
differences, marked `txe:` in the file: the 22.03.0 SDK comes from downloads.openwrt.org
first, and there is no fallback to the 15.05.1 SDK (it would build a different package); every
third-party download must succeed, and the certificate is checked; and a check step fails
the build when the package lacks the version or a bundled data file.

| event | what happens |
|---|---|
| pull request | builds the ipk and apk, uploads them as the workflow artifacts `openclash-ipk` and `openclash-apk` |
| tag `v<PKG_VERSION>` | the same build, then a GitHub Release (the latest) with the ipk, the apk, `SHA256SUMS` and `version` |
| tag `v0.0.0-<name>` | the same, as a pre-release, never the latest: for testing the updater; delete it afterwards |

A tag that is neither fails the build: a release tag must equal `v` and the Makefile's version.
`version` is upstream's format (line 1 `v<version>`), which the updater reads.

To release: raise `PKG_VERSION`, merge, then push the tag `v<PKG_VERSION>` on that commit.

Upstream changes reach this fork through the weekly sync PR, [upstream-sync.md](upstream-sync.md)
(TXE-12070): a person merges it, then releases as above.

Upstream's own workflows are kept, with every job guarded by
`github.repository == 'vernesong/OpenClash'`: they push to upstream's `dev`, `core` and
`package` branches, close issues and purge upstream's jsDelivr cache, and
`master_release_sync.yml` would run on this fork's `v*` tags. TXE Workflow Guard
(`.github/scripts/check-workflow-guards.py`) fails a PR in which one is not.

## The in-app updater

The plugin update (Update in LuCI, the version list and the one-key update) reads:

- the latest version: `https://github.com/txehq/OpenClash/releases/latest/download/version`;
- the version list: `https://github.com/txehq/OpenClash/releases.atom`, keeping only tags
  `v<version>_p<n>` (a test tag such as `v0.0.0-test` is never listed);
- the package: `https://github.com/txehq/OpenClash/releases/download/<tag>/<file>`, then the
  same release's `SHA256SUMS`, directly from github.com. A package whose hash does not match, or whose release has no
  entry for it, is refused (for this fork's release URLs the check is required, not best
  effort as it is for upstream's files).

With opkg the package is installed by the hot install helper
([multi-instance.md](multi-instance.md#hot-install)), which is asked first: without enough space
on the disk (35 to 45 MB in the tests) or in `/tmp` the update is refused before OpenClash is stopped, and the log
says why. With less disk space, run the helper by hand with `--without-rollback`.

The repository is named once, in `/usr/share/openclash/res/plugin_release_repo`; the Lua
helpers (`luci.openclash`: `plugin_release_url`, `github_fetch_urls`), the shell checksum
lookup in `openclash_curl.sh` and LuCI's page all read it from there.

To point one router at a test pre-release, set the tag:

```
uci set openclash.config.plugin_release_tag='v0.0.0-test'; uci commit openclash
```

and remove the option afterwards; with it empty the updater reads the latest release.

### GitHub address proxy (CDN) option

Release files live on github.com, not in the repository, so:

- a prefix proxy (any address that is not jsDelivr, such as `https://ghfast.top/`): the
  version and the package are fetched through it, as before. `SHA256SUMS` is not: it always
  comes directly from github.com, so that a proxy cannot hand out a package and a matching
  sums file together (upstream fetches its own checksums directly as well). A router that
  cannot reach github.com at all cannot update the plugin;
- "0" (automatic): directly, then through each address of `res/cdn.list`;
- the jsDelivr options (`cdn.jsdelivr.net`, `fastly.jsdelivr.net`, `testingcf.jsdelivr.net`)
  do not apply to the plugin: jsDelivr serves repository files, not release files, so the
  plugin is downloaded directly from github.com. The cores still use jsDelivr as before.

`release_branch` (master/dev) no longer selects the plugin: this fork has one release line.
It still selects the core.

## Tests

On the router (the 24.10.3 test VM), with the package installed:

```
sh luci-app-openclash/tests/release/version-scheme.sh     # the table above
sh luci-app-openclash/tests/release/updater-source.sh     # curl is replaced by a stub: no network, nothing installed
```

`updater-source.sh` checks that the version check, the version list and the updater fetch
only this repository's release files, directly, through a proxy and in jsDelivr mode, and
that a download not matching `SHA256SUMS` is refused. On upstream's code every check of
where it fetches from fails (it fetches `raw.githubusercontent.com/vernesong/OpenClash/package/...`).

`luci-app-openclash/tests/vm/run.sh <package>` runs both on a fresh test VM, first on stock
0.48.002 (`updater-source.sh` must fail there) and again after a hot install of the package, and
`version-scheme.sh` in `alpine:edge` for apk-tools 3, next to the multi-instance tests
(`luci-app-openclash/tests/vm/README.md`).
