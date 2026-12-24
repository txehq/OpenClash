#!/usr/bin/env bash
# Merge vernesong/OpenClash master into this fork, as one PR a person reviews (TXE-12070).
# Run by .github/workflows/txe_upstream_sync.yml, weekly and by hand; it also runs from a
# clone on a person's machine (docs/upstream-sync.md). Nothing here merges into master,
# tags or releases.
#
# Outcomes, each printed on the last line as "upstream-sync: <outcome>: ...":
#   no-changes      master already contains upstream master; nothing is written. Exit 0.
#   pr-opened       the merge is pushed to $SYNC_BRANCH and a PR is opened. Exit 0.
#   pr-updated      the same, and the open PR's title and body are updated. Exit 0.
#   pr-current      the open PR's branch already holds this upstream and master (a person
#                   may have resolved a conflict there): left as it is. Exit 0.
#   needs-person    nothing unsafe is pushed, and the reason says what a person must do: the
#                   merge conflicts (CONFLICTED), an upstream workflow lacks the guard,
#                   upstream changed .github/workflows (the Actions token may not push those),
#                   the branch holds commits the sync did not push (a rebuild would lose
#                   them), or Actions may not open PRs in this repository.
#                   With Issues on: one issue holds the reason. Exit 0.
#                   With Issues off: the reason is in the log and the job summary. Exit 1, so
#                   that the run is red and seen.
# Any git fetch, push or GitHub API failure exits non-zero: it is never reported as
# "no changes".
#
# Settings (environment):
#   REPO            the fork, named by every gh call (-R, or the API path) (default txehq/OpenClash)
#   UPSTREAM_URL    upstream's git URL (default https://github.com/vernesong/OpenClash.git)
#   UPSTREAM_WEB    upstream's web URL, for links (default https://github.com/vernesong/OpenClash)
#   UPSTREAM_BRANCH (default master)   BASE_BRANCH (default master)
#   SYNC_BRANCH     the PR's branch (default ci/upstream-sync)
#   ORIGIN          the fork's git remote (default origin)
#   GH              the gh binary (default gh)
#   DISPATCH        1: start txe_package.yml and txe_workflow_guard.yml on the PR branch
#                   (default 1). Runs started with GITHUB_TOKEN by a push or a PR do not
#                   start workflows; a workflow_dispatch does.
#   ALLOW_WORKFLOW_CHANGES  1: push even when upstream changed .github/workflows. Only for a
#                   person whose own credentials may push workflow files (default 0).
#   SYNC_GIT_NAME, SYNC_GIT_EMAIL  author of the merge commit
#   ISSUE_AUTHOR    who opens the sync issue, so only that one is updated or closed
#                   (default app/github-actions; a person running it by hand: their login)
#
# Upstream-controlled text (file names, the Makefile's version) is validated, or written only
# to files that gh sends as a body (--body-file, or JSON built by jq); none of it is evaluated.
# Needs git, python3 with yq (the guard check), jq and gh.
set -euo pipefail

