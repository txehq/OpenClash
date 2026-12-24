#!/usr/bin/env bash
# Tests for upstream-sync.sh and check-workflow-guards.py (TXE-12070), against throwaway
# git repositories and a fake gh (fake-gh). No network, no GitHub.
#   bash .github/scripts/tests/test-upstream-sync.sh [test-name...]
# SCRIPTS=<dir> runs the tests against other copies of the two scripts.
set -uo pipefail

HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
REPO_ROOT=$(cd "$HERE/../../.." && pwd)
SCRIPTS=${SCRIPTS:-$(cd "$HERE/.." && pwd)}
FAKE=$HERE/fake-gh
GUARD="if: github.repository == 'vernesong/OpenClash'"
INIT=luci-app-openclash/root/etc/init.d/openclash

export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1
export GIT_AUTHOR_NAME=test GIT_AUTHOR_EMAIL=test@example.invalid
export GIT_COMMITTER_NAME=test GIT_COMMITTER_EMAIL=test@example.invalid
unset GITHUB_ACTIONS GITHUB_STEP_SUMMARY

fail() { echo "FAIL $TEST: $*"; exit 1; }
g() { git -C "$1" "${@:2}"; }
commit_all() { g "$1" add -A && g "$1" commit -q -m "$2"; }

workflow() {   # workflow <file> <guarded:0|1>
  mkdir -p "$(dirname "$1")"
  {
    echo "name: up"
    echo "on: [push]"
    echo "jobs:"
    echo "  build:"
    echo "    runs-on: ubuntu-latest"
    if [ "$2" = 1 ]; then echo "    $GUARD"; fi
    echo "    steps:"
    echo "      - run: echo hi"
  } >"$1"
}

# A fork of an upstream: $T/up (upstream), $T/origin.git (the fork), $T/work (a clone of it).
setup() {
  T=$(mktemp -d)
  if [ -n "${KEEP:-}" ]; then echo "kept $T"; else trap 'rm -rf "$T"' EXIT; fi
  mkdir -p "$T/up/luci-app-openclash/root/etc/init.d"
  g "$T/up" init -q -b master
  printf 'PKG_NAME:=luci-app-openclash\nPKG_VERSION:=0.48.002\nPKG_MAINTAINER:=x\n' \
    >"$T/up/luci-app-openclash/Makefile"
  printf 'start() {\n  echo one\n}\n' >"$T/up/$INIT"
  echo "upstream readme" >"$T/up/README.md"
  workflow "$T/up/.github/workflows/compile.yml" 0
  commit_all "$T/up" "0.48.002"
  git clone -q --bare "$T/up" "$T/origin.git"
  git clone -q "$T/origin.git" "$T/work"
  # the fork's own changes: the version, the guard, a change to the init script, our workflows
  sed -i.bak 's/^PKG_VERSION:=.*/PKG_VERSION:=0.48.002_p1/' "$T/work/luci-app-openclash/Makefile"
  workflow "$T/work/.github/workflows/compile.yml" 1
  printf 'start() {\n  echo one\n  echo fork instance\n}\n' >"$T/work/$INIT"
  cp "$REPO_ROOT"/.github/workflows/txe_*.yml "$T/work/.github/workflows/"
  rm -f "$T/work/luci-app-openclash/Makefile.bak"
  commit_all "$T/work" "fork changes"
  g "$T/work" push -q origin master
  mkdir "$T/gh"
  FORK_MASTER=$(g "$T/origin.git" rev-parse master)
}

upstream_commit() {   # upstream_commit <message> <command...>: change upstream and commit
  (cd "$T/up" && eval "${*:2}") && commit_all "$T/up" "$1"
}

run_sync() {
  (cd "$T/work" && env FAKE_GH="$T/gh" GH="$FAKE" UPSTREAM_URL="${UPSTREAM_URL:-$T/up}" \
    GITHUB_STEP_SUMMARY="$T/summary" \
    "$@" bash "$SCRIPTS/upstream-sync.sh") >"$T/out" 2>&1
  RC=$?
}

