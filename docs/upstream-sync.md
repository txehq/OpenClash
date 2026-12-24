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
| `master` or upstream moved since the sync last pushed the branch | the branch is rebuilt from the current `master` and upstream (a force push with a lease), and the PR updated |
| the branch holds commits the sync did not push (a person's fix), and upstream or `master` moved | nothing is pushed; the reason names those commits. A rebuild would lose them |
| conflicts | nothing is pushed; the reason, "Upstream sync CONFLICTED: ...", lists the conflicting files |
| an upstream workflow lacks the guard | nothing is pushed; the reason names the jobs |
| upstream changed `.github/workflows` | nothing is pushed; the reason says to run the sync by hand (below) |
| Actions may not open PRs in this repository | the branch is pushed; the reason links to "open the PR" |
| a git fetch or push, or a GitHub API call, fails | the run fails; it is never reported as "no changes" |

Where the reason for a person goes depends on whether the repository has Issues on. The
script reads `has_issues` once per run; only a failed read fails the run.

- **Issues on:** one sync issue, opened by the sync (its title starts with "Upstream sync").
  Each run updates it, and the first run that reaches a PR by itself closes it. The run
  succeeds with a warning.
- **Issues off** (txehq/OpenClash on 2026-12-24): no issue call is made, since each one
  fails with `the 'txehq/OpenClash' repository has disabled issues`. The run **fails**, with
  the whole reason (the conflicting files, the commits, what to do) in the log and the job
  summary, and says that Issues are off. A clean merge still reaches its PR.

**A person's commits on the branch are kept.** The sync writes the head it pushed into its
PR's body, as a hidden `<!-- upstream-sync-head: <sha> -->`. When the branch's head is anything
else and is not already in `master`, someone else pushed to it. Then, if upstream or `master`
moved, the sync pushes nothing and names those commits. The author name is not used, because a
person may commit under the sync's name. When the branch already holds the new upstream and
`master`, it is left as it is, whoever pushed it. Without a marker (a PR a person opened after
the "Actions may not open PRs" case), every commit on the branch outside `master` and upstream
counts as someone else's.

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

## What each call needs, checked against txehq/OpenClash (2026-12-24, read-only)

| call | needs | the fork today |
|---|---|---|
| `git fetch` of `master` and of upstream | read access to public repositories | works (dry runs from a copy, against upstream `master` and `dev`) |
| `gh api repos/txehq/OpenClash --jq .has_issues` | metadata read, which every token has | `false` |
| `gh api repos/txehq/OpenClash/pulls?state=all&head=txehq:ci/upstream-sync&...` | pull-requests read | works; the script's own jq filter, run against PR #3's branch, gives `3 open none` |
| `gh issue list/create/edit/close -R txehq/OpenClash` | Issues on, `issues: write` | Issues off: `gh issue list` fails, `the 'txehq/OpenClash' repository has disabled issues` (exit 1); the REST list answers `[]`, so the script reads `has_issues` rather than trusting a list. Not called while Issues are off |
| `git ls-remote --exit-code origin refs/heads/ci/upstream-sync` | read | exit 2 (no such branch), which the script takes as "absent"; any other failure fails the run |
| `git push --force-with-lease origin <merge>:refs/heads/ci/upstream-sync` | `contents: write`, no rule refusing it | no repository rulesets, no branch protection, no rule for `ci/upstream-sync` (`rules/branches` is empty); the one organization ruleset is in `evaluate` mode, which enforces nothing. A push changing `.github/workflows` is refused to the Actions token, which is why the sync never makes one |
| `gh workflow run txe_package.yml` / `txe_workflow_guard.yml --ref ci/upstream-sync` | `actions: write`; the workflow active, with `workflow_dispatch` on the default branch | Actions on, every action allowed, SHA pinning not required; both workflows active. `txe_package.yml` gets `workflow_dispatch` with this change, so the dispatch works only once this is merged |
| `gh api -X POST repos/txehq/OpenClash/pulls` (open the PR) | `pull-requests: write`, and "Allow GitHub Actions to create and approve pull requests" | the setting is on (`can_approve_pull_request_reviews: true`) |
| `gh api -X PATCH repos/txehq/OpenClash/pulls/<n>` (update it) | `pull-requests: write` | covered by the job's permissions |
| `actions/checkout` pinned by SHA | allowed actions | all actions allowed |

The repository's default workflow token is `write`; the sync's job lists its own
permissions, so it gets only `contents`, `pull-requests`, `issues` and `actions: write`.
The PR calls go through the REST API rather than `gh pr create/edit`, so they need nothing
beyond `pull-requests: write`.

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
an unguarded and a guarded upstream workflow, a failed fetch, failed API calls, Actions
not allowed to open PRs, nothing new, a clean merge and a conflict with Issues off, and a
person's commit on the branch (under the sync's own name) that a rebuild would have lost;
plus the guard check's rules. The fake `gh` runs each `--jq` filter with the real jq over
JSON shaped like GitHub's answers, and with Issues off it fails as the real `gh` does. TXE Workflow Guard runs them on every PR.
