#!/usr/bin/env bash
# Reproducible M0 fixed-resource performance replay for the pure Go release-candidate image.
# Uses an isolated Podman store under /data/temp and cleans up every container, image, and directory on exit.
set -euo pipefail

repo=$(git rev-parse --show-toplevel)
cd "$repo"

mkdir -p /data/temp
work=$(mktemp -d /data/temp/pi-task.XXXXXX)
export TMPDIR="$work" TMP="$work" TEMP="$work"

rc_image=${RC_IMAGE:-localhost/releasetracker-go-bench:latest}
out_file=${BENCH_OUT:-}
p=(podman --root "$work/store" --runroot "$work/run")

cleanup() {
    set +e
    "${p[@]}" rm -f bench-go >/dev/null 2>&1 || true
    "${p[@]}" system reset --force >/dev/null 2>&1 || true
    rm -rf "$work"
}
trap cleanup EXIT

echo "==> [1/4] Building static Go benchmark probe..."
(cd backend-go && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -mod=readonly -o "$work/go_bench" ./compat/benchmark/cmd/go_bench)

echo "==> [2/4] Building pure Go RC image (linux/amd64)..."
for attempt in 1 2 3 4 5; do "${p[@]}" build --retry=5 --retry-delay=3s --format docker --platform linux/amd64 -f Dockerfile.go -t "$rc_image" . >/dev/null && break; echo "build attempt $attempt failed, retrying in 5s..." >&2; sleep 5; done
img_size=$("${p[@]}" image inspect --format '{{.Size}}' "$rc_image")

echo "==> [3/4] Measuring empty (migrate-and-serve) and existing (serve) readiness + idle RSS at 1 CPU / 512 MiB..."
mkdir -m 700 "$work/data"
run_args=(
    "${p[@]}" run
    --name bench-go
    --network none
    --cpus=1
    --memory=512m
    --memory-swap=512m
    -v "$work/data:/app/backend/data:Z"
    -v "$work/go_bench:/go_bench:ro,Z"
    -e "IMAGE_SIZE=$img_size"
    -e "IMAGE=$rc_image"
)

for mode in migrate-and-serve serve; do
    start_ns=$(date +%s%N)
    "${run_args[@]}" -d "$rc_image" "$mode" >/dev/null
    timeout 95 "${p[@]}" exec bench-go /go_bench ready "$start_ns" > "$work/$mode.json"
    "${p[@]}" stop -t 15 bench-go >/dev/null
    "${p[@]}" rm bench-go >/dev/null
done

echo "==> [4/4] Measuring 512-task queue pagination, claim, and 50ms lock wait at 1 CPU / 512 MiB..."
"${run_args[@]}" --rm --entrypoint /go_bench "$rc_image" workload > "$work/workload.json"

result=$(jq --slurpfile empty "$work/migrate-and-serve.json" --slurpfile existing "$work/serve.json" '. + {empty:$empty[0],existing:$existing[0]}' "$work/workload.json")
echo "$result"
if [[ -n "$out_file" ]]; then
    printf '%s\n' "$result" > "$out_file"
fi
