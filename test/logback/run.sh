#!/bin/sh
# The real Logback test (specification §9.1).
#
# Two throwaway containers share one network namespace, so the JVMs reach
# LogCreel on 127.0.0.1:9514:
#
#   daemon  builds LogCreel from this repository and runs it with a
#           configuration file that sets only usage_log.path (to a file
#           inside the container; no json_mapping), then runs the Go
#           test that asks it over MCP
#   jvm     downloads the Logback and logstash-logback-encoder jars,
#           compiles OrderDemo.java and runs it with the sample logback.xml
#           the skill ships (skills/logcreel/senders/logback/)
#
# Nothing is written on the host; both containers are removed at the end.
#
#   LOGCREEL_E2E_GO_IMAGE          default golang:1.26
#   LOGCREEL_E2E_JDK_IMAGE         default eclipse-temurin:21-jdk
#   LOGCREEL_E2E_LOGBACK_VERSION   default 1.5.12
#   LOGCREEL_E2E_ENCODER_VERSION   default 8.0 (logstash-logback-encoder)
#   LOGCREEL_E2E_SLF4J_VERSION     default 2.0.16
#   LOGCREEL_E2E_JACKSON_VERSION   default 2.18.2
set -eu

repo=$(cd "$(dirname "$0")/../.." && pwd)
go_image=${LOGCREEL_E2E_GO_IMAGE:-golang:1.26}
jdk_image=${LOGCREEL_E2E_JDK_IMAGE:-eclipse-temurin:21-jdk}
logback=${LOGCREEL_E2E_LOGBACK_VERSION:-1.5.12}
encoder=${LOGCREEL_E2E_ENCODER_VERSION:-8.0}
slf4j=${LOGCREEL_E2E_SLF4J_VERSION:-2.0.16}
jackson=${LOGCREEL_E2E_JACKSON_VERSION:-2.18.2}

suffix=$$-$(date +%s)
daemon=logcreel-e2e-logback-daemon-$suffix
jvm=logcreel-e2e-logback-jvm-$suffix

cleanup() {
    for c in "$jvm" "$daemon"; do
        docker kill "$c" >/dev/null 2>&1 || true
        docker rm "$c" >/dev/null 2>&1 && echo "removed container $c"
    done
    return 0
}
trap cleanup EXIT
trap 'exit 130' INT TERM

echo "== daemon container ($go_image)"
daemon_id=$(docker run -d --name "$daemon" -v "$repo:/repo:ro" -w /repo \
    -e GOFLAGS=-buildvcs=false "$go_image" sleep 3600)
echo "daemon container id: $daemon_id"
docker exec "$daemon" go version
docker exec "$daemon" go build -o /tmp/logcreel .
docker exec "$daemon" sh -c 'printf "usage_log:\n  path: \"/tmp/logcreel-state/usage.jsonl\"\n" >/tmp/logcreel.yaml'
docker exec "$daemon" cat /tmp/logcreel.yaml
docker exec -d "$daemon" sh -c '/tmp/logcreel start --config /tmp/logcreel.yaml >/tmp/logcreel.log 2>&1'
docker exec "$daemon" sh -c '
    for i in $(seq 100); do
        grep -q "receiving logs" /tmp/logcreel.log 2>/dev/null && exit 0
        sleep 0.1
    done
    echo "LogCreel did not start:"; cat /tmp/logcreel.log; exit 1'
docker exec "$daemon" cat /tmp/logcreel.log

echo "== jvm container ($jdk_image, Logback $logback, logstash-logback-encoder $encoder)"
jvm_id=$(docker run -d --name "$jvm" --network "container:$daemon" -v "$repo:/repo:ro" \
    --entrypoint sh "$jdk_image" /repo/test/logback/jvm.sh "$logback" "$encoder" "$slf4j" "$jackson")
echo "jvm container id: $jvm_id"
docker logs -f "$jvm" 2>&1
status=$(docker wait "$jvm")
if [ "$status" != 0 ]; then
    echo "the JVM container exited with status $status"
    exit 1
fi

echo "== asking LogCreel over MCP"
docker exec "$daemon" go test -tags logback -count=1 -v ./test/logback/
echo "== PASS: real Logback sender"
