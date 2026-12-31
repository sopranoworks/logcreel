#!/bin/sh
# The release workflow's two scripts against the stub gh
# (scripts/ci/gh-stub.sh), for scripts/ci.sh, step 4. It is run in a new
# container, with the source tree at the directory given and a /work of
# the container's own; each case runs in a new directory /work/<case>,
# and nothing is removed.
#
#   sh scripts/ci/release-cases.sh /src
#
# For each case: the script's exit status, the calls the stub received
# (compared with those expected, line for line) and, for a failure, the
# names its message must give. scripts/release-upload.sh: the five cases
# of report 020 (no Release, rc and not; a Release; a Release with one,
# and with two, of the files already attached). scripts/release-check-ci.sh:
# CI succeeded, failed, no run, a run still in progress, and a tag that is
# not v*.
set -eu

src=$(cd "${1:?usage: sh scripts/ci/release-cases.sh <source directory>}" && pwd)
mkdir -p /work/bin
printf '#!/bin/sh\nexec sh %s/scripts/ci/gh-stub.sh "$@"\n' "$src" >/work/bin/gh
chmod +x /work/bin/gh
failed=0

# files <version>: the five files release-upload.sh attaches.
files() {
    echo "dist/logcreel_$1_amd64.deb dist/logcreel_$1_arm64.deb dist/logcreel_$1_darwin-amd64.tar.gz dist/logcreel_$1_darwin-arm64.tar.gz dist/SHA256SUMS"
}

# check <case> <expected status> <expected calls> <name in the message>... -- <command>...
# The expected calls are one per line; the stub reads the STUB_*
# variables the caller exports.
check() {
    name=$1 want_status=$2 want_calls=$3
    shift 3
    dir=/work/$name
    mkdir -p "$dir"
    : >"$dir/must"
    while [ "$1" != -- ]; do printf '%s\n' "$1" >>"$dir/must"; shift; done
    shift
    printf '%s\n' "$want_calls" | sed '/^$/d' >"$dir/want-calls"
    : >"$dir/calls"
    echo "## $name"
    set +e
    (cd "$dir" && GH_CALLS=$dir/calls PATH=/work/bin:$PATH "$@") >"$dir/out" 2>&1
    status=$?
    set -e
    sed 's/^/  | /' "$dir/out"
    echo "  exit status $status (expected $want_status)"
    echo "  gh received:"
    sed 's/^/    /' "$dir/calls"
    ok=1
    [ "$status" = "$want_status" ] || ok=0
    if ! diff -u "$dir/want-calls" "$dir/calls" >"$dir/diff"; then
        echo "  calls differ from those expected:"
        sed 's/^/    /' "$dir/diff"
        ok=0
    fi
    while IFS= read -r m; do
        if ! grep -Fq -- "$m" "$dir/out"; then
            echo "  the output does not name $m"
            ok=0
        fi
    done <"$dir/must"
    if [ $ok = 1 ]; then echo "  ok"; else echo "  FAIL"; failed=1; fi
}

# upload_case <case> <tag> <none|exists> <attached names, one per line> <expected status> <expected calls> <names>...
# Makes dist/ with the five files (empty) in the case's directory first.
upload_case() {
    name=$1 tag=$2 release=$3 assets=$4 want_status=$5 want_calls=$6
    shift 6
    v=${tag#v}
    mkdir -p "/work/$name/dist"
    for f in $(files "$v"); do : >"/work/$name/$f"; done
    STUB_RELEASE=$release STUB_ASSETS=$assets STUB_RUNS=""
    export STUB_RELEASE STUB_ASSETS STUB_RUNS
    check "$name" "$want_status" "$want_calls" "$@" -- sh "$src/scripts/release-upload.sh" "$tag"
}

echo "== scripts/release-upload.sh"
upload_case upload-1-rc-no-release v1.0.0-rc1 none "" 0 "gh release view v1.0.0-rc1
gh release create v1.0.0-rc1 --verify-tag --title v1.0.0-rc1 --prerelease $(files 1.0.0-rc1)"
upload_case upload-2-release-version-no-release v1.0.0 none "" 0 "gh release view v1.0.0
gh release create v1.0.0 --verify-tag --title v1.0.0 $(files 1.0.0)"
upload_case upload-3-release-exists v1.0.0-rc1 exists "" 0 "gh release view v1.0.0-rc1
gh release view v1.0.0-rc1 --json assets --jq .assets[].name
gh release upload v1.0.0-rc1 $(files 1.0.0-rc1)"
upload_case upload-4-one-file-attached v1.0.0-rc1 exists "logcreel_1.0.0-rc1_amd64.deb" 1 "gh release view v1.0.0-rc1
gh release view v1.0.0-rc1 --json assets --jq .assets[].name" logcreel_1.0.0-rc1_amd64.deb
upload_case upload-5-two-files-attached v1.0.0 exists "logcreel_1.0.0_arm64.deb
SHA256SUMS" 1 "gh release view v1.0.0
gh release view v1.0.0 --json assets --jq .assets[].name" logcreel_1.0.0_arm64.deb SHA256SUMS

# check_ci_case <case> <tag> <runs> <expected status> <expected calls> <names>...
check_ci_case() {
    name=$1 tag=$2 runs=$3 want_status=$4 want_calls=$5
    shift 5
    STUB_RELEASE=none STUB_ASSETS="" STUB_RUNS=$runs
    export STUB_RELEASE STUB_ASSETS STUB_RUNS
    check "$name" "$want_status" "$want_calls" "$@" -- sh "$src/scripts/release-check-ci.sh" "$tag" "$sha"
}

sha=0123456789abcdef0123456789abcdef01234567
api="gh api repos/{owner}/{repo}/actions/workflows/ci.yml/runs?head_sha=$sha --jq .workflow_runs[] | \"\\(.status) \\(.conclusion)\""
echo "== scripts/release-check-ci.sh"
check_ci_case ci-1-succeeded v1.0.0-rc1 "completed success" 0 "$api"
check_ci_case ci-2-failed v1.0.0-rc1 "completed failure" 1 "$api" $sha "completed failure"
check_ci_case ci-3-no-run v1.0.0-rc1 "" 1 "$api" $sha "no run"
check_ci_case ci-4-in-progress v1.0.0-rc1 "in_progress null" 1 "$api" $sha "in_progress"
check_ci_case ci-5-not-a-release-tag release-1 "completed success" 1 "" release-1

if [ $failed = 1 ]; then
    echo "FAIL: release scripts against the stub gh"
    exit 1
fi
echo "PASS: release scripts against the stub gh"
