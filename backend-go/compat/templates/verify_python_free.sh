#!/usr/bin/env bash
# Verifies the Go render-template subcommand in an isolated FROM scratch image with zero Python.
set -euo pipefail
cd "$(git rev-parse --show-toplevel)"

work=$(mktemp -d /data/temp/pi-task.XXXXXX)
export TMPDIR=$work TMP=$work TEMP=$work
p=(podman --root "$work/graph" --runroot "$work/run" --tmpdir "$work/libpod" --events-backend none)
cleanup() {
    "${p[@]}" rm -f -t 1 nopy-tpl >/dev/null 2>&1 || true
    "${p[@]}" rmi -f localhost/rt-nopy-tpl:verify >/dev/null 2>&1 || true
    if findmnt -rn -o TARGET | grep -F "$work/" >/dev/null; then
        echo "Mounted: $work" >&2
        return 1
    fi
    rm -rf -- "$work" && test ! -e "$work"
}
trap 'rc=$?; cleanup || exit 1; exit "$rc"' EXIT
trap 'exit 130' INT TERM

mkdir -p "$work/ctx"
(cd backend-go && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o "$work/ctx/releasetracker" ./cmd/releasetracker)
(cd backend-go && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go test -c -o "$work/ctx/render.test" ./internal/adapter/templates)
cp backend-go/compat/templates/release.json "$work/ctx/release.json"

cat > "$work/ctx/Containerfile" <<'EOF'
FROM scratch
COPY releasetracker /releasetracker
COPY render.test /render.test
COPY release.json /release.json
ENTRYPOINT ["/render.test"]
EOF

"${p[@]}" build --quiet -t localhost/rt-nopy-tpl:verify -f "$work/ctx/Containerfile" "$work/ctx"
"${p[@]}" run --rm --name nopy-tpl --network=none --cap-drop=ALL --security-opt=no-new-privileges \
    -e RT_RENDER_BIN=/releasetracker \
    -e RT_TEMPLATE_VECTORS=/release.json \
    localhost/rt-nopy-tpl:verify -test.v -test.count=1