expect_out() { grep -qF -- "$1" "$T/out" || { cat "$T/out"; fail "output lacks '$1'"; }; }
expect_no_call() { ! grep -qE -- "$1" "$T/gh/calls" 2>/dev/null || fail "gh was called: $(grep -E -- "$1" "$T/gh/calls")"; }
expect_no_branch() { ! g "$T/origin.git" rev-parse -q --verify refs/heads/ci/upstream-sync >/dev/null || fail "ci/upstream-sync was pushed"; }
expect_master_unchanged() { [ "$(g "$T/origin.git" rev-parse master)" = "$FORK_MASTER" ] || fail "the fork's master moved"; }
branch() { g "$T/origin.git" rev-parse refs/heads/ci/upstream-sync; }
up_head() { g "$T/up" rev-parse HEAD; }

# --- the sync -------------------------------------------------------------------------------

t_nothing_new() {
  run_sync
  [ "$RC" = 0 ] || { cat "$T/out"; fail "exit $RC, expected 0"; }
  expect_out "upstream-sync: no-changes:"
  expect_no_call "create|edit|workflow run|close"
  expect_no_branch
}

t_clean_merge() {
  upstream_commit "0.48.003" "echo 'new readme' > README.md; sed -i.bak 's/^PKG_VERSION:=.*/PKG_VERSION:=0.48.003/' luci-app-openclash/Makefile; rm luci-app-openclash/Makefile.bak"
  local up last
  up=$(up_head); last=$(g "$T/up" rev-parse HEAD~1)
  run_sync
  [ "$RC" = 0 ] || { cat "$T/out"; fail "exit $RC, expected 0"; }
  expect_out "upstream-sync: pr-opened:"
  local b; b=$(branch) || fail "ci/upstream-sync was not pushed"
  g "$T/origin.git" merge-base --is-ancestor "$up" "$b" || fail "the branch lacks upstream's commit"
  g "$T/origin.git" merge-base --is-ancestor "$FORK_MASTER" "$b" || fail "the branch lacks our master"
  [ "$(g "$T/origin.git" show "$b:README.md")" = "new readme" ] || fail "upstream's change is missing"
  g "$T/origin.git" show "$b:$INIT" | grep -q "fork instance" || fail "the fork's change is lost"
  g "$T/origin.git" show "$b:luci-app-openclash/Makefile" | grep -qx 'PKG_VERSION:=0.48.003_p1' \
    || fail "PKG_VERSION is not 0.48.003_p1"
  grep -q "0.48.003 (${up:0:8})" "$T/gh/pr.title" || fail "PR title lacks the version: $(cat "$T/gh/pr.title")"
  grep -qF "https://github.com/vernesong/OpenClash/compare/$last...$up" "$T/gh/pr.body" \
    || fail "PR body lacks the compare link"
  grep -qF "VM suite in luci-app-openclash/tests" "$T/gh/pr.body" || fail "PR body lacks the VM suite"
  grep -q "^txe_package.yml .*--ref ci/upstream-sync" "$T/gh/dispatches" || fail "TXE Package was not dispatched"
  grep -q "^txe_workflow_guard.yml .*--ref ci/upstream-sync" "$T/gh/dispatches" || fail "the guard check was not dispatched"
  expect_master_unchanged
}

t_conflict() {
  upstream_commit "init change" "printf 'start() {\n  echo upstream changed this\n}\n' > $INIT"
  run_sync
  [ "$RC" = 0 ] || { cat "$T/out"; fail "exit $RC, expected 0"; }
  expect_out "upstream-sync: needs-person:"
  grep -q "CONFLICTED" "$T/gh/issue.title" 2>/dev/null || fail "no issue titled CONFLICTED"
  grep -qF "\`$INIT\`" "$T/gh/issue.body" || fail "the issue does not list $INIT"
  expect_no_call "pr create|workflow run"
  expect_no_branch
  expect_master_unchanged
}

