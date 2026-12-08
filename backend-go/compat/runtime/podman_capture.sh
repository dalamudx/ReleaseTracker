# Sourced by run-oracle.sh; only the task's graph and service socket are used.
mkdir -m 700 "$work/replay" "$work/data"
"${p[@]}" system service -t 0 "unix://$work/native.sock" >"$work/service.log" 2>&1 &
service_pid=$!
trap 'rc=$?; kill "$service_pid" 2>/dev/null || :; wait "$service_pid" 2>/dev/null || :; "${p[@]}" rm --ignore -f -t 1 fixture restored fixture-group approval >/dev/null && cleanup || exit 1; exit "$rc"' EXIT
versions=(current)
if [[ $1 == podman-live-review ]]; then versions=(saved current); fi
fixture_image=$image
for version in "${versions[@]}"; do
    memory=96m; quota=70000; if [[ $version == saved ]]; then memory=80m; quota=45000; fi
    fixture=$("${p[@]}" run --name fixture --pull=never --network=none --no-healthcheck --cap-drop=ALL --read-only --pids-limit=80 --cpu-period=100000 --cpu-quota="$quota" --cpu-shares=512 --memory="$memory" --memory-reservation=48m --memory-swap=128m -e "REVIEW=private-$version" --label releasetracker.io/managed-by=installation --label releasetracker.io/target-id=executor:4 --label releasetracker.io/schema=1 --entrypoint /bin/sleep -d "$fixture_image" 300)
    curl -fsS --retry 12 --retry-all-errors --retry-delay 1 --unix-socket "$work/native.sock" "http://localhost/v4.0.0/libpod/containers/$fixture/json" > "$work/native.json"
    if [[ $version == current ]]; then (cd backend-go && RT_ENGINE_KIND=podman RT_ENGINE_TARGET_DIR="$work" RT_ENGINE_CONTAINER="$fixture" RT_ARTIFACT_IMAGE_ID="$(jq -er '.Image' "$work/native.json")" go test -mod=readonly ./internal/adapter/runtimeprobe -run '^TestDedicatedPodmanMTLSInspect$' -count=1 -v); fi
    "${p[@]}" create --name fixture-group --network=none --label com.docker.compose.project=group --label com.docker.compose.service=api --entrypoint /bin/true "$fixture_image" >/dev/null
    (cd backend-go && RT_ENGINE_TARGET_DIR="$work" RT_ENGINE_KIND=podman RT_ENGINE_CONTAINER="$fixture" RT_ENGINE_IMAGE="$(jq -er '.Config.Image // .ImageName' "$work/native.json")" go test -mod=readonly ./repository/sqlite -run '^TestDedicatedEngineTargetHTTP$' -count=1 -v)
    "${p[@]}" tag "$fixture_image" localhost/rt-proof:1.0
    (cd backend-go && RT_ENGINE_KIND=podman RT_ENGINE_TARGET_DIR="$work" RT_ARTIFACT_IMAGE_ID="$(jq -er '.Image' "$work/native.json")" RT_ARTIFACT_TAG=localhost/rt-proof:1.0 go test -mod=readonly ./internal/adapter/runtimeprobe -run '^TestDedicatedEngineArtifact$' -count=1 -v)
    (cd backend-go && RT_ENGINE_KIND=podman RT_ENGINE_TARGET_DIR="$work" RT_ENGINE_CONTAINER="$fixture" RT_AUTO_SELECTED="$(jq -er 'if (.State.Health|type)=="object" or ((.Config.Healthcheck|type)=="object" and .Config.Healthcheck.Test != ["NONE"]) then "runtime_native_healthcheck" else "runtime_native_fallback" end' "$work/native.json")" go test -mod=readonly ./internal/adapter/runtimeprobe -run '^TestDedicatedContainerAutoPorts$' -count=1 -v)
    [[ $("${p[@]}" inspect --format '{{.State.Status}}' fixture-group) == created || $("${p[@]}" inspect --format '{{.State.Status}}' fixture-group) == configured ]]
    "${p[@]}" rm fixture-group >/dev/null
    if [[ $version == current ]]; then
        # The committed review image inherits the recovery fixture's ownership labels.
        approval=$("${p[@]}" run --name approval --pull=never --network=none --read-only --cap-drop=ALL --entrypoint /bin/sleep -d "$image" 120)
        approval_image=$("${p[@]}" inspect approval | jq -er '.[0] | .Config.Image // .ImageName')
        (cd backend-go && RT_ENGINE_TARGET_DIR="$work" RT_ENGINE_CONTAINER="$approval" RT_ENGINE_IMAGE="$approval_image" go test -mod=readonly ./repository/sqlite -run '^TestDedicatedPodmanTaskApproval$' -count=1 -v)
        [[ $("${p[@]}" inspect --format '{{.Id}} {{.State.Running}}' approval) == "$approval true" ]]
        "${p[@]}" rm -f -t 1 approval >/dev/null
    fi
    curl -fsS --unix-socket "$work/native.sock" 'http://localhost/v4.0.0/libpod/info' > "$work/info.json"
    "${run[@]}" --rm -v "$work/info.json:/info.json:ro" -v "$work/native.json:/native.json:ro" "$image" python /oracle.py > "$work/engine-capture.json"
    jq -e '.[] | select(.name=="isolated-native") | .snapshot' "$work/engine-capture.json" > "$work/replay/$version.json"
    if [[ $version == saved ]]; then
        fixture_image=localhost/rt-podman-review:current
        "${p[@]}" commit --pause=false --change 'LABEL review.image=current' "$fixture" "$fixture_image" >/dev/null
        "${p[@]}" rm -f -t 1 "$fixture" >/dev/null
    fi
