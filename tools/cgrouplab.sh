#!/bin/sh
# Offline Linux lab: the container usage Pier reads from cgroup v2 against
# `docker stats`, with the awk of Alpine (busybox) and of Debian (mawk).
# Needs the nginx:alpine and postgres:17 images already present.
set -eu
cd "$(dirname "$0")/.."
arch=$(docker info --format '{{.Architecture}}')
case "$arch" in
    aarch64|arm64) arch=arm64 ;;
    x86_64|amd64) arch=amd64 ;;
    *) exit 1 ;;
esac
out=$(mktemp -d)
containers="pier-lab-cpu pier-lab-mem pier-lab-net"
trap 'docker stop -t 1 $containers >/dev/null 2>&1 || true; rm -f "$out/reader"; rmdir "$out"' EXIT
GOOS=linux GOARCH=$arch CGO_ENABLED=0 GOPROXY=off go test -c -tags cgrouplab -o "$out/reader" ./internal/server
safe="--pull=never --cap-drop=ALL --read-only --security-opt=no-new-privileges"
docker run -d --rm $safe --network=none --name pier-lab-cpu --cpus=0.5 --memory=64m \
    --entrypoint sh nginx:alpine -c 'yes > /dev/null' >/dev/null
docker run -d --rm $safe --network=none --name pier-lab-mem --memory=128m --tmpfs /m:size=100m \
    --entrypoint sh nginx:alpine -c 'head -c 60000000 /dev/zero > /m/f; sleep infinity' >/dev/null
docker run -d --rm $safe --name pier-lab-net --entrypoint sleep nginx:alpine infinity >/dev/null
sleep 5
ids=$(docker inspect -f '{{.Id}}' $containers | tr '\n' ' ')
for image in nginx:alpine postgres:17; do
    echo "== awk from $image"
    docker run --rm $safe --network=none --user=10001:10001 --pid=host --cgroupns=host \
        -v /sys/fs/cgroup:/sys/fs/cgroup:ro -v "$out/reader:/lab/reader:ro" -e "CGROUP_IDS=$ids" \
        --entrypoint /lab/reader "$image" -test.v -test.run '^TestCgroupLab$' &
    docker stats --no-stream --format '{{.Name}} cpu={{.CPUPerc}} mem={{.MemUsage}} ({{.MemPerc}}) net={{.NetIO}}' $containers
    wait
done