t_second_run_updates_pr() {
  upstream_commit "one" "echo one > a.txt"
  run_sync
  if [ "$RC" != 0 ] || ! grep -q "pr-opened" "$T/out"; then cat "$T/out"; fail "first run did not open a PR"; fi
  local first; first=$(branch)
  upstream_commit "two" "echo two > b.txt"
  local up; up=$(up_head)
  run_sync
  [ "$RC" = 0 ] || { cat "$T/out"; fail "second run: exit $RC"; }
  expect_out "upstream-sync: pr-updated: #1"
  [ "$(cat "$T/gh/pr.created")" = 1 ] || fail "a second PR was created"
  [ "$(cat "$T/gh/pr.edited")" = 1 ] || fail "the PR was not edited"
  grep -q "${up:0:8}" "$T/gh/pr.title" || fail "the PR title does not name the new upstream commit"
  g "$T/origin.git" merge-base --is-ancestor "$up" "$(branch)" || fail "the branch lacks the new commit"
  [ "$(branch)" != "$first" ] || fail "the branch did not move"
  # a third run with nothing new keeps the branch and still updates only that PR
  local second; second=$(branch)
  run_sync
  expect_out "upstream-sync: pr-current: #1"
  [ "$(branch)" = "$second" ] || fail "the third run moved the branch"
  [ "$(cat "$T/gh/pr.created")" = 1 ] || fail "the third run created a PR"
  [ "$(cat "$T/gh/pr.edited")" = 1 ] || fail "the third run edited the PR"
}

t_person_resolved_conflict() {
  upstream_commit "init change" "printf 'start() {\n  echo upstream changed this\n}\n' > $INIT"
  run_sync
  grep -q CONFLICTED "$T/gh/issue.title" || { cat "$T/out"; fail "no conflict issue"; }
  # a person merges by hand, pushes the branch and opens the PR
  g "$T/work" fetch -q "$T/up" master
  g "$T/work" merge -q --no-edit FETCH_HEAD >/dev/null 2>&1
  printf 'start() {\n  echo upstream changed this\n  echo fork instance\n}\n' >"$T/work/$INIT"
  commit_all "$T/work" "merge upstream by hand"
  g "$T/work" push -q origin HEAD:refs/heads/ci/upstream-sync
  local fixed; fixed=$(branch)
  echo 1 >"$T/gh/pr.number"; echo open >"$T/gh/pr.state"
  run_sync
  [ "$RC" = 0 ] || { cat "$T/out"; fail "exit $RC, expected 0"; }
  expect_out "upstream-sync: pr-current: #1"
  [ "$(branch)" = "$fixed" ] || fail "the person's branch was replaced"
  [ "$(cat "$T/gh/issue.state")" = closed ] || fail "the conflict issue stayed open"
  expect_no_call "pr edit|workflow run"
}

t_foreign_pr_and_issue_are_left_alone() {
  # a PR from a fork whose branch is also named ci/upstream-sync, and an issue someone else
  # titled "Upstream sync ...": the sync opens its own PR and touches neither
  echo 5 >"$T/gh/pr.number"; echo open >"$T/gh/pr.state"; touch "$T/gh/pr.cross"
  echo 9 >"$T/gh/issue.number"; echo open >"$T/gh/issue.state"; echo someone >"$T/gh/issue.author"
  upstream_commit "one" "echo one > a.txt"
  run_sync
  [ "$RC" = 0 ] || { cat "$T/out"; fail "exit $RC, expected 0"; }
  expect_out "upstream-sync: pr-opened:"
  expect_no_call "pr edit 5|issue (edit|close) 9"
}

# --- Issues off (txehq/OpenClash has has_issues false, 2026-12-24) ---------------------------

t_issues_off_nothing_new() {
  run_sync FAKE_GH_ISSUES=disabled
  [ "$RC" = 0 ] || { cat "$T/out"; fail "exit $RC, expected 0"; }
  expect_out "upstream-sync: no-changes:"
}

