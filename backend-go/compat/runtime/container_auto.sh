#!/usr/bin/env bash
# Run in a dedicated engine network namespace; never use a host business socket.
set -euo pipefail
cd "$(git rev-parse --show-toplevel)"
kind=${1:?docker or podman}
export RT_AUTO_MODE=${2:-container}
[[ $RT_AUTO_MODE == container || $RT_AUTO_MODE == compose || $RT_AUTO_MODE == tcp || $RT_AUTO_MODE == http ]]
labels=(--label com.docker.compose.project=readiness --label com.docker.compose.service=api)
worker=(--label com.docker.compose.project=readiness --label com.docker.compose.service=worker)
work=$(mktemp -d /data/temp/pi-task.XXXXXX)
export TMPDIR=$work TMP=$work TEMP=$work GOTMPDIR=$work
p=(podman --root "$work/graph" --runroot "$work/run" --tmpdir "$work/libpod" --network-config-dir "$work/networks" --events-backend none)
engine= pid=
cleanup() {
    if [[ -n $engine ]]; then podman rm -f -v "$engine" >/dev/null && ! podman container exists "$engine" || return 1; fi
    if [[ -n $pid ]]; then kill "$pid" 2>/dev/null || :; wait "$pid" || :; fi
    if [[ $kind == podman ]]; then "${p[@]}" rm --ignore -f -t 1 auto-probe auto-worker auto-extra auto-candidate >/dev/null || return 1; fi
    if findmnt -rn -o TARGET | grep -F "$work/" >/dev/null; then echo "mounts remain under $work" >&2; return 1; fi
    rm -rf -- "$work" && test ! -e "$work"
}
trap 'rc=$?; cleanup || exit 1; exit "$rc"' EXIT
trap 'exit 130' INT TERM
mkdir -m 700 "$work/socket" "$work/queue" "$work/networks"
ns=()
case $kind in
 docker)
    [[ ${RT_RUN_DOCKER_ACCEPTANCE:-0} == 1 ]]
    dind=docker.io/library/docker@sha256:686d2c5464787b0ca42420e0aa03a94fc9781ff9bf8b5ff947614b9fa4c3c3e0
    engine=$(podman run --pull=never -d --privileged --network=none -v "$work/socket:/owned:Z" -e DOCKER_TLS_CERTDIR= "$dind" dockerd --host=unix:///owned/engine.sock --userland-proxy=false)
    [[ $engine =~ ^[0-9a-f]{64}$ ]];ns=(nsenter -n -t "$(podman inspect -f '{{.State.Pid}}' "$engine")")
    owned() { podman exec "$engine" docker --host=unix:///owned/engine.sock "$@"; }
    for _ in {1..45}; do owned info >/dev/null 2>&1 && break; sleep 1; done
    podman exec "$engine" sh -ec 'cd /; tar cf - bin/busybox lib/ld-musl-* | docker --host=unix:///owned/engine.sock import - auto-fixture:local' >/dev/null
    run_fixture() { owned run -d --name "$1" -p 127.0.0.1::8080 "${@:2}" auto-fixture:local /bin/busybox sleep 240 >/dev/null; }
    ;;
 podman)
    [[ $(readlink /proc/self/ns/net) != "$(readlink /proc/1/ns/net)" ]] || { echo 'run podman acceptance with unshare -n' >&2;exit 2; }
    ip link set lo up
    image=docker.io/library/docker@sha256:686d2c5464787b0ca42420e0aa03a94fc9781ff9bf8b5ff947614b9fa4c3c3e0
    image=$(podman image inspect -f '{{.Id}}' "$image")
    podman save "$image" -o "$work/appliance.tar"; "${p[@]}" load -i "$work/appliance.tar" >/dev/null
    owned() { "${p[@]}" "$@"; }
    owned system service -t 0 "unix://$work/socket/engine.sock" >"$work/service.log" 2>&1 & pid=$!
    run_fixture() { owned run -d --pull=never --name "$1" --no-healthcheck -p 127.0.0.1::8080 "${@:2}" --entrypoint /bin/busybox "$image" sleep 240 >/dev/null; }
    ;;
 *) exit 2;;
esac
if [[ $RT_AUTO_MODE == http ]]; then
    # This engine has no external route. Use a non-protected destination to exercise the real HTTP policy.
    network_options=(); if [[ $kind == podman ]]; then network_options+=(--disable-dns); fi
    owned network create "${network_options[@]}" --subnet 11.0.0.0/24 readiness-probe >/dev/null
    labels+=(--network readiness-probe --ip 11.0.0.7)
