#!/bin/sh
# Builds LogCreel's release artifacts (specification §14.5) into dist/,
# which git does not track:
#
#   dist/logcreel_<version>_amd64.deb            (§14.2; control version
#                                                with ~, see below)
#   dist/logcreel_<version>_arm64.deb
#   dist/logcreel_<version>_darwin-amd64.tar.gz  (§14.3)
#   dist/logcreel_<version>_darwin-arm64.tar.gz
#   dist/SHA256SUMS                              over the four
#
# and the binaries they hold under dist/build/<os>-<arch>/. Files of an
# earlier run are overwritten, none is removed.
#
#   sh scripts/package.sh 1.0.0-rc1
#
# The release workflow runs this script with the tag's version; run
# locally, it builds the same files. It needs only Docker: the binaries
# are built with CGO_ENABLED=0 and the version set in the golang image,
# the .deb with nfpm from its image. Every container it starts is removed
# at the end. The images: golang:1.26 (that of the test scripts) and
# goreleaser/nfpm.
set -eu

if [ $# -ne 1 ] || [ -z "$1" ]; then
    echo "usage: sh scripts/package.sh <version>   (e.g. 1.0.0-rc1, without a v)" >&2
    exit 2
fi
version=$1
case $version in
v*)
    echo "scripts/package.sh: give the version without its v ($version)" >&2
    exit 2
    ;;
esac

# The .deb's control version (§14.2): the pre-release separator - written
# ~, so that dpkg orders 1.0.0~rc1 before 1.0.0 (with -, dpkg reads rc1 as
# a package revision and 1.0.0-rc1 as later than 1.0.0). A version without
# a pre-release part is unchanged. The file names keep the release version.
case $version in
*-*) deb_version=${version%%-*}~${version#*-} ;;
*) deb_version=$version ;;
esac

repo=$(cd "$(dirname "$0")/.." && pwd)
go_image=golang:1.26
nfpm_image=goreleaser/nfpm
suffix=$$-$(date +%s)
containers=""

cleanup() {
    for c in $containers; do
        docker rm -f "$c" >/dev/null 2>&1 && echo "removed container $c"
    done
    return 0
}
trap cleanup EXIT
trap 'exit 130' INT TERM

# run <name> <docker create arguments…>: creates the container, prints its
# id, runs it to its end with its output, and fails if it fails.
run() {
    name=$1
    shift
    id=$(docker create --name "$name" -v "$repo:/src" -w /src "$@")
    containers="$containers $name"
    echo "container $name: $id"
    docker start -a "$name"
    status=$(docker wait "$name")
    if [ "$status" != 0 ]; then
        echo "container $name exited with status $status" >&2
        exit 1
    fi
}

mkdir -p "$repo/dist"

echo "== binaries ($go_image), version $version"
run "logcreel-package-go-$suffix" -e CGO_ENABLED=0 -e GOFLAGS=-buildvcs=false -e VERSION="$version" \
    "$go_image" sh -euc '
        go version
        for target in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64; do
            os=${target%/*} arch=${target#*/}
            echo "building $os/$arch"
            GOOS=$os GOARCH=$arch go build -trimpath \
                -ldflags "-s -w -X github.com/sopranoworks/logcreel/internal/version.value=$VERSION" \
                -o dist/build/$os-$arch/logcreel .
        done
        for arch in amd64 arm64; do
            tgz=dist/logcreel_${VERSION}_darwin-$arch.tar.gz
            tar --owner=0 --group=0 --numeric-owner -czf "$tgz" \
                -C dist/build/darwin-$arch logcreel \
                -C /src/packaging/macos com.sopranoworks.logcreel.plist INSTALL.md
            echo "wrote $tgz"
        done'

for arch in amd64 arm64; do
    echo "== logcreel_${version}_$arch.deb ($nfpm_image), control version $deb_version"
    run "logcreel-package-nfpm-$arch-$suffix" -e DEB_VERSION="$deb_version" -e ARCH="$arch" \
        -v "$repo/dist/build/linux-$arch:/binary:ro" \
        "$nfpm_image" package --config packaging/nfpm.yaml --packager deb \
        --target "dist/logcreel_${version}_$arch.deb"
done

echo "== SHA256SUMS"
run "logcreel-package-sums-$suffix" -e VERSION="$version" "$go_image" sh -euc '
    cd dist
    sha256sum logcreel_${VERSION}_amd64.deb logcreel_${VERSION}_arm64.deb \
        logcreel_${VERSION}_darwin-amd64.tar.gz logcreel_${VERSION}_darwin-arm64.tar.gz >SHA256SUMS
    cat SHA256SUMS'

echo "== dist/"
cd "$repo/dist"
ls -l "logcreel_${version}_amd64.deb" "logcreel_${version}_arm64.deb" \
    "logcreel_${version}_darwin-amd64.tar.gz" "logcreel_${version}_darwin-arm64.tar.gz" SHA256SUMS