done
(cd backend-go && RT_ENGINE_CAPTURE="$work/engine-capture.json" RT_CAPTURE_SOCKET="$work/native.sock" RT_NATIVE_CREATE="$work/create.json" go test -mod=readonly ./internal/adapter/runtimeprobe -run '^TestReleasedEngineCapture$' -count=1 -v)
# Exercise the rendered spec on a sibling; leave the recorded member untouched for the UI review.
api=http://localhost/v4.0.0/libpod
restored=$(jq '.name="restored"' "$work/create.json" | curl -sS --unix-socket "$work/native.sock" -H 'Content-Type: application/json' --data-binary @- "$api/containers/create" | jq -er 'if .Id then .Id else error(.message) end')
[[ $restored =~ ^[0-9a-f]{64}$ && $restored != "$fixture" ]]
"${p[@]}" start "$restored" >/dev/null
"${p[@]}" inspect "$restored" "$fixture" | jq -e '
    def projection: {Image, Env:(.Config.Env|sort), Labels:.Config.Labels, Cmd:.Config.Cmd, Entrypoint:.Config.Entrypoint, Healthcheck:.Config.Healthcheck, Hostname:.Config.Hostname, WorkingDir:.Config.WorkingDir, ReadonlyRootfs:.HostConfig.ReadonlyRootfs, PidsLimit:.HostConfig.PidsLimit, Memory:.HostConfig.Memory, Reservation:.HostConfig.MemoryReservation, Swap:.HostConfig.MemorySwap, Quota:.HostConfig.CpuQuota, Period:.HostConfig.CpuPeriod, Shares:.HostConfig.CpuShares, NetworkMode:.HostConfig.NetworkMode};
    (.[0]|projection) as $got | (.[1]|projection) as $want |
    [$want|keys[]|select($got[.]!=$want[.])] as $diff |
    if ($diff|length)>0 then error("runtime differs in " + ($diff|join(","))) else .[0].State.Running end' >/dev/null
[[ $("${p[@]}" inspect --format '{{.Id}} {{.State.Running}}' fixture) == "$fixture true" ]]
if [[ $1 == podman-live-review ]]; then
    printf 'unix://%s/native.sock' "$work" > "$work/replay/socket"
    "${p[@]}" run --name oracle --rm --pull=never --network=none --no-healthcheck --cap-drop=ALL -v "$PWD/backend-go/compat/management/snapshot_locks.py:/oracle.py:ro" -v "$work/data:/app/backend/data:Z" -v "$work/replay:/replay:Z" "$image" python /oracle.py
    "${run[@]}" --rm -v "$work/replay:/replay:Z" "$image" cp -r /app/backend/static /replay/spa
    [[ $(jq -er .recovery_evidence.image_id "$work/replay/current.json") != $(jq -er .recovery_evidence.image_id "$work/replay/saved.json") ]]
    (cd backend-go && TZ=UTC RT_PODMAN_REVIEW_DB="$work/replay" go test -mod=readonly ./repository/sqlite -run '^TestPodmanLiveRecoveryReview$' -count=1 -v)
    [[ $("${p[@]}" inspect --format '{{.Id}} {{.State.Running}}' fixture) == "$(<"$work/replay/restored-id") true" && $(<"$work/replay/restored-id") != "$fixture" ]]
    "${p[@]}" inspect fixture | jq -e --slurpfile saved "$work/replay/saved.json" '.[0] as $live | ($live.Image|ltrimstr("sha256:"))==($saved[0].recovery_evidence.image_id|ltrimstr("sha256:")) and $live.HostConfig.CpuQuota==45000 and $live.HostConfig.CpuPeriod==100000 and $live.HostConfig.CpuShares==512 and $live.HostConfig.Memory==83886080 and $live.HostConfig.MemoryReservation==50331648 and $live.HostConfig.MemorySwap==134217728 and ($live.Config.Env|index("REVIEW=private-saved")!=null)' >/dev/null
fi
