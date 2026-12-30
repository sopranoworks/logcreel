#!/bin/sh
# The test of the release packages (specification §14.2, §14.3, §14.5).
#
#   sh test/package/run.sh <scratch directory>
#
# 1. scripts/package.sh 1.0.0-rc1 builds dist/ (in its own containers).
# 2. Each .deb's file list and control data (dpkg-deb -c, -I), in a
#    throwaway ubuntu:24.04 container; the control version 1.0.0~rc1, and
#    dpkg ordering 1.0.0~rc1 before 1.0.0, which 1.0.0-rc1 is not.
# 3. The amd64 .deb in throwaway ubuntu:24.04 and ubuntu:22.04 containers
#    (linux/amd64): dpkg -i; the user and group logcreel; the files, the
#    conffile marked, with the daemon files under /var/lib/logcreel;
#    /usr/bin/logcreel version; logcreel start run as
#    user logcreel receives a line on 127.0.0.1:9514 and serves it at
#    http://127.0.0.1:9515/mcp (the Go test of this directory, run in a
#    golang container that shares the Ubuntu container's network) and
#    writes its usage log to /var/lib/logcreel/usage.jsonl; as user
#    logcreel, logcreel start --daemon, the same line round trip, and
#    logcreel stop, with the pid and log files in /var/lib/logcreel; systemd
#    installed in that container and systemd-analyze verify on the unit;
#    dpkg -r, then dpkg -P.
# 4. On macOS, each darwin tar.gz: the three files, the binary a Mach-O of
#    its architecture, the one of this machine's architecture prints the
#    version, plutil -lint on the plist with __HOME__ replaced. They are
#    unpacked into a directory of their own under the scratch directory
#    given, which is left for its owner. Nothing is loaded into launchd.
# 5. SHA256SUMS verifies.
#
# Every container started is removed at the end.
#
#   LOGCREEL_E2E_GO_IMAGE   default golang:1.26
set -eu