t_issues_off_clean_merge() {
  upstream_commit "one" "echo one > a.txt"
  run_sync FAKE_GH_ISSUES=disabled
  [ "$RC" = 0 ] || { cat "$T/out"; fail "with Issues off a clean merge exited $RC, expected 0 and a PR"; }
  expect_out "upstream-sync: pr-opened:"
  branch >/dev/null || fail "the branch was not pushed"
  expect_no_call "^issue "
}

t_issues_off_conflict() {
  upstream_commit "init change" "printf 'start() {\n  echo upstream changed this\n}\n' > $INIT"
  run_sync FAKE_GH_ISSUES=disabled
  [ "$RC" != 0 ] || { cat "$T/out"; fail "with Issues off a conflict exited 0: nobody would see it"; }
  expect_out "upstream-sync: needs-person: Upstream sync CONFLICTED"
  expect_out "\`$INIT\`"
  expect_out "Issues are off"
  grep -qF "\`$INIT\`" "$T/summary" 2>/dev/null || fail "the job summary does not list $INIT"
  grep -qF "Issues are off" "$T/summary" || fail "the job summary does not say Issues are off"
  expect_no_branch
  expect_no_call "^issue "
}

# --- a person's commits on the sync branch --------------------------------------------------

t_person_commit_is_not_overwritten() {
  upstream_commit "one" "echo one > a.txt"
  run_sync
  grep -q "pr-opened" "$T/out" || { cat "$T/out"; fail "first run did not open a PR"; }
  # a person fixes something on the PR's branch, under the same name the sync uses
  g "$T/work" fetch -q origin ci/upstream-sync
  g "$T/work" switch -q -c fix FETCH_HEAD
  echo "a person's fix" >"$T/work/fix.txt"
  GIT_AUTHOR_NAME="txe upstream sync" GIT_COMMITTER_NAME="txe upstream sync" \
    GIT_AUTHOR_EMAIL="41898282+github-actions[bot]@users.noreply.github.com" \
    commit_all "$T/work" "a person's fix"
  local fixc; fixc=$(g "$T/work" rev-parse HEAD)
  g "$T/work" push -q origin HEAD:refs/heads/ci/upstream-sync
  g "$T/work" switch -q master
  upstream_commit "two" "echo two > b.txt"
  run_sync
  [ "$RC" = 0 ] || { cat "$T/out"; fail "exit $RC, expected 0"; }
  [ "$(branch)" = "$fixc" ] || fail "the person's commit was overwritten by a rebuild"
  expect_out "upstream-sync: needs-person:"
  grep -qF "$fixc" "$T/gh/issue.body" 2>/dev/null || fail "the issue does not name the person's commit"
}

t_unguarded_upstream_workflow() {
  upstream_commit "new workflow" "workflow .github/workflows/new.yml 0"
  for allow in 0 1; do
    run_sync ALLOW_WORKFLOW_CHANGES=$allow
    [ "$RC" = 0 ] || { cat "$T/out"; fail "exit $RC, expected 0"; }
    expect_out "upstream-sync: needs-person:"
    grep -q "unguarded" "$T/gh/issue.title" || fail "the issue title does not say unguarded: $(cat "$T/gh/issue.title")"
    grep -q "new.yml: job 'build'" "$T/gh/issue.body" || fail "the issue does not name new.yml's job"
    expect_no_branch
    expect_no_call "pr create|workflow run"
  done
}

t_guarded_upstream_workflow_change() {
  upstream_commit "new guarded workflow" "workflow .github/workflows/new.yml 1"
  run_sync
  [ "$RC" = 0 ] || { cat "$T/out"; fail "exit $RC, expected 0"; }
  expect_out "upstream-sync: needs-person:"
  grep -qF "\`.github/workflows/new.yml\`" "$T/gh/issue.body" || fail "the issue does not list new.yml"
  expect_no_branch
  run_sync ALLOW_WORKFLOW_CHANGES=1
  expect_out "upstream-sync: pr-opened:"
  [ "$(cat "$T/gh/issue.state")" = closed ] || fail "the issue was not closed once the PR opened"
}

