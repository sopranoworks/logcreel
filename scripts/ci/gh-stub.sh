#!/bin/sh
# A stand-in for gh, for scripts/ci/release-cases.sh: it reaches nothing.
# Each call is appended to $GH_CALLS as "gh <arguments>". It answers:
#
#   gh release view <tag> [...]   from STUB_RELEASE (exists | none) and,
#                                 with --json assets, STUB_ASSETS (the
#                                 attached names, one per line)
#   gh release create|upload ...  success
#   gh api ...                    STUB_RUNS (the lines the --jq of
#                                 scripts/release-check-ci.sh would print)
#
# Any other call fails.
echo "gh $*" >>"$GH_CALLS"
case "$1 ${2:-}" in
"release view")
    [ "$STUB_RELEASE" = exists ] || { echo "release not found" >&2; exit 1; }
    case " $* " in
    *" --json assets "*) [ -z "$STUB_ASSETS" ] || printf '%s\n' "$STUB_ASSETS" ;;
    esac
    exit 0
    ;;
"release create" | "release upload") exit 0 ;;
esac
if [ "$1" = api ]; then
    [ -z "$STUB_RUNS" ] || printf '%s\n' "$STUB_RUNS"
    exit 0
fi
echo "gh stub: unexpected call" >&2
exit 3
