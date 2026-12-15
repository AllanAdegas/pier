#!/bin/sh
# Offline Linux lab for the container usage Pier reads from cgroup v2.
#  1. Values: the real awk program against `docker stats`, with the awk of
#     Alpine (busybox) and of Debian (mawk).
#  2. Lifecycle over SSH: Pier's SSH executor collects in rounds while a
#     container is paused, restarted, stopped, started and removed.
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
cleanup() {
    docker stop -t 1 $containers >/dev/null 2>&1 || true
    docker rm -f pier-lab-cycle >/dev/null 2>&1 || true
    rm -f "$out/reader"
    rmdir "$out"
}
trap cleanup EXIT
GOOS=linux GOARCH=$arch CGO_ENABLED=0 GOPROXY=off go test -c -tags cgrouplab -o "$out/reader" ./internal/server
safe="--pull=never --cap-drop=ALL --read-only --security-opt=no-new-privileges"
reader="--network=none --user=10001:10001 --pid=host --cgroupns=host -v /sys/fs/cgroup:/sys/fs/cgroup:ro
    -v $out/reader:/lab/reader:ro --entrypoint /lab/reader"
docker run -d --rm $safe --network=none --name pier-lab-cpu --cpus=0.5 --memory=64m \
    --entrypoint sh nginx:alpine -c 'yes > /dev/null' >/dev/null
docker run -d --rm $safe --network=none --name pier-lab-mem --memory=128m --tmpfs /m:size=100m \
    --entrypoint sh nginx:alpine -c 'head -c 60000000 /dev/zero > /m/f; sleep infinity' >/dev/null
docker run -d --rm $safe --name pier-lab-net --entrypoint sleep nginx:alpine infinity >/dev/null
sleep 5
ids=$(docker inspect -f '{{.Id}}' $containers | tr '\n' ' ')

echo "== 1. values against docker stats"
for image in nginx:alpine postgres:17; do
    echo "-- awk from $image"
    docker run --rm $safe $reader -e "CGROUP_IDS=$ids" "$image" -test.v -test.run '^TestCgroupLab$' &
    docker stats --no-stream --format '{{.Name}} cpu={{.CPUPerc}} mem={{.MemUsage}} ({{.MemPerc}}) net={{.NetIO}}' $containers
    wait
done

echo "== 2. lifecycle over SSH"
docker run -d $safe --network=none --name pier-lab-cycle --entrypoint sleep nginx:alpine infinity >/dev/null
listing=$(docker inspect -f "{{.Id}}	{{.Name}}	nginx	running	Up	application	lab	dep" $containers pier-lab-cycle | sed 's#	/#	#')
docker run --rm $safe $reader --tmpfs /tmp:exec,size=8m -e "ROUNDS=${ROUNDS:-60}" -e "LAB_LISTING=$listing" \
    nginx:alpine -test.v -test.run '^TestCgroupSSHLab$' &
lab=$!
step() { sleep "$1"; echo "$(date +%T) $2"; shift 2; docker "$@" pier-lab-cycle >/dev/null; }
step 5 pause pause
step 4 unpause unpause
step 4 restart restart -t 1
step 6 stop stop -t 1
step 6 start start
step 8 remove rm -f
wait "$lab"
