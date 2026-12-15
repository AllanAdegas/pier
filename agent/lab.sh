#!/bin/sh
# Offline Linux lab. Build the two collectors for the local Docker architecture first.
set -eu
cd "$(dirname "$0")/.."
arch=$(docker info --format '{{.Architecture}}')
case "$arch" in
    aarch64|arm64) arch=arm64; target=aarch64-unknown-linux-musl ;;
    x86_64|amd64) arch=amd64; target=x86_64-unknown-linux-musl ;;
    *) exit 1 ;;
esac
out=$(mktemp -d)
trap 'rm -f "$out/go" "$out/rust" "$out/reader"; rmdir "$out"' EXIT
export GOARCH=$arch GOOS=linux CGO_ENABLED=0 GOPROXY=off
go build -trimpath -ldflags="-s -w" -o "$out/go" ./tools/metricsagent
go test -c -tags agentlab -o "$out/reader" ./internal/server
cp "agent/target/$target/release/pier-agent" "$out/rust"
# Arguments: label, load, collector file and test name.
run_one() {
    echo "$1 $2"
    docker run --pull=never --rm --network=none --read-only --cap-drop=ALL \
        --security-opt=no-new-privileges --user=10001:10001 --memory=128m --cpus=2 \
        --tmpfs /run/pier-agent:uid=10001,gid=10001,mode=0750,size=2m \
        --mount "type=bind,source=$out/$3,target=/lab/collector,readonly" \
        --mount "type=bind,source=$out/reader,target=/lab/reader,readonly" \
        -e "LABEL=$1" -e PIER_AGENT_DATA_DIR=/ -e "LOAD=$2" -e "SAMPLES=${SAMPLES:-100}" \
        ${PIER_AGENT_INTERVAL_MS:+-e PIER_AGENT_INTERVAL_MS} \
        --entrypoint /lab/reader "${LAB_IMAGE:-nginx:alpine}" \
        -test.v -test.run "^$4\$" -test.timeout=2h
}
for load in idle busy; do
    run_one rust "$load" rust TestAgentLab &
    first=$!
    run_one go "$load" go TestAgentLab &
    second=$!
    # The commands Pier runs today, at the same frequency.
    run_one current "$load" go TestAgentLabCurrent &
    third=$!
    status=0
    wait "$first" || status=1
    wait "$second" || status=1
    wait "$third" || status=1
    [ "$status" -eq 0 ] || exit 1
done
