#!/bin/sh
# The whole of CI (specification §14.6), run by the workflow ci.yml on
# the checked-out tree, and locally on a tree made by git archive:
#
#   git archive <commit> | tar -x -C <new directory>
#   sh scripts/ci.sh <that directory>
#
# It runs the six steps below on the source tree given, each in new
# containers of the images the test scripts use (golang:1.26,
# ubuntu:24.04 and those the scripts it calls start; each is pulled if
# missing), with no Go cache (no module or build cache is mounted, and
# none is kept between containers) and no Docker build cache (the one
# image built, by test/docker/run.sh, is built with --no-cache):
#
#   1. go vet ./... and go vet of each build-tagged test package; then
#      actionlint v1.7.12 (go run, in golang:1.26) on the workflows
#      (ci.yml, release.yml), so that an error in a workflow is caught
#      here, not by the first tag. actionlint finds workflows only in a
#      git repository, and a tree made by git archive is not one (the
#      runner's checkout is), so it runs in a copy of the tree made a git
#      repository (git init) inside its container; no workflow path is
#      named, and nothing is written to the tree
#   2. go test -race -count=1 ./...
#   3. scripts/package.sh 0.0.0-ci (a version with a pre-release part, so
#      that the .deb's control version 0.0.0~ci is written)
#   4. scripts/release-upload.sh and scripts/release-check-ci.sh against a
#      stub gh (scripts/ci/release-cases.sh)
#   5. test/package/run.sh and test/docker/run.sh --no-cache
#   6. test/log4j2/run.sh and test/logback/run.sh
#
# It stops at the first step that fails, naming it, and exits non-zero.
# Each step's time is printed when it ends, and all of them with the
# total at the end. Files are written only under the tree given (dist/,
# and dist/ci-scratch-* as the package test's scratch directory). Every
# container it starts, and every one the scripts start, is removed at
# the end.
set -eu

if [ $# -ne 1 ] || [ ! -d "$1" ]; then
    echo "usage: sh scripts/ci.sh <source directory>" >&2
    exit 2
fi
src=$(cd "$1" && pwd)
go_image=golang:1.26
ubuntu_image=ubuntu:24.04
actionlint_version=v1.7.12
suffix=$$-$(date +%s)
containers=""
times=""
began=$(date +%s)

cleanup() {
    for c in $containers; do
        docker rm -f "$c" >/dev/null 2>&1 && echo "removed container $c"
    done
    return 0
}
trap cleanup EXIT
trap 'exit 130' INT TERM

# in_container <name> <image> <command>...: a new container with the
# source tree at /src, run to its end with its output; its status is the
# command's. --init gives it an init as PID 1 that reaps orphans, so that
# the daemon the tests detach with start --daemon is gone once stopped
# (without it, it stays a zombie, and stop waits for it in vain).
in_container() {
    name=logcreel-ci-$1-$suffix
    image=$2
    shift 2
    id=$(docker create --init --name "$name" -v "$src:/src" -w /src -e GOFLAGS=-buildvcs=false "$image" "$@") || return 1
    containers="$containers $name"
    echo "container $name: $id"
    docker start -a "$name" || return 1
    status=$(docker wait "$name") || return 1
    echo "container $name exited with status $status"
    [ "$status" = 0 ]
}

step1() {
    in_container vet "$go_image" sh -euc '
        go version
        echo "go vet ./..."
        go vet ./...
        for t in log4j2 logback docker package throughput; do
            echo "go vet -tags $t ./test/$t/"
            go vet -tags $t ./test/$t/
        done' &&
    # actionlint finds the workflows only in a git repository, and a tree
    # made by git archive is not one (the runner's checkout is). So it is
    # run in a copy of the tree made a git repository inside its own
    # container, /lint, with nothing written to the tree; with no file
    # argument it finds the workflows itself, and -verbose names them.
    in_container lint "$go_image" sh -euc "
        mkdir /lint
        cp -R /src/. /lint/
        cd /lint
        git init -q
        go run github.com/rhysd/actionlint/cmd/actionlint@$actionlint_version -verbose"
}

step2() {
    in_container test "$go_image" go test -race -count=1 ./...
}

step3() {
    sh "$src/scripts/package.sh" 0.0.0-ci
}

step4() {
    in_container release "$ubuntu_image" sh /src/scripts/ci/release-cases.sh /src
}

step5() {
    scratch=$src/dist/ci-scratch-$suffix
    mkdir -p "$scratch"
    sh "$src/test/package/run.sh" "$scratch" && sh "$src/test/docker/run.sh" --no-cache
}

step6() {
    sh "$src/test/log4j2/run.sh" && sh "$src/test/logback/run.sh"
}

# step <n> <title>: runs step<n>; on failure, names it and exits 1.
step() {
    n=$1
    title=$2
    echo
    echo "=== step $n: $title"
    start=$(date +%s)
    if step$n; then
        t=$(($(date +%s) - start))
        echo "=== step $n passed in ${t}s: $title"
        times="$times
  step $n  ${t}s  $title"
    else
        t=$(($(date +%s) - start))
        echo "=== FAIL: step $n, after ${t}s: $title"
        exit 1
    fi
}

echo "scripts/ci.sh on $src"
step 1 "go vet, actionlint"
step 2 "go test -race -count=1 ./..."
step 3 "scripts/package.sh 0.0.0-ci"
step 4 "the release scripts against a stub gh"
step 5 "test/package/run.sh, test/docker/run.sh --no-cache"
step 6 "test/log4j2/run.sh, test/logback/run.sh"

echo
echo "=== PASS: CI$times
  total   $(($(date +%s) - began))s"
