#!/bin/sh
# Attaches the release artifacts in dist/ to the GitHub Release of a tag
# (specification §14.5). The release workflow runs it from the
# repository root after scripts/package.sh, with GH_TOKEN set; CI runs it
# against a stub gh (scripts/ci.sh, step 4).
#
#   sh scripts/release-upload.sh v1.0.0-rc1
#
# The files: dist/logcreel_<version>_amd64.deb, _arm64.deb,
# _darwin-amd64.tar.gz, _darwin-arm64.tar.gz and dist/SHA256SUMS, where
# the version is the tag without its v.
#
# If the tag has no Release, it is created, titled the tag (gh release
# create --verify-tag, so the tag must exist on GitHub), and marked a
# pre-release when the version has a pre-release part (1.0.0-rc1), so
# that GitHub does not show it as the latest. If it has one, the files are
# added to it; an attached file is never replaced (no --clobber, which
# deletes it): when one of the same name is attached, the script fails
# naming every such file, before uploading any.
set -eu

if [ $# -ne 1 ] || [ -z "$1" ]; then
    echo "usage: sh scripts/release-upload.sh <tag>   (e.g. v1.0.0-rc1)" >&2
    exit 2
fi
tag=$1
v=${tag#v}
set -- "dist/logcreel_${v}_amd64.deb" "dist/logcreel_${v}_arm64.deb" \
    "dist/logcreel_${v}_darwin-amd64.tar.gz" "dist/logcreel_${v}_darwin-arm64.tar.gz" \
    dist/SHA256SUMS

if gh release view "$tag" >/dev/null 2>&1; then
    attached=$(gh release view "$tag" --json assets --jq '.assets[].name')
    clash=""
    for f in "$@"; do
        name=$(basename "$f")
        if printf '%s\n' "$attached" | grep -Fqx -- "$name"; then
            clash="$clash $name"
        fi
    done
    if [ -n "$clash" ]; then
        echo "::error::the release $tag already has these files attached:$clash; an attached file is never replaced" >&2
        exit 1
    fi
    gh release upload "$tag" "$@"
else
    case "$v" in
    *-*) prerelease=--prerelease ;;
    *) prerelease= ;;
    esac
    gh release create "$tag" --verify-tag --title "$tag" $prerelease "$@"
fi
