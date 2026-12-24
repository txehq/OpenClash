# Following upstream (vernesong/OpenClash)

GitHub never syncs a fork by itself. `.github/workflows/txe_upstream_sync.yml` runs on
Mondays at 02:23 UTC, and by hand (Actions, "TXE Upstream Sync", Run workflow). It compares
upstream's `master` with our last merge of it, and when upstream has moved it prepares one
merge for a person to review. Nothing merges into `master`, tags or releases automatically:
a person merges the sync PR, then tags the release as [releases.md](releases.md) says.

The logic is `.github/scripts/upstream-sync.sh`. It runs the same way from a clone (below).

## What a run does

| upstream | result |
|---|---|
| `master` already contains upstream `master` | the run says "no-changes" and succeeds; nothing is written |
| merges cleanly | the merge is pushed to the branch `ci/upstream-sync`; one PR, "Upstream sync: vernesong/OpenClash <version> (<commit>)", is opened, or the open one is updated. TXE Package and TXE Workflow Guard are started on the branch |
| the open PR's branch already holds upstream and `master` | it is left as it is ("pr-current"), so a fix a person pushed there stays |
| `master` moved since the open PR's branch was made | the branch is rebuilt from the current `master` and upstream (a force push with a lease), and the PR updated |
| conflicts | nothing is pushed; one issue, "Upstream sync CONFLICTED: ...", lists the conflicting files |
| an upstream workflow lacks the guard | nothing is pushed; the issue names the jobs |
| upstream changed `.github/workflows` | nothing is pushed; the issue says to run the sync by hand (below) |
| Actions may not open PRs in this repository | the branch is pushed; the issue links to "open the PR" |
| a git fetch or push, or a GitHub API call, fails | the run fails; it is never reported as "no changes" |

There is one sync issue at a time (its title starts with "Upstream sync"). Each run updates
it, and the first run that reaches a PR by itself closes it.

The one conflict every upstream release makes is `PKG_VERSION`, which both sides change. The
script resolves it as releases.md says, `<upstream version>_p1`, and only when that line is
the whole conflict in the Makefile. A clean merge of a new upstream version gets the same
version in a second commit.

## Why it works this way (GitHub's rules, read 2026-12-24)

- **Events made with the Actions token start no workflows**, except `workflow_dispatch` and
  `repository_dispatch` ("Triggering a workflow from a workflow" in GitHub's docs). A PR the
  bot opens, or a branch it pushes, therefore starts no `pull_request` run of TXE Package.
  The sync starts TXE Package and TXE Workflow Guard with `workflow_dispatch` on
  `ci/upstream-sync` instead. Their runs are on the Actions page, filtered by that branch;
  the PR body links to them. A push by a person to the branch starts the PR checks as usual.
- **The Actions token has no `workflows` permission**, and GitHub refuses a push from it that
  creates or changes a file under `.github/workflows`. When upstream changed one, a person
  runs the sync by hand with their own login.
- **Actions may open PRs only if the setting "Allow GitHub Actions to create and approve pull
  requests" is on** (repository or organization settings, off by default). When it is off,
  the branch is still pushed, and the issue links to the page that opens the PR.

None of this needs a new secret or a settings change.

## Upstream workflows stay off

Every upstream workflow must have, in every job, `if: github.repository ==
'vernesong/OpenClash'`, or depend through `needs:` only on guarded jobs (and not use
`always()`, `failure()` or `cancelled()`). `.github/scripts/check-workflow-guards.py`
checks it. It runs in TXE Workflow Guard on every PR and push to `master`, and in the sync
before anything is pushed: on the PR branch an unguarded upstream workflow would run in this
fork. This fork's own workflows are listed in the script (`OURS`); a new one must be added
there.

## Before merging a sync PR

The PR body has the checklist: TXE Package and TXE Workflow Guard green for the branch head;
the VM suite in luci-app-openclash/tests run on a fresh OpenWrt VM with the package built
from the branch, the result posted on the PR; upstream's changes read against this fork's
(the init script, the firewall code, the updater, these docs). Then a person merges and tags.

## By hand

From a clone with `gh` logged in as a person who may push workflow files:

```
git fetch origin
ALLOW_WORKFLOW_CHANGES=1 bash .github/scripts/upstream-sync.sh
```

The script pushes only `ci/upstream-sync`, and every `gh` call names `-R txehq/OpenClash`
(in a fork, `gh` would otherwise use upstream). After a conflict, merge by hand instead:

```
git fetch https://github.com/vernesong/OpenClash.git master
git switch -c ci/upstream-sync origin/master
git merge FETCH_HEAD        # resolve; PKG_VERSION becomes <upstream version>_p1
python3 .github/scripts/check-workflow-guards.py
git push origin HEAD:ci/upstream-sync
gh pr create -R txehq/OpenClash --base master --head ci/upstream-sync
```

The next run sees that the branch holds upstream and leaves it as it is.

## Tests

```
bash .github/scripts/tests/test-upstream-sync.sh
```

These run against throwaway git repositories and a fake `gh`, with no network: nothing new, a
clean merge, a conflict, a second and third run on the same PR, a conflict a person resolved,
an unguarded and a guarded upstream workflow, a failed fetch, failed API calls, and Actions
not allowed to open PRs; plus the guard check's rules. TXE Workflow Guard runs them on every PR.
