#!/usr/bin/env bash
# Compare the immutable Python release, never the current Python working tree.
set -euo pipefail
cd "$(git rev-parse --show-toplevel)"
base=82663477d113d09bbd1cba72a97372d28a1f375e
repo=reg.aoodc.com/dalamudx/releasetracker
index=sha256:d66137451da7190570f68009acfbd358af648bf52e811ffe12d59e52583c803f
manifest=sha256:b834576a9c161312cc0d145013e1f1eaf2aa2f94178097583f2225c054dbbe87
src=backend-go/compat/baseline
work=$(mktemp -d /data/temp/pi-task.XXXXXX)
export TMPDIR=$work TMP=$work TEMP=$work
p=(podman --root "$work/graph" --runroot "$work/run" --tmpdir "$work/libpod" --events-backend none)
cleanup() {
    "${p[@]}" rm -f -t 2 rt-empty rt-existing >/dev/null 2>&1 || true
    "${p[@]}" unmount --all >/dev/null 2>&1 || true
    if findmnt -rn -o TARGET | grep -F "$work/" >/dev/null; then
        echo "Refusing cleanup while mounts remain: $work" >&2; return 1
    fi
    rm -rf -- "$work" && test ! -e "$work"
}
trap 'rc=$?; cleanup || exit 1; exit "$rc"' EXIT
trap 'exit 130' INT TERM
skopeo inspect --raw "docker://$repo@$index" > "$work/index.json"
test "sha256:$(sha256sum "$work/index.json" | cut -d' ' -f1)" = "$index"
test "$(jq -r '.manifests[] | select(.platform.os=="linux" and .platform.architecture=="amd64") | .digest' "$work/index.json")" = "$manifest"
image="$repo@$manifest"
"${p[@]}" pull --quiet "$image" >&2
"${p[@]}" image inspect "$image" | jq -e '.[0] | .Architecture=="amd64" and .Os=="linux" and .Config.Entrypoint==["/app/backend/scripts/docker-entrypoint.sh"] and .Config.Cmd==["serve"]' >/dev/null
# Only baseline git objects and fresh private data directories are mounted.
mkdir "$work/source" "$work/empty" "$work/existing"
git archive "$base" VERSION backend/src backend/dbmate/migrations backend/scripts/docker-entrypoint.sh | tar -x -C "$work/source"
run=("${p[@]}" run --pull=never --network=none --no-healthcheck --cap-drop=ALL --security-opt=no-new-privileges)
for stage in empty existing; do
    name=rt-$stage
    args=(-v "$work/$stage:/app/backend/data:Z" -v "$work/source:/baseline:ro,z" -v "$PWD/$src/inspect.py:/probe.py:ro" )
    if [[ $stage == empty ]]; then cmd=migrate-and-serve; else cmd=serve; fi
    "${run[@]}" -d --name "$name" "${args[@]}" "$image" "$cmd" >/dev/null
    "${p[@]}" exec "$name" python /probe.py "$stage" > "$work/$stage.json"
    "${p[@]}" stop -t 30 "$name" >/dev/null
    "${p[@]}" rm "$name" >/dev/null
    "${run[@]}" --rm "${args[@]}" "$image" python -m releasetracker.cli audit-database >&2
    if [[ $stage == empty ]]; then
        cp -a "$work/empty/." "$work/existing/"
        "${run[@]}" --rm -v "$work/existing:/app/backend/data:Z" "$image" python -c "import sqlite3; db=sqlite3.connect('data/releases.db'); db.execute(\"INSERT INTO settings VALUES ('compat.baseline', 'synthetic', '2000-01-01T00:00:00Z')\"); db.commit()"
        keys_before=$(sha256sum "$work/existing/system-secrets.json" | cut -d' ' -f1)
    fi
done
test "$keys_before" = "$(sha256sum "$work/existing/system-secrets.json" | cut -d' ' -f1)"
cmp "$work/empty.json" "$work/existing.json"
jq --arg source "$base" --arg index "$repo@$index" --arg image "$image" '. + {source:$source,index:$index,image:$image,entrypoint:"/app/backend/scripts/docker-entrypoint.sh",default_command:"serve",verified:["empty:migrate-and-serve","existing:serve","audit-database:both","existing:retained-row-and-keys"]}' "$work/empty.json"
