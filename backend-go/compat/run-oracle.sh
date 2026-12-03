#!/usr/bin/env bash
# The oracle never mounts a real instance, the repository tree, or a runtime socket.
set -euo pipefail
cd "$(git rev-parse --show-toplevel)"
case ${1:-} in
    vectors) entry=backend-go/compat/vectors/oracle.py ;;
    templates) entry=backend-go/compat/templates/oracle.py ;;
    inventory) entry=backend-go/compat/inventory/oracle.py ;;
    benchmark) entry=backend-go/compat/benchmark/oracle.py ;;
    fixture) entry=backend-go/compat/fixture/oracle.py ;;
    *) echo 'usage: bash backend-go/compat/run-oracle.sh {vectors|templates|inventory|benchmark|fixture}' >&2; exit 2 ;;
esac
image=$(jq -er .image backend-go/compat/baseline/release.json)
work=$(mktemp -d /data/temp/pi-task.XXXXXX)
export TMPDIR=$work TMP=$work TEMP=$work
p=(podman --root "$work/graph" --runroot "$work/run" --tmpdir "$work/libpod" --events-backend none)
cleanup() {
    "${p[@]}" rm -f -t 1 oracle >/dev/null 2>&1 || true
    if findmnt -rn -o TARGET | grep -F "$work/" >/dev/null; then echo "Mounted: $work" >&2; return 1; fi
    rm -rf -- "$work" && test ! -e "$work"
}
trap 'rc=$?; cleanup || exit 1; exit "$rc"' EXIT
trap 'exit 130' INT TERM
"${p[@]}" pull --quiet "$image" >&2
run=("${p[@]}" run --name oracle --pull=never --network=none --no-healthcheck --cap-drop=ALL --security-opt=no-new-privileges -v "$PWD/$entry:/oracle.py:ro")
if [[ $1 == benchmark ]]; then
    mkdir "$work/data"
    run+=(--cpus=1 --memory=512m --memory-swap=512m -v "$work/data:/app/backend/data:Z" -e "IMAGE_SIZE=$("${p[@]}" image inspect --format '{{.Size}}' "$image")" -e "IMAGE=$image")
    for mode in migrate-and-serve serve; do
        start=$(python -c 'import time; print(time.monotonic())')
        "${run[@]}" -d "$image" "$mode" >/dev/null
        timeout 95 "${p[@]}" exec oracle python /oracle.py ready "$start" > "$work/$mode.json"
        "${p[@]}" stop -t 15 oracle >/dev/null
        "${p[@]}" rm oracle >/dev/null
    done
    "${run[@]}" --rm "$image" python /oracle.py workload | jq --slurpfile empty "$work/migrate-and-serve.json" --slurpfile existing "$work/serve.json" '. + {empty:$empty[0],existing:$existing[0]}'
else
    "${run[@]}" --rm "$image" python /oracle.py
fi