t_failed_fetch() {
  upstream_commit "one" "echo one > a.txt"
  UPSTREAM_URL=$T/no-such-repo run_sync
  [ "$RC" != 0 ] || { cat "$T/out"; fail "a failed fetch exited 0"; }
  ! grep -q "no-changes" "$T/out" || fail "a failed fetch was reported as no changes"
  expect_out "upstream-sync: error: cannot fetch master from $T/no-such-repo"
  [ ! -s "$T/gh/calls" ] || fail "gh was called after a failed fetch"
}

t_api_failure() {
  upstream_commit "one" "echo one > a.txt"
  run_sync FAKE_GH_FAIL=pr-list
  [ "$RC" != 0 ] || { cat "$T/out"; fail "a gh failure exited 0"; }
  expect_out "upstream-sync: error: cannot list the PRs of ci/upstream-sync"
  expect_no_branch
  # the repository read (Issues on or off) failing is a failure too, never "no issues"
  run_sync FAKE_GH_FAIL=repo
  [ "$RC" != 0 ] || { cat "$T/out"; fail "a failed repository read exited 0"; }
  expect_out "upstream-sync: error: cannot read txehq/OpenClash from the GitHub API"
  expect_no_branch
}

t_dispatch_failure() {
  upstream_commit "one" "echo one > a.txt"
  run_sync FAKE_GH_FAIL=workflow-run
  [ "$RC" != 0 ] || { cat "$T/out"; fail "a failed dispatch exited 0"; }
  expect_out "upstream-sync: error: gh workflow run txe_package.yml failed"
  expect_no_call "pr create"
}

t_pr_create_not_permitted() {
  upstream_commit "one" "echo one > a.txt"
  run_sync FAKE_GH_FAIL=pr-create-not-permitted
  [ "$RC" = 0 ] || { cat "$T/out"; fail "exit $RC, expected 0"; }
  expect_out "upstream-sync: needs-person:"
  branch >/dev/null || fail "the branch was not pushed"
  grep -qF "compare/master...ci/upstream-sync?expand=1" "$T/gh/issue.body" || fail "the issue lacks the link to open the PR"
}

# --- the guard check ------------------------------------------------------------------------

guard_check() { python3 "$SCRIPTS/check-workflow-guards.py" "$1" >"$T/out" 2>&1; RC=$?; }
wf() {   # wf <name> <yaml>
  mkdir -p "$T/wf"; printf '%s\n' "$2" >"$T/wf/$1"
}

t_guard_repo_workflows_pass() {
  guard_check "$REPO_ROOT/.github/workflows"
  [ "$RC" = 0 ] || { cat "$T/out"; fail "this repository's workflows fail the check"; }
  expect_out "every job guarded"
}

t_guard_unguarded_job_fails() {
  wf a.yml $'on: push\njobs:\n  ok:\n    if: github.repository == \'vernesong/OpenClash\'\n    runs-on: x\n    steps: [{run: a}]\n  bad:\n    runs-on: x\n    steps: [{run: a}]'
  guard_check "$T/wf"
  [ "$RC" = 1 ] || { cat "$T/out"; fail "exit $RC, expected 1"; }
  expect_out "a.yml: job 'bad'"
  ! grep -q "job 'ok'" "$T/out" || fail "the guarded job was reported"
}

t_guard_or_is_not_a_guard() {
  wf a.yml $'on: push\njobs:\n  j:\n    if: github.repository == \'vernesong/OpenClash\' || github.event_name == \'push\'\n    runs-on: x\n    steps: [{run: a}]'
  guard_check "$T/wf"
  [ "$RC" = 1 ] || { cat "$T/out"; fail "a guard joined by || passed"; }
}

t_guard_other_repo_is_not_a_guard() {
  wf a.yml $'on: push\njobs:\n  j:\n    if: github.repository != \'vernesong/OpenClash\'\n    runs-on: x\n    steps: [{run: a}]'
  guard_check "$T/wf"
  [ "$RC" = 1 ] || { cat "$T/out"; fail "a negated guard passed"; }
}