fi
run_fixture auto-probe "${labels[@]}"
if [[ $RT_AUTO_MODE == compose ]]; then
    run_fixture auto-worker "${worker[@]}"
    owned inspect auto-worker | jq -e '.[0]' > "$work/worker.json"
fi
owned inspect auto-probe | jq -e '.[0]' > "$work/inspect.json"
jq -c '{healthcheck:.Config.Healthcheck,stateHealth:.State.Health,stateHealthcheck:.State.Healthcheck,ports:.NetworkSettings.Ports}' "$work/inspect.json"
port=$(jq -er '.NetworkSettings.Ports["8080/tcp"][0].HostPort' "$work/inspect.json")
if [[ $kind == podman && $RT_AUTO_MODE == container ]]; then
    (cd backend-go && RT_NATIVE_PORT_INSPECT="$work/inspect.json" RT_NATIVE_HOST_PORT="$port" RT_NATIVE_PORT_OUTPUT="$work/mappings.json" go test -mod=readonly ./internal/adapter/runtimeprobe -run '^TestDedicatedPodmanPublishedPort$' -count=1 -v)
    api=http://localhost/v4.0.0/libpod
    candidate=$(jq -n --arg id "$image" --slurpfile mappings "$work/mappings.json" '{name:"auto-candidate",image:$id,entrypoint:["/bin/busybox"],command:["sleep","240"],portmappings:$mappings[0]}' | curl -fsS --unix-socket "$work/socket/engine.sock" -H 'Content-Type: application/json' --data-binary @- "$api/containers/create" | jq -er .Id)
    [[ $candidate =~ ^[a-f0-9]{64}$ ]]
    owned inspect "$candidate" | jq -e --arg p "$port" '.[0] | .State.Running==false and (.HostConfig.PortBindings["8080/tcp"]==[{HostIp:"127.0.0.1",HostPort:$p}])' >/dev/null
fi
probe() { (cd backend-go && RT_AUTO_EXPECTED="$1" RT_AUTO_SOCKET="unix://$work/socket/engine.sock" RT_AUTO_INSPECT="$work/inspect.json" RT_ENGINE_KIND="$kind" "${ns[@]}" go test -mod=readonly ./repository/sqlite -run '^TestDedicatedContainerAutoProbe$' -count=1 -v); }
probe probe_connection_refused
if [[ $RT_AUTO_MODE == http ]]; then
    owned exec -d auto-probe /bin/busybox sh -c 'while :; do printf "HTTP/1.0 200 OK\r\nContent-Length: 5\r\n\r\nready" | /bin/busybox nc -l -p 8080; done'
else
    owned exec -d auto-probe /bin/busybox nc -lk -p 8080 -e /bin/busybox cat
fi
"${ns[@]}" bash -c 'for _ in {1..20}; do if (exec 3<>"/dev/tcp/127.0.0.1/$1") 2>/dev/null; then exit 0; fi; sleep 0.2; done; exit 1' -- "$port"
if [[ $RT_AUTO_MODE == compose ]]; then
    run_fixture auto-extra "${labels[@]}"
    probe extra_replica
    owned rm -f auto-extra >/dev/null
    probe rebound
fi
probe probe_passed
owned inspect auto-probe | jq -e --slurpfile old "$work/inspect.json" '.[0] as $n | $old[0] as $o | $n.Id==$o.Id and $n.Image==$o.Image and $n.State.StartedAt==$o.State.StartedAt and $n.State.Running' >/dev/null
if [[ $kind == podman && $RT_AUTO_MODE == container ]]; then
    owned stop -t 1 auto-probe >/dev/null
    owned start "$candidate" >/dev/null
    owned inspect "$candidate" | jq -e --arg p "$port" '.[0] | .State.Running and (.NetworkSettings.Ports["8080/tcp"]==[{HostIp:"127.0.0.1",HostPort:$p}])' >/dev/null
    owned exec -d "$candidate" /bin/busybox nc -lk -p 8080 -e /bin/busybox cat
    for _ in {1..20}; do if (exec 3<>"/dev/tcp/127.0.0.1/$port") 2>/dev/null; then break; fi; sleep 0.2; done
    exec 3<>"/dev/tcp/127.0.0.1/$port"; printf 'restored\n' >&3; read -r -t 3 answer <&3; [[ $answer == restored ]]; exec 3>&-
fi
if [[ $RT_AUTO_MODE == compose ]]; then
    owned inspect auto-worker | jq -e --slurpfile old "$work/worker.json" '.[0] as $n | $old[0] as $o | $n.Id==$o.Id and $n.Image==$o.Image and $n.State.StartedAt==$o.State.StartedAt and $n.Config==$o.Config' >/dev/null
fi
