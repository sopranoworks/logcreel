#!/bin/sh
# The release workflow's first step (specification §14.6): the tag must be
# a v* tag, and the CI workflow (.github/workflows/ci.yml) must have
# succeeded on the tagged commit; otherwise it fails, saying which commit
# and what was found, before anything is built or created. It only reads,
# through the GitHub API (gh api, with GH_TOKEN set); CI runs it against a
# stub gh (scripts/ci.sh, step 4).
#
#   sh scripts/release-check-ci.sh v1.0.0-rc1 <commit sha>
#
# It passes when at least one ci.yml run on that commit has completed
# with the conclusion success. No run, runs that failed, were cancelled or
# are still queued or in progress: it fails.
set -eu

if [ $# -ne 2 ] || [ -z "$1" ] || [ -z "$2" ]; then
    echo "usage: sh scripts/release-check-ci.sh <tag> <commit sha>" >&2
    exit 2
fi
tag=$1
sha=$2
case $tag in
v*) ;;
*)
    echo "::error::$tag is not a release tag (v*)" >&2
    exit 1
    ;;
esac

# One line per ci.yml run on the commit: "<status> <conclusion>", e.g.
# "completed success", "in_progress null".
runs=$(gh api "repos/{owner}/{repo}/actions/workflows/ci.yml/runs?head_sha=$sha" \
    --jq '.workflow_runs[] | "\(.status) \(.conclusion)"')

echo "ci.yml runs on $sha ($tag):"
if [ -z "$runs" ]; then
    echo "  none"
    echo "::error::ci.yml has no run on $sha, the commit of $tag; the release waits for CI to pass on it" >&2
    exit 1
fi
printf '%s\n' "$runs" | sed 's/^/  /'
if printf '%s\n' "$runs" | grep -qx 'completed success'; then
    echo "CI passed on $sha"
    exit 0
fi
found=$(printf '%s\n' "$runs" | paste -sd ';' - | sed 's/;/; /g')
echo "::error::ci.yml has not succeeded on $sha, the commit of $tag (found: $found); nothing is built or released" >&2
exit 1