t_guard_forms_that_pass() {
  wf a.yml $'on: push\njobs:\n  a:\n    if: ${{ github.event_name == \'push\' && (github.repository == "vernesong/OpenClash") }}\n    runs-on: x\n    steps: [{run: a}]\n  b:\n    needs: a\n    if: needs.a.outputs.x != \'1\'\n    runs-on: x\n    steps: [{run: a}]\n  c:\n    needs: [a, b]\n    runs-on: x\n    steps: [{run: a}]'
  wf txe_package.yml $'on: push\njobs:\n  ours:\n    runs-on: x\n    steps: [{run: a}]'
  guard_check "$T/wf"
  [ "$RC" = 0 ] || { cat "$T/out"; fail "guarded jobs (direct, through needs) or our own file failed"; }
}

t_guard_always_needs_its_own_guard() {
  wf a.yml $'on: push\njobs:\n  a:\n    if: github.repository == \'vernesong/OpenClash\'\n    runs-on: x\n    steps: [{run: a}]\n  b:\n    needs: a\n    if: always()\n    runs-on: x\n    steps: [{run: a}]'
  guard_check "$T/wf"
  [ "$RC" = 1 ] || { cat "$T/out"; fail "an always() job without its own guard passed"; }
  expect_out "job 'b'"
}

t_guard_status_functions_any_case() {
  local fn
  # shellcheck disable=SC2016  # ${{ }} is a GitHub expression, kept literal
  for fn in 'ALWAYS()' 'success()' '${{ !Cancelled() }}'; do
    rm -rf "$T/wf"
    wf a.yml "on: push
jobs:
  a:
    if: github.repository == 'vernesong/OpenClash'
    runs-on: x
    steps: [{run: a}]
  b:
    needs: a
    if: $fn
    runs-on: x
    steps: [{run: a}]"
    guard_check "$T/wf"
    [ "$RC" = 1 ] || { cat "$T/out"; fail "a job with if: $fn and no guard of its own passed"; }
  done
}

t_guard_split_expressions_are_not_a_guard() {
  wf a.yml $'on: push\njobs:\n  j:\n    if: ${{ always() }} && ${{ github.repository == \'vernesong/OpenClash\' }}\n    runs-on: x\n    steps: [{run: a}]'
  guard_check "$T/wf"
  [ "$RC" = 1 ] || { cat "$T/out"; fail "two \${{ }} expressions in one if: passed"; }
  # text outside the one expression makes the value a string template, which is always true
  rm -rf "$T/wf"
  wf a.yml $'on: push\njobs:\n  j:\n    if: " ${{ github.repository == \'vernesong/OpenClash\' }}"\n    runs-on: x\n    steps: [{run: a}]'
  guard_check "$T/wf"
  [ "$RC" = 1 ] || { cat "$T/out"; fail "a guard with a leading space passed"; }
  rm -rf "$T/wf"
  wf a.yml $'on: push\njobs:\n  j:\n    if: |\n      ${{ github.repository == \'vernesong/OpenClash\' }}\n    runs-on: x\n    steps: [{run: a}]'
  guard_check "$T/wf"
  [ "$RC" = 1 ] || { cat "$T/out"; fail "a guard in a block scalar (trailing newline) passed"; }
}

t_guard_new_file_and_bad_yaml() {
  wf new.yaml $'on: push\njobs:\n  j:\n    runs-on: x\n    steps: [{run: a}]'
  guard_check "$T/wf"
  [ "$RC" = 1 ] || { cat "$T/out"; fail "a new unguarded .yaml file passed"; }
  wf broken.yml $'jobs: [unclosed'
  guard_check "$T/wf"
  [ "$RC" = 2 ] || { cat "$T/out"; fail "an unreadable workflow: exit $RC, expected 2"; }
}

ALL=$(declare -F | awk '{print $3}' | grep '^t_')
SELECTED=${*:-$ALL}
pass=0 failed=0
for TEST in $SELECTED; do
  if (setup && "$TEST"); then
    echo "PASS $TEST"; pass=$((pass + 1))
  else
    failed=$((failed + 1))
  fi
done
echo "upstream-sync tests: $pass passed, $failed failed"
[ "$failed" = 0 ]
