#!/bin/sh
# The test of the Dockerfile and compose.yaml (specification §14.4).
#
#   sh test/docker/run.sh [--no-cache]
#
# docker compose, with a project name of its own, builds the image from
# the Dockerfile (with --no-cache, without Docker's build cache, as
# scripts/ci.sh runs it: docker compose build --no-cache, then up -d) and
# starts LogCreel with the host ports set by
# LOGCREEL_TCP_PORT and LOGCREEL_MCP_PORT to free ports chosen here (never
# 9514/9515, which a LogCreel on the host may hold). The Go test of this
# directory, run in a throwaway golang container, sends a line to the
# host's TCP port and reads it through the host's MCP URL. compose.yaml
# publishes them on the host's 127.0.0.1 only, which the client reaches
# by the Docker in use, as docker info names its operating system: on
# Docker Desktop at host.docker.internal; otherwise (Docker Engine on
# Linux) from the host's network, --network host, at 127.0.0.1.
# docker compose down -v then removes the containers, the network and
# the volume; the image built is left and listed.
#
#   LOGCREEL_E2E_GO_IMAGE   default golang:1.26
set -eu

no_cache=""
case $# in
0) ;;
1)
    [ "$1" = --no-cache ] || { echo "usage: sh test/docker/run.sh [--no-cache]" >&2; exit 2; }
    no_cache=1
    ;;
*) echo "usage: sh test/docker/run.sh [--no-cache]" >&2; exit 2 ;;
esac
repo=$(cd "$(dirname "$0")/../.." && pwd)
go_image=${LOGCREEL_E2E_GO_IMAGE:-golang:1.26}
suffix=$$-$(date +%s)
project=logcreel-e2e-compose-$suffix
client=logcreel-e2e-compose-client-$suffix

# free_port prints a TCP port of the host's loopback that nothing listens
# on, other than 9514 and 9515.
free_port() {
    while :; do
        p=$(awk -v s="$(od -An -N2 -tu2 /dev/urandom)" 'BEGIN { srand(s); print 20000 + int(rand() * 40000) }')
        [ "$p" = 9514 ] || [ "$p" = 9515 ] && continue
        if ! nc -z -w 1 127.0.0.1 "$p" >/dev/null 2>&1; then
            echo "$p"
            return
        fi
    done
}

compose() {
    docker compose --project-name "$project" --project-directory "$repo" -f "$repo/compose.yaml" "$@"
}

cleanup() {
    docker kill "$client" >/dev/null 2>&1 || true
    docker rm "$client" >/dev/null 2>&1 && echo "removed container $client"
    echo "== docker compose down -v"
    compose down -v 2>&1 || true
    return 0
}
trap cleanup EXIT
trap 'exit 130' INT TERM

LOGCREEL_TCP_PORT=$(free_port)
LOGCREEL_MCP_PORT=$(free_port)
while [ "$LOGCREEL_MCP_PORT" = "$LOGCREEL_TCP_PORT" ]; do LOGCREEL_MCP_PORT=$(free_port); done
export LOGCREEL_TCP_PORT LOGCREEL_MCP_PORT
echo "project $project; LOGCREEL_TCP_PORT=$LOGCREEL_TCP_PORT LOGCREEL_MCP_PORT=$LOGCREEL_MCP_PORT"

if [ -n "$no_cache" ]; then
    echo "== docker compose build --no-cache"
    compose build --no-cache 2>&1
    echo "== docker compose up -d"
    compose up -d 2>&1
else
    echo "== docker compose up -d --build"
    compose up -d --build 2>&1
fi
compose ps
for c in $(compose ps -q); do echo "container id: $c"; done
image=$(docker inspect --format '{{.Image}}' "$(compose ps -q logcreel)")
echo "image built: $(compose images --format json logcreel 2>/dev/null || true)"
echo "image id: $image"

echo "== waiting for LogCreel"
i=0
until compose logs logcreel 2>&1 | grep -q "receiving logs"; do
    i=$((i + 1))
    [ $i -lt 100 ] || { compose logs logcreel; echo "LogCreel did not start"; exit 1; }
    sleep 0.1
done
compose logs logcreel

docker_os=$(docker info --format '{{.OperatingSystem}}')
case $docker_os in
"Docker Desktop"*)
    host=host.docker.internal
    set --
    ;;
*)
    host=127.0.0.1
    set -- --network host
    ;;
esac
echo "== a line to 127.0.0.1:$LOGCREEL_TCP_PORT, read at http://127.0.0.1:$LOGCREEL_MCP_PORT/mcp ($go_image)"
echo "docker: $docker_os; the client reaches them at $host $*"
client_id=$(docker run -d --name "$client" "$@" -v "$repo:/repo:ro" -w /repo \
    -e GOFLAGS=-buildvcs=false \
    -e LOGCREEL_E2E_TCP_ADDR="$host:$LOGCREEL_TCP_PORT" \
    -e LOGCREEL_E2E_MCP_URL="http://$host:$LOGCREEL_MCP_PORT/mcp" \
    "$go_image" sleep 3600)
echo "client container id: $client_id"
docker exec "$client" go test -tags docker -count=1 -v ./test/docker/

echo "== PASS: Docker"
