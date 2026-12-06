#!/usr/bin/env bash
# Branch-name sanity check.
#
# `<type>/<short-description>` is an invariant here, not a creation-time choice
# (CLAUDE.md → .claude/agent-standards/docs/Topics/VCS.md), and tooling happily
# drops you onto names like `claude/<slug>`. This is the mechanical enforcement:
# `make lint-branch` in the pre-commit gate, and a step in CI's lint job.
#
#   scripts/lint-branch-name.sh                 # the checked-out branch
#   scripts/lint-branch-name.sh feature/thing   # a name (CI passes github.head_ref)
#
# Exit 0 = acceptable, 1 = rejected with a suggested rename.
set -euo pipefail

VALID_RE='^(feature|fix|docs|chore)/[a-z0-9]+(-[a-z0-9]+)*$'

# Branches nobody hand-names, and so nobody can rename: the trunk itself, and
# Renovate's dependency branches (`renovate/<package>-<range>`, dots and all —
# they come from Grey.ooo/renovate-config, not from anyone working here).
EXEMPT_RE='^(main|renovate/.+)$'

BRANCH=${1:-}
if [ -z "$BRANCH" ]; then
    BRANCH=$(git rev-parse --abbrev-ref HEAD 2>/dev/null || true)
    if [ -z "$BRANCH" ] || [ "$BRANCH" = HEAD ]; then
        # Detached HEAD (or not a repo at all) — there is no branch name to
        # judge, and that isn't a *badly* named branch. Say so and pass.
        echo "branch-name: no branch checked out (detached HEAD) — nothing to check"
        exit 0
    fi
fi

# `act` has no real pull_request context to build one from, so it renders the
# merge ref with an unset PR number and hands over the literal `%!f(<nil>)/merge`
# — Go's formatter reporting a nil where `refs/pull/%d/merge` wanted an int.
# Judging that is judging act's placeholder, not anyone's branch, and it fails
# the whole `lint` job before a single real check runs. Guarded on ACT, which
# act sets and no runner does; on the forge the name always arrives intact.
#
# Nothing is lost by skipping it here: this check reads a *name*, not the tree,
# so the host answers it correctly and instantly, which is what `make
# lint-branch` in the pre-commit gate already does.
if [ -n "${ACT:-}" ] && { [ -z "$BRANCH" ] || case $BRANCH in *'%!'*) true ;; *) false ;; esac; }; then
    echo "branch-name: act supplied no usable branch name ('${BRANCH}') — skipping."
    echo "             Run 'make lint-branch' on the host, where git can answer."
    exit 0
fi

if printf '%s' "$BRANCH" | grep -Eq "$EXEMPT_RE"; then
    echo "branch-name: '$BRANCH' — exempt"
    exit 0
fi

if printf '%s' "$BRANCH" | grep -Eq "$VALID_RE"; then
    echo "branch-name: '$BRANCH' — ok"
    exit 0
fi

# Lowercase, collapse anything non-alphanumeric to single dashes, trim the ends.
slugify() {
    printf '%s' "$1" \
        | tr '[:upper:]' '[:lower:]' \
        | sed -e 's/[^a-z0-9]\{1,\}/-/g' -e 's/^-\{1,\}//' -e 's/-\{1,\}$//'
}

# Same word list the WorktreeCreate hook infers from (scripts/worktree/create.sh)
# — a branch renamed by hand should land on the name the hook would have picked.
infer_type() {
    case $1 in
        *fix*|*bug*|*broken*|*repair*|*regression*) printf 'fix' ;;
        *doc*|*readme*|*guide*)                     printf 'docs' ;;
        *chore*|*bump*|*upgrade*|*dep*|*lint*|*cleanup*|*tidy*) printf 'chore' ;;
        *)                                          printf 'feature' ;;
    esac
}

# Keep a leading type if there already is a usable one (`Feature/Thing`,
# `fix-thing`); otherwise infer one and treat the whole name as the description.
case $(printf '%s' "$BRANCH" | tr '[:upper:]' '[:lower:]') in
    feature/*|fix/*|docs/*|chore/*) TYPE=${BRANCH%%/*}; DESC=${BRANCH#*/} ;;
    feature-*|fix-*|docs-*|chore-*) TYPE=${BRANCH%%-*}; DESC=${BRANCH#*-} ;;
    */*)                            TYPE=''; DESC=${BRANCH#*/} ;;
    *)                              TYPE=''; DESC=$BRANCH ;;
esac
DESC=$(slugify "$DESC")
TYPE=$(slugify "$TYPE")
[ -n "$DESC" ] || DESC='describe-the-change'
[ -n "$TYPE" ] || TYPE=$(infer_type "$DESC")

cat >&2 <<EOF
branch-name: '$BRANCH' is not an acceptable branch name.

  expected  <type>/<short-description>, type one of feature|fix|docs|chore,
            description lowercase and hyphen-separated
            e.g. feature/traefik-http-ingestion, fix/org-required-before-app
  why       .claude/agent-standards/docs/Topics/VCS.md — "Branching"

  rename it locally:

    git branch -m $TYPE/$DESC

  If the branch is already pushed, push the new name and delete the old one
  (git push -u origin $TYPE/$DESC && git push origin --delete '$BRANCH').
EOF
exit 1