REPO=${REPO:-txehq/OpenClash}
UPSTREAM_URL=${UPSTREAM_URL:-https://github.com/vernesong/OpenClash.git}
UPSTREAM_WEB=${UPSTREAM_WEB:-https://github.com/vernesong/OpenClash}
UPSTREAM_BRANCH=${UPSTREAM_BRANCH:-master}
BASE_BRANCH=${BASE_BRANCH:-master}
SYNC_BRANCH=${SYNC_BRANCH:-ci/upstream-sync}
ORIGIN=${ORIGIN:-origin}
GH=${GH:-gh}
DISPATCH=${DISPATCH:-1}
ALLOW_WORKFLOW_CHANGES=${ALLOW_WORKFLOW_CHANGES:-0}
SYNC_GIT_NAME=${SYNC_GIT_NAME:-txe upstream sync}
SYNC_GIT_EMAIL=${SYNC_GIT_EMAIL:-41898282+github-actions[bot]@users.noreply.github.com}
ISSUE_AUTHOR=${ISSUE_AUTHOR:-app/github-actions}

SCRIPT_DIR=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
GUARD_CHECK="$SCRIPT_DIR/check-workflow-guards.py"
MAKEFILE=luci-app-openclash/Makefile
ISSUE_PREFIX="Upstream sync"
UP_REF=refs/txe-upstream-sync/upstream
SYNC_REF=refs/txe-upstream-sync/branch
WEB="https://github.com/$REPO"

die() { echo "upstream-sync: error: $*" >&2; exit 1; }
log() { echo "upstream-sync: $*"; }
summary() { if [ -n "${GITHUB_STEP_SUMMARY:-}" ]; then printf '%s\n' "$*" >>"$GITHUB_STEP_SUMMARY"; fi; }
finish() { log "$1: $2"; summary "**$1**: $2"; exit 0; }
is_sha() { [[ $1 =~ ^[0-9a-f]{40}$ ]]; }

TMP=$(mktemp -d)
WT=""
# shellcheck disable=SC2329  # run by the EXIT trap
cleanup() {
  if [ -n "$WT" ]; then git worktree remove --force "$WT" >/dev/null 2>&1 || true; fi
  rm -rf "$TMP"
}
trap cleanup EXIT

git rev-parse --git-dir >/dev/null 2>&1 || die "not inside a git repository"
[ -f "$GUARD_CHECK" ] || die "missing $GUARD_CHECK"
command -v jq >/dev/null || die "jq is needed"

# --- 1. Read both sides. A failure here fails the run. --------------------------------------
git fetch --no-tags "$ORIGIN" "+refs/heads/$BASE_BRANCH:refs/remotes/$ORIGIN/$BASE_BRANCH" \
  || die "cannot fetch $BASE_BRANCH from $ORIGIN"
git fetch --no-tags "$UPSTREAM_URL" "+refs/heads/$UPSTREAM_BRANCH:$UP_REF" \
  || die "cannot fetch $UPSTREAM_BRANCH from $UPSTREAM_URL"
BASE=$(git rev-parse --verify "refs/remotes/$ORIGIN/$BASE_BRANCH^{commit}")
UP=$(git rev-parse --verify "$UP_REF^{commit}")
if ! is_sha "$BASE" || ! is_sha "$UP"; then die "unexpected commit ids"; fi
SHORT=${UP:0:8}

UP_VERSION=$(git show "$UP:$MAKEFILE" 2>/dev/null | sed -n 's/^PKG_VERSION:=//p' | head -n 1)
if ! [[ $UP_VERSION =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
  log "upstream's $MAKEFILE has no plain x.y.z PKG_VERSION; it is reported as unknown"
  UP_VERSION=unknown
fi
UP_LABEL="vernesong/OpenClash $UP_VERSION ($SHORT)"

if git merge-base --is-ancestor "$UP" "$BASE"; then
  finish no-changes "$BASE_BRANCH already contains upstream $UPSTREAM_BRANCH, $UP_LABEL"
fi

LAST=$(git merge-base "$BASE" "$UP") || die "$BASE_BRANCH and upstream share no history"
COUNT=$(git rev-list --count "$LAST..$UP")
COMPARE="$UPSTREAM_WEB/compare/$LAST...$UP"
log "upstream $UPSTREAM_BRANCH is $COUNT commit(s) past our last merge of it (${LAST:0:8}): $UP_LABEL"

# --- 2. GitHub state: Issues on or off, the sync PR, the sync issue. -----------------------
# Issues may be off (they are on txehq/OpenClash, 2026-12-24): then every gh issue command
# fails, so the setting is read once and no issue call is made. Only a failed read is fatal.
HAS_ISSUES=$("$GH" api "repos/$REPO" --jq .has_issues) || die "cannot read $REPO from the GitHub API"
case $HAS_ISSUES in true | false) ;; *) die "unexpected has_issues: $HAS_ISSUES" ;; esac

# The newest PR from this repository's own branch (a fork may name its branch the same), as
# "<number> <open|closed> <the head the sync last pushed, from the marker in the PR body>".
MARK=upstream-sync-head
PRLINE=$("$GH" api \
  "repos/$REPO/pulls?state=all&head=${REPO%%/*}:$SYNC_BRANCH&base=$BASE_BRANCH&sort=created&direction=desc&per_page=20" \
  --jq "[.[] | select(.head.repo.full_name == \"$REPO\")][0] // empty
    | \"\\(.number) \\(.state) \\(((.body // \"\") | capture(\"<!-- $MARK: (?<h>[0-9a-f]{40}) -->\") | .h) // \"none\")\"") \
  || die "cannot list the PRs of $SYNC_BRANCH"
PR="" RECORDED=none
if [ -n "$PRLINE" ]; then
  read -r pr_n pr_state pr_rec <<<"$PRLINE"
  [[ $pr_n =~ ^[0-9]+$ && ($pr_state == open || $pr_state == closed) ]] \
    && [[ $pr_rec == none || $pr_rec =~ ^[0-9a-f]{40}$ ]] || die "unexpected PR answer: $PRLINE"
  if [ "$pr_state" = open ]; then PR=$pr_n; fi
  RECORDED=$pr_rec
fi

# Only an issue the sync opened (anyone may open an issue with the same title).
ISSUE=""
if [ "$HAS_ISSUES" = true ]; then
  ISSUE=$("$GH" issue list -R "$REPO" --state open --limit 200 --author "$ISSUE_AUTHOR" --json number,title \
    --jq "[.[] | select(.title | startswith(\"$ISSUE_PREFIX\"))][0].number // empty") \
    || die "gh issue list failed"
  [[ -z $ISSUE || $ISSUE =~ ^[0-9]+$ ]] || die "unexpected issue number"
fi

# Upstream text in a markdown list: printable characters only, each name in a code span.
# shellcheck disable=SC2016  # the backticks are markdown, not an expansion
md_list() { LC_ALL=C tr -cd '[:print:]\n' | sed 's/`//g; s/.*/- `&`/'; }

issue() {   # issue <title> <body-file>: open the one sync issue, or update it
  if [ -n "$ISSUE" ]; then
    "$GH" issue edit "$ISSUE" -R "$REPO" --title "$1" --body-file "$2" >/dev/null \
      || die "gh issue edit failed"
    log "updated issue #$ISSUE"
  else
    "$GH" issue create -R "$REPO" --title "$1" --body-file "$2" >/dev/null \
      || die "gh issue create failed"
    log "opened an issue"
  fi
}

close_issue() {
  [ -n "$ISSUE" ] || return 0
  "$GH" issue close "$ISSUE" -R "$REPO" \
    --comment "Superseded: the sync of $UP_LABEL reached a PR without a person's help." \
    >/dev/null || die "gh issue close failed"
  log "closed issue #$ISSUE"
}

needs_person() {   # needs_person <title> <reason paragraph file>
  local body="$TMP/issue.md"
  {
    echo "The weekly upstream sync (TXE-12070) could not open a PR by itself."
    echo
    echo "- Upstream: $UP_LABEL, \`$UP\`"
    echo "- Our last merge of upstream: \`$LAST\`"
    echo "- Upstream's changes since then ($COUNT commits): $COMPARE"
    if [ -n "$PR" ]; then
      echo "- The open sync PR #$PR is behind this upstream commit."
    fi
    echo
    cat "$2"
    echo
    echo "How to do the sync by hand: docs/upstream-sync.md."
    if [ "$HAS_ISSUES" = true ]; then
      echo "This issue is updated by each run and closed by the first run that opens or updates"
      echo "the PR by itself."
    fi
  } >"$body"
  if [ "$HAS_ISSUES" = true ]; then
    issue "$1" "$body"
    if [ -n "${GITHUB_ACTIONS:-}" ]; then echo "::warning::upstream sync needs a person: $1"; fi
    finish needs-person "$1"
  fi
  # Issues are off: this run is the report, so it fails, with the whole reason in the log and
  # the job summary.
  local off="Issues are off in $REPO, so no issue was opened: this failed run is the report."
  echo "## $1"
  echo
  echo "$off"
  echo
  cat "$body"
  if [ -n "${GITHUB_STEP_SUMMARY:-}" ]; then
    { echo "## $1"; echo; echo "$off"; echo; cat "$body"; } >>"$GITHUB_STEP_SUMMARY"
  fi
  if [ -n "${GITHUB_ACTIONS:-}" ]; then echo "::error::upstream sync needs a person: $1 ($off)"; fi
  log "needs-person: $1 (Issues are off: the reason is above and in the job summary)"
  exit 1
}

# --- 3. The open PR's branch may already hold this upstream (a person resolved a conflict
# there, or an earlier run pushed it): then it is left as it is.
OLD=""
rc=0
git ls-remote --exit-code "$ORIGIN" "refs/heads/$SYNC_BRANCH" >/dev/null || rc=$?
if [ "$rc" = 0 ]; then
  git fetch --no-tags "$ORIGIN" "+refs/heads/$SYNC_BRANCH:$SYNC_REF" \
    || die "cannot fetch $SYNC_BRANCH from $ORIGIN"
  OLD=$(git rev-parse --verify "$SYNC_REF^{commit}")
elif [ "$rc" != 2 ]; then
  die "cannot read $SYNC_BRANCH from $ORIGIN"
fi
if [ -n "$PR" ] && [ -n "$OLD" ] && git merge-base --is-ancestor "$UP" "$OLD" \
  && git merge-base --is-ancestor "$BASE" "$OLD"; then
  WT="$TMP/wt"
  git worktree add --quiet --detach "$WT" "$OLD"
  python3 "$GUARD_CHECK" "$WT/.github/workflows" \
    || die "the branch of PR #$PR has an unguarded upstream workflow (above); fix it on $SYNC_BRANCH"
  close_issue
  finish pr-current "#$PR (${OLD:0:8}) already holds $UP_LABEL and $BASE_BRANCH; left as it is"
fi

# Commits on the branch that the sync did not push are never overwritten. The sync records
# the head it pushed in its PR's body (<!-- upstream-sync-head: <sha> -->), so a branch head
# that is anything else, and not already in master, holds someone else's commits. The author
# name is not used: a person may commit under the sync's name.
if [ -n "$OLD" ] && [ "$OLD" != "$RECORDED" ] && ! git merge-base --is-ancestor "$OLD" "$BASE"; then
  if [ "$RECORDED" != none ] && git merge-base --is-ancestor "$RECORDED" "$OLD"; then
    git log --format='%H %an: %s' "$RECORDED..$OLD" >"$TMP/foreign"
  else
    git log --format='%H %an: %s' "$OLD" --not "$BASE" "$UP" >"$TMP/foreign"
  fi
  {
    echo "**\`$SYNC_BRANCH\` holds commits this sync did not push**, and rebuilding the branch for"
    echo "the new upstream or master would lose them:"
    echo
    md_list <"$TMP/foreign"
    echo
    echo "Nothing was pushed. Merge the new upstream and \`$BASE_BRANCH\` into the branch by hand"
    echo "(docs/upstream-sync.md), or, if those commits are not needed, delete the branch; the"
    echo "next run then rebuilds it."
  } >"$TMP/reason.md"
  needs_person "$ISSUE_PREFIX needs a person: commits on $SYNC_BRANCH would be lost ($UP_LABEL)" "$TMP/reason.md"
fi

# --- 4. Merge in a throwaway worktree. ------------------------------------------------------
WT="$TMP/wt"
git worktree add --quiet --detach "$WT" "$BASE"
gitwt() { git -C "$WT" -c user.name="$SYNC_GIT_NAME" -c user.email="$SYNC_GIT_EMAIL" "$@"; }
MSG="Merge upstream $UP_LABEL into $BASE_BRANCH

Upstream's changes: $COMPARE
Made by .github/scripts/upstream-sync.sh (TXE-12070)."

VERSION_NOTE=""
if ! gitwt merge --no-ff --no-edit -m "$MSG" "$UP" >"$TMP/merge.log" 2>&1; then
  gitwt diff --name-only --diff-filter=U >"$TMP/conflicts"
  [ -s "$TMP/conflicts" ] || { cat "$TMP/merge.log" >&2; die "git merge failed without a conflict"; }
  # The one conflict every upstream release makes: both sides changed PKG_VERSION. Resolve
  # it as docs/releases.md says (<upstream version>_p1), and only when that is all there is.
  if grep -qxF "$MAKEFILE" "$TMP/conflicts" && [ "$UP_VERSION" != unknown ] \
    && awk -v v="PKG_VERSION:=${UP_VERSION}_p1" '
      /^<<<<<<< / { inb=1; next }
      inb && /^(=======|\|\|\|\|\|\|\| )/ { next }
      inb && /^>>>>>>> / { inb=0; print v; next }
      inb && !/^PKG_VERSION:=/ { bad=1 }
      inb { next }
      { print }
      END { exit bad }' "$WT/$MAKEFILE" >"$TMP/Makefile.resolved"; then
    cp "$TMP/Makefile.resolved" "$WT/$MAKEFILE"
    gitwt add "$MAKEFILE"
    grep -vxF "$MAKEFILE" "$TMP/conflicts" >"$TMP/conflicts.left" || true
    mv "$TMP/conflicts.left" "$TMP/conflicts"
    VERSION_NOTE="PKG_VERSION set to ${UP_VERSION}_p1 (both sides had changed it; docs/releases.md)."
  fi
  if [ -s "$TMP/conflicts" ]; then
    gitwt merge --abort
    {
      echo "**CONFLICTED.** Merging upstream into \`$BASE_BRANCH\` conflicts in these files:"
      echo
      md_list <"$TMP/conflicts"
      echo
      echo "Nothing was pushed. Merge upstream by hand, resolve these files, keep this fork's"
      echo "changes (docs/releases.md, the multi-instance work), and open the PR from"
      echo "\`$SYNC_BRANCH\`."
    } >"$TMP/reason.md"
    needs_person "$ISSUE_PREFIX CONFLICTED: $UP_LABEL" "$TMP/reason.md"
  fi
  gitwt commit --quiet --no-edit -m "$MSG"
fi
MERGE=$(git -C "$WT" rev-parse HEAD)

# After a clean merge of a new upstream version, the version is still upstream's: add _p1.
CUR_VERSION=$(sed -n 's/^PKG_VERSION:=//p' "$WT/$MAKEFILE" | head -n 1)
if [ "$UP_VERSION" != unknown ] && [ "$CUR_VERSION" = "$UP_VERSION" ]; then
  sed -i.bak "s/^PKG_VERSION:=.*/PKG_VERSION:=${UP_VERSION}_p1/" "$WT/$MAKEFILE"
  rm -f "$WT/$MAKEFILE.bak"
  gitwt commit --quiet -m "luci-app-openclash: version ${UP_VERSION}_p1 after the upstream merge" \
    -m "docs/releases.md: <upstream version>_p<n>. (TXE-12070)" -- "$MAKEFILE"
  MERGE=$(git -C "$WT" rev-parse HEAD)
  VERSION_NOTE="PKG_VERSION set to ${UP_VERSION}_p1 (docs/releases.md)."
fi

# --- 5. Workflow checks, before anything is pushed. -----------------------------------------
# An unguarded upstream workflow on the PR branch would run in this fork (on push, or on the
# PR itself), so it is never pushed.
if ! python3 "$GUARD_CHECK" "$WT/.github/workflows" >"$TMP/guard.log" 2>&1; then
  sed "s#$WT/##g" "$TMP/guard.log" >"$TMP/guard.txt"
  {
    echo "**An upstream workflow is not guarded.** After the merge, \`.github/scripts/check-workflow-guards.py\`"
    echo "reports:"
    echo
    md_list <"$TMP/guard.txt"
    echo
    echo "Nothing was pushed: on the PR branch such a workflow would run in this fork. Merge"
    echo "by hand, add \`if: github.repository == 'vernesong/OpenClash'\` to each job named,"
    echo "run the check, and open the PR."
  } >"$TMP/reason.md"
  needs_person "$ISSUE_PREFIX needs a person: unguarded upstream workflow in $UP_LABEL" "$TMP/reason.md"
fi
git diff --name-only "$LAST" "$UP" -- .github/workflows >"$TMP/wfchanges"
if [ -s "$TMP/wfchanges" ] && [ "$ALLOW_WORKFLOW_CHANGES" != 1 ]; then
  {
    echo "**Upstream changed workflow files**, and GitHub refuses a push that changes"
    echo "\`.github/workflows\` from the Actions token (it has no \`workflows\` permission):"
    echo
    md_list <"$TMP/wfchanges"
    echo
    echo "Every job of those files passes the guard check after the merge. A person runs"
    echo "\`ALLOW_WORKFLOW_CHANGES=1 bash .github/scripts/upstream-sync.sh\` from a clone,"
    echo "with their own \`gh\` login, which pushes \`$SYNC_BRANCH\` and opens the PR."
  } >"$TMP/reason.md"
  needs_person "$ISSUE_PREFIX needs a person: upstream workflow changes in $UP_LABEL" "$TMP/reason.md"
fi

# --- 6. Push the branch. --------------------------------------------------------------------
# The branch is rebuilt from the current master and upstream; the lease refuses the push if
# someone moved the branch since it was read in step 3.
git push --quiet --force-with-lease="refs/heads/$SYNC_BRANCH:$OLD" "$ORIGIN" \
  "$MERGE:refs/heads/$SYNC_BRANCH" || die "git push to $ORIGIN $SYNC_BRANCH failed"
log "pushed $SYNC_BRANCH at ${MERGE:0:8}"

# --- 7. Start the checks a GITHUB_TOKEN push does not start. --------------------------------
RUNS="not started (DISPATCH=0): start TXE Package and TXE Workflow Guard on \`$SYNC_BRANCH\` by hand"
if [ "$DISPATCH" = 1 ]; then
  for wf in txe_package.yml txe_workflow_guard.yml; do
    "$GH" workflow run "$wf" -R "$REPO" --ref "$SYNC_BRANCH" >/dev/null \
      || die "gh workflow run $wf failed"
  done
  RUNS="started by this sync on \`$SYNC_BRANCH\` at \`${MERGE:0:8}\`:"
  RUNS="$RUNS [TXE Package]($WEB/actions/workflows/txe_package.yml?query=branch%3A$SYNC_BRANCH),"
  RUNS="$RUNS [TXE Workflow Guard]($WEB/actions/workflows/txe_workflow_guard.yml?query=branch%3A$SYNC_BRANCH)"
fi

# --- 8. Open or update the one PR. ----------------------------------------------------------
TITLE="Upstream sync: $UP_LABEL"
BODY="$TMP/pr.md"
{
  echo "Merges upstream \`vernesong/OpenClash\` \`$UPSTREAM_BRANCH\` into \`$BASE_BRANCH\` (TXE-12070)."
  echo "This PR is opened and updated by \`.github/workflows/txe_upstream_sync.yml\`; nothing"
  echo "merges, tags or releases automatically."
  echo
  echo "- Upstream version: **$UP_VERSION**, commit \`$UP\`"
  echo "- Our last merge of upstream: \`$LAST\`"
  echo "- Upstream's changes ($COUNT commits): $COMPARE"
  echo "- Branch head: \`$MERGE\`"
  echo "<!-- $MARK: $MERGE -->"
  if [ -n "$VERSION_NOTE" ]; then echo "- $VERSION_NOTE"; fi
  echo "- Workflow guard check on the merged tree: passed"
  echo "- Checks: $RUNS"
  echo
  echo "Before merging (a person, or a worker a person assigns):"
  echo
  echo "- [ ] TXE Package built the ipk and the apk for the branch head above."
  echo "- [ ] TXE Workflow Guard passed for the branch head above."
  echo "- [ ] The VM suite in luci-app-openclash/tests passed on a fresh OpenWrt VM with the"
  echo "      package built from this branch; the result is posted on this PR."
  echo "- [ ] Upstream's changes were read for anything that touches this fork's changes (the"
  echo "      init script, the firewall code, the updater, docs/releases.md)."
  echo "- [ ] After the merge, a person tags the release as docs/releases.md says."
  echo
  echo "When the bot updates this branch, GitHub starts no \`pull_request\` run for it (events"
  echo "made with the Actions token start no workflows); the checks above are started by"
  echo "\`workflow_dispatch\`. A push by a person starts the PR checks as usual."
} >"$BODY"

# PRs through the REST API, which the Actions token's pull-requests: write covers.
if [ -n "$PR" ]; then
  jq -n --arg title "$TITLE" --rawfile body "$BODY" '{title: $title, body: $body}' \
    | "$GH" api -X PATCH "repos/$REPO/pulls/$PR" --input - --jq .number >/dev/null \
    || die "updating PR #$PR failed"
  close_issue
  finish pr-updated "#$PR now merges $UP_LABEL"
fi

if ! jq -n --arg title "$TITLE" --rawfile body "$BODY" --arg head "$SYNC_BRANCH" --arg base "$BASE_BRANCH" \
  '{title: $title, body: $body, head: $head, base: $base}' \
  | "$GH" api -X POST "repos/$REPO/pulls" --input - --jq .html_url >"$TMP/create.out" 2>"$TMP/create.err"; then
  cat "$TMP/create.err" >&2
  if grep -qi "not permitted to create or approve pull requests" "$TMP/create.err"; then
    {
      echo "**Actions may not open PRs in this repository** (the setting \"Allow GitHub Actions"
      echo "to create and approve pull requests\" is off). The merge is pushed to"
      echo "\`$SYNC_BRANCH\` at \`$MERGE\`, and the checks were started on it."
      echo
      echo "Open the PR: $WEB/compare/$BASE_BRANCH...$SYNC_BRANCH?expand=1"
      echo "The next run updates that PR's title and body."
    } >"$TMP/reason.md"
    needs_person "$ISSUE_PREFIX needs a person: open the PR for $UP_LABEL" "$TMP/reason.md"
  fi
  die "opening the PR failed"
fi
close_issue
finish pr-opened "$(tr -d '\n' <"$TMP/create.out") merges $UP_LABEL"
