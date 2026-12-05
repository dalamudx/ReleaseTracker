#!/usr/bin/env bash
# No host runtime socket, container or shared Podman graph is used.
set -euo pipefail
cd "$(git rev-parse --show-toplevel)/backend-go"
work=$(mktemp -d /data/temp/pi-task.XXXXXX)
export TMPDIR=$work TMP=$work TEMP=$work
pid=''
cleanup(){
    if [[ -n $pid ]]; then kill "$pid" 2>/dev/null || :; wait "$pid" 2>/dev/null || :; fi
    if findmnt -rn -o TARGET | grep -F "$work/" >/dev/null; then echo "Mounted: $work" >&2; return 1; fi
    rm -rf -- "$work" && test ! -e "$work"
}
trap 'rc=$?; cleanup || exit 1; exit "$rc"' EXIT
trap 'exit 130' INT TERM
socket="$work/podman.sock"
podman --root "$work/graph" --runroot "$work/run" --tmpdir "$work/libpod" --events-backend none system service -t 0 "unix://$socket" > "$work/service.log" 2>&1 &
pid=$!
for _ in {1..100}; do curl --max-time 1 -fs --unix-socket "$socket" http://localhost/_ping >/dev/null && break; sleep .1; done
RT_ISOLATED_PODMAN="$socket" go test -mod=readonly -race ./internal/adapter/runtimeprobe -run '^Test(Engine|IsolatedPodman)' -count=1