if [ $# -ne 1 ] || [ ! -d "$1" ]; then
    echo "usage: sh test/package/run.sh <scratch directory>" >&2
    exit 2
fi
repo=$(cd "$(dirname "$0")/../.." && pwd)
go_image=${LOGCREEL_E2E_GO_IMAGE:-golang:1.26}
version=1.0.0-rc1
deb_version=1.0.0~rc1   # the control version (§14.2)
suffix=$$-$(date +%s)
scratch=$(cd "$1" && pwd)/logcreel-package-$suffix
containers=""

cleanup() {
    for c in $containers; do
        docker kill "$c" >/dev/null 2>&1 || true
        docker rm "$c" >/dev/null 2>&1 && echo "removed container $c"
    done
    return 0
}
trap cleanup EXIT
trap 'exit 130' INT TERM

fail() {
    echo "FAIL: $*"
    exit 1
}

echo "== sh scripts/package.sh $version"
sh "$repo/scripts/package.sh" "$version"
dist=$repo/dist

# container <name> <docker run arguments…>: a detached container whose id
# is printed and which is removed at the end.
container() {
    name=$1
    shift
    containers="$containers $name"
    id=$(docker run -d --name "$name" "$@")
    echo "container $name: $id"
}

echo "== dpkg-deb -c, -I"
inspect=logcreel-e2e-pkg-inspect-$suffix
container "$inspect" -v "$dist:/dist:ro" ubuntu:24.04 sleep 3600
for arch in amd64 arm64; do
    deb=/dist/logcreel_${version}_$arch.deb
    echo "-- $deb"
    docker exec "$inspect" dpkg-deb -c "$deb"
    docker exec "$inspect" dpkg-deb -I "$deb"
    files=$(docker exec "$inspect" dpkg-deb -c "$deb" | awk '$1 !~ /^d/ {print $1, $NF}' | sort)
    want=$(printf '%s\n' '-rw-r--r-- ./etc/logcreel/config.yaml' '-rw-r--r-- ./usr/lib/systemd/system/logcreel.service' \
        '-rwxr-xr-x ./usr/bin/logcreel' | sort)
    [ "$files" = "$want" ] || fail "$deb holds other files: $files"
    [ "$(docker exec "$inspect" dpkg-deb -f "$deb" Package)" = logcreel ] || fail "Package"
    got=$(docker exec "$inspect" dpkg-deb -f "$deb" Version)
    echo "control version: $got"
    [ "$got" = "$deb_version" ] || fail "Version $got, want $deb_version"
    [ "$(docker exec "$inspect" dpkg-deb -f "$deb" Architecture)" = "$arch" ] || fail "Architecture"
    docker exec "$inspect" sh -c "dpkg-deb --ctrl-tarfile $deb | tar -xO ./conffiles" | grep -qx /etc/logcreel/config.yaml ||
        fail "/etc/logcreel/config.yaml is not a conffile of $deb"
    for script in postinst prerm; do
        docker exec "$inspect" sh -c "dpkg-deb --ctrl-tarfile $deb | tar -t" | grep -qx "./$script" || fail "$deb has no $script"
    done
    docker exec "$inspect" sh -c "dpkg-deb --fsys-tarfile $deb | tar -xO ./usr/lib/systemd/system/logcreel.service" >/dev/null
done
echo "-- dpkg's order of the versions"
docker exec "$inspect" dpkg --compare-versions "$deb_version" lt 1.0.0 || fail "$deb_version is not before 1.0.0"
echo "dpkg --compare-versions $deb_version lt 1.0.0: holds"
if docker exec "$inspect" dpkg --compare-versions "$version" lt 1.0.0; then
    fail "$version is before 1.0.0"
fi
echo "dpkg --compare-versions $version lt 1.0.0: does not hold (dpkg reads rc1 as a package revision)"
echo "-- the unit and the configuration, as packaged"
docker exec "$inspect" sh -c "dpkg-deb --fsys-tarfile /dist/logcreel_${version}_amd64.deb | tar -xO ./usr/lib/systemd/system/logcreel.service"
docker exec "$inspect" sh -c "dpkg-deb --fsys-tarfile /dist/logcreel_${version}_amd64.deb | tar -xO ./etc/logcreel/config.yaml"

for ubuntu in ubuntu:24.04 ubuntu:22.04; do
    echo "== $ubuntu (linux/amd64): logcreel_${version}_amd64.deb"
    tag=$(echo "$ubuntu" | tr -d ':.')
    box=logcreel-e2e-pkg-$tag-$suffix
    client=logcreel-e2e-pkg-client-$tag-$suffix
    # --init: the daemon of logcreel start --daemon is detached, and an
    # init that reaps it lets logcreel stop see it end.
    container "$box" --init --platform linux/amd64 -v "$dist:/dist:ro" "$ubuntu" sleep 3600
    docker exec "$box" sh -c '. /etc/os-release; echo "$PRETTY_NAME, $(uname -m)"'

    echo "-- dpkg -i"
    docker exec "$box" dpkg -i "/dist/logcreel_${version}_amd64.deb"
    docker exec "$box" dpkg -s logcreel

    echo "-- the user and group logcreel"
    docker exec "$box" getent passwd logcreel
    docker exec "$box" getent group logcreel
    docker exec "$box" sh -c 'getent passwd logcreel | cut -d: -f6,7' | grep -qx '/nonexistent:/usr/sbin/nologin' ||
        fail "logcreel has a home or a login shell"
    docker exec "$box" test ! -e /nonexistent || fail "a home directory was made"

    echo "-- the files"
    docker exec "$box" ls -l /usr/bin/logcreel /etc/logcreel/config.yaml /usr/lib/systemd/system/logcreel.service
    docker exec "$box" ls -ld /var/lib/logcreel
    docker exec "$box" dpkg-query -W -f '${Conffiles}\n' logcreel
    docker exec "$box" dpkg-query -W -f '${Conffiles}\n' logcreel | grep -q '^ /etc/logcreel/config.yaml ' ||
        fail "the conffile is not marked"
    docker exec -i "$box" cmp /etc/logcreel/config.yaml - <"$repo/packaging/linux/config.yaml" ||
        fail "/etc/logcreel/config.yaml is not packaging/linux/config.yaml"
    docker exec "$box" grep -E '^  (pid|log)_file:' /etc/logcreel/config.yaml
    docker exec "$box" grep -qx '  pid_file: "/var/lib/logcreel/logcreel.pid"' /etc/logcreel/config.yaml ||
        fail "daemon.pid_file is not /var/lib/logcreel/logcreel.pid"
    docker exec "$box" grep -qx '  log_file: "/var/lib/logcreel/logcreel.log"' /etc/logcreel/config.yaml ||
        fail "daemon.log_file is not /var/lib/logcreel/logcreel.log"

    echo "-- /usr/bin/logcreel version"
    got=$(docker exec "$box" /usr/bin/logcreel version)
    echo "$got"
    [ "$got" = "$version" ] || fail "version $got"

    echo "-- logcreel start as user logcreel"
    docker exec -d "$box" sh -c 'setpriv --reuid=logcreel --regid=logcreel --clear-groups \
        /usr/bin/logcreel start --config /etc/logcreel/config.yaml >/tmp/logcreel.log 2>&1 & echo $! >/tmp/logcreel.pid; wait'
    docker exec "$box" sh -c '
        for i in $(seq 100); do
            grep -q "receiving logs" /tmp/logcreel.log 2>/dev/null && exit 0
            sleep 0.1
        done
        echo "LogCreel did not start:"; cat /tmp/logcreel.log; exit 1'
    docker exec "$box" cat /tmp/logcreel.log
    docker exec "$box" sh -c 'echo "pid $(cat /tmp/logcreel.pid), user $(stat -c %U /proc/$(cat /tmp/logcreel.pid)): $(tr "\0" " " </proc/$(cat /tmp/logcreel.pid)/cmdline)"'
    docker exec "$box" sh -c 'stat -c %U /proc/$(cat /tmp/logcreel.pid)' | grep -qx logcreel || fail "LogCreel does not run as logcreel"

    echo "-- a line on 127.0.0.1:9514, served at http://127.0.0.1:9515/mcp ($go_image)"
    container "$client" --network "container:$box" -v "$repo:/repo:ro" -w /repo \
        -e GOFLAGS=-buildvcs=false "$go_image" sleep 3600
    docker exec "$client" go test -tags package -count=1 -v ./test/package/

    echo "-- /var/lib/logcreel/usage.jsonl"
    docker exec "$box" ls -l /var/lib/logcreel/usage.jsonl
    docker exec "$box" cat /var/lib/logcreel/usage.jsonl
    docker exec "$box" stat -c %U /var/lib/logcreel/usage.jsonl | grep -qx logcreel || fail "the usage log is not logcreel's"
    docker exec "$box" grep -q '"tool":"grep_logs"' /var/lib/logcreel/usage.jsonl || fail "no grep_logs call in the usage log"

    echo "-- SIGTERM"
    docker exec "$box" sh -c 'kill -TERM $(cat /tmp/logcreel.pid)
        for i in $(seq 100); do
            [ -d /proc/$(cat /tmp/logcreel.pid) ] || exit 0
            sleep 0.1
        done
        echo "LogCreel did not exit"; exit 1'

    echo "-- logcreel start --daemon as user logcreel"
    docker exec "$box" setpriv --reuid=logcreel --regid=logcreel --clear-groups \
        /usr/bin/logcreel start --daemon --config /etc/logcreel/config.yaml
    docker exec "$box" ls -l /var/lib/logcreel/logcreel.pid /var/lib/logcreel/logcreel.log
    docker exec "$box" cat /var/lib/logcreel/logcreel.pid /var/lib/logcreel/logcreel.log
    dpid=$(docker exec "$box" cut -d' ' -f1 /var/lib/logcreel/logcreel.pid)
    docker exec "$box" sh -c "echo \"pid $dpid, user \$(stat -c %U /proc/$dpid): \$(tr '\\0' ' ' </proc/$dpid/cmdline)\""
    docker exec "$box" stat -c %U "/proc/$dpid" | grep -qx logcreel || fail "the daemon does not run as logcreel"
    docker exec "$box" stat -c %U /var/lib/logcreel/logcreel.pid | grep -qx logcreel || fail "the pid file is not logcreel's"
    docker exec "$box" grep -q "receiving logs" /var/lib/logcreel/logcreel.log || fail "the startup line is not in the log file"
    echo "-- a line on 127.0.0.1:9514, served at http://127.0.0.1:9515/mcp, by the daemon"
    docker exec "$client" go test -tags package -count=1 -v ./test/package/
    echo "-- logcreel stop as user logcreel"
    docker exec "$box" setpriv --reuid=logcreel --regid=logcreel --clear-groups \
        /usr/bin/logcreel stop --config /etc/logcreel/config.yaml
    docker exec "$box" test ! -d "/proc/$dpid" || fail "the daemon is still running after stop"
    docker exec "$box" test ! -e /var/lib/logcreel/logcreel.pid || fail "the pid file is left after stop"
    docker exec "$box" ls -l /var/lib/logcreel

    echo "-- systemd-analyze verify (systemd installed in this container)"
    docker exec "$box" sh -c 'apt-get update -qq >/dev/null && DEBIAN_FRONTEND=noninteractive apt-get install -y -qq systemd >/dev/null'
    docker exec "$box" systemd-analyze --version | head -1
    docker exec "$box" systemd-analyze verify /usr/lib/systemd/system/logcreel.service
    echo "systemd-analyze verify: exit 0"

    echo "-- dpkg -r, dpkg -P"
    docker exec "$box" dpkg -r logcreel
    docker exec "$box" test ! -e /usr/bin/logcreel || fail "/usr/bin/logcreel left after dpkg -r"
    docker exec "$box" test -e /etc/logcreel/config.yaml || fail "the conffile went with dpkg -r"
    docker exec "$box" dpkg -P logcreel
    docker exec "$box" test ! -e /etc/logcreel/config.yaml || fail "the conffile left after dpkg -P"
    docker exec "$box" sh -c 'dpkg -s logcreel 2>&1 | head -1 || true'
    docker exec "$box" getent passwd logcreel >/dev/null || fail "the user went with the purge"
    echo "the user and group logcreel are left: $(docker exec "$box" getent passwd logcreel)"
done

if [ "$(uname -s)" = Darwin ]; then
    echo "== the macOS archives (unpacked into $scratch)"
    here=$(uname -m)
    [ "$here" = x86_64 ] && here=amd64
    mkdir -p "$scratch"
    for arch in amd64 arm64; do
        tgz=$dist/logcreel_${version}_darwin-$arch.tar.gz
        echo "-- $tgz"
        tar -tvzf "$tgz"
        [ "$(tar -tzf "$tgz" | wc -l | tr -d ' ')" = 3 ] || fail "$tgz does not hold three files"
        for f in logcreel com.sopranoworks.logcreel.plist INSTALL.md; do
            tar -tzf "$tgz" | grep -qx "$f" || fail "$tgz does not hold $f"
        done
        dir=$scratch/darwin-$arch
        mkdir -p "$dir"
        tar -xzf "$tgz" -C "$dir"
        file "$dir/logcreel"
        case $arch in
        amd64) want="Mach-O 64-bit executable x86_64" ;;
        arm64) want="Mach-O 64-bit executable arm64" ;;
        esac
        file "$dir/logcreel" | grep -q "$want" || fail "the binary is not a $want"
        if [ "$arch" = "$here" ]; then
            got=$("$dir/logcreel" version)
            echo "logcreel version: $got"
            [ "$got" = "$version" ] || fail "version $got"
        fi
        sed "s|__HOME__|$HOME|g" "$dir/com.sopranoworks.logcreel.plist" >"$dir/com.sopranoworks.logcreel.home.plist"
        plutil -lint "$dir/com.sopranoworks.logcreel.home.plist"
        grep -q "<string>$HOME/Library/Logs/logcreel.log</string>" "$dir/com.sopranoworks.logcreel.home.plist" ||
            fail "__HOME__ is not replaced"
        grep -q __HOME__ "$dir/com.sopranoworks.logcreel.home.plist" && fail "__HOME__ is left"
        cmp "$dir/INSTALL.md" "$repo/packaging/macos/INSTALL.md" || fail "INSTALL.md differs"
    done
else
    echo "== the macOS archives: not on macOS, only listed"
    for arch in amd64 arm64; do
        tar -tvzf "$dist/logcreel_${version}_darwin-$arch.tar.gz"
    done
fi

echo "== SHA256SUMS"
cat "$dist/SHA256SUMS"
(cd "$dist" && if command -v sha256sum >/dev/null; then sha256sum -c SHA256SUMS; else shasum -a 256 -c SHA256SUMS; fi)

echo "== PASS: release packages"
