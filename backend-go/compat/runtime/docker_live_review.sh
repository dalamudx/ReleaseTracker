# Sourced by run-oracle.sh; the released process receives inspect JSON, never a daemon socket.
[[ ${RT_RUN_DOCKER_ACCEPTANCE:-0} == 1 ]] || { echo 'Set RT_RUN_DOCKER_ACCEPTANCE=1 for dedicated DinD' >&2; exit 2; }
dind=docker.io/library/docker@sha256:686d2c5464787b0ca42420e0aa03a94fc9781ff9bf8b5ff947614b9fa4c3c3e0
mkdir -m 700 "$work/socket" "$work/data" "$work/replay" "$work/certs"
engine=$(podman run --pull=never -d --privileged --network=none -v "$work/socket:/owned:Z" -v "$work/certs:/certs:Z" -e DOCKER_TLS_CERTDIR=/certs -e DOCKER_TLS_SAN=IP:127.0.0.1 "$dind" --host=unix:///owned/docker.sock --bridge=none --iptables=false)
[[ $engine =~ ^[0-9a-f]{64}$ ]]
trap 'rc=$?; podman rm -f -v "$engine" >/dev/null && ! podman container exists "$engine" && cleanup || exit 1; exit "$rc"' EXIT
docker_owned() { podman exec "$engine" docker --host=unix:///owned/docker.sock "$@"; }
for _ in {1..60}; do docker_owned info >/dev/null 2>&1 && break; sleep 1; done
docker_owned info --format '{{.ID}}' > "$work/replay/daemon"
# Two local images from the DinD appliance, without registry requests or host files.
docker_owned volume create fixture-persist >/dev/null
docker_owned network create --internal fixture-net >/dev/null
docker_owned network create --internal --subnet 192.0.2.0/24 fixture-aux >/dev/null
for version in old new; do
    podman exec "$engine" sh -ec 'cd /; tar cf - bin/busybox lib/ld-musl-* | docker --host=unix:///owned/docker.sock import --change "LABEL version=$1" - "fixture:$1"' sh "$version" >/dev/null
    docker_owned run -d --network=fixture-net --network-alias fixture-api --mount type=volume,src=fixture-persist,dst=/data,readonly --read-only --pids-limit=100 --cap-drop=NET_RAW --name fixture -e "REVIEW=private-$version" "fixture:$version" /bin/busybox sleep 600 >/dev/null
    address=192.0.2.11; if [[ $version == old ]]; then address=192.0.2.10; fi
    docker_owned network connect --ip "$address" --alias fixture-peer fixture-aux fixture
    docker_owned inspect fixture > "$work/replay/$version.json"
    if [[ $version == old ]]; then docker_owned rm -f fixture >/dev/null; fi
done
printf 'unix://%s/socket/docker.sock' "$work" > "$work/replay/socket"
if [[ $1 == docker-live-update ]]; then
    source backend-go/compat/runtime/docker_live_update.sh
    exit 0
fi
docker_owned create --network=none --name fixture-group --label com.docker.compose.project=group --label com.docker.compose.service=api fixture:new /bin/busybox true >/dev/null
(cd backend-go && RT_ENGINE_TARGET_DIR="$work" RT_ENGINE_KIND=docker RT_ENGINE_CONTAINER="$(jq -er '.[0].Id' "$work/replay/new.json")" RT_ENGINE_IMAGE=fixture:new go test -mod=readonly ./repository/sqlite -run '^TestDedicatedEngineTargetHTTP$' -count=1 -v)
docker_owned tag fixture:new rt-proof:1.0
(cd backend-go && RT_ENGINE_KIND=docker RT_ENGINE_TARGET_DIR="$work" RT_ARTIFACT_IMAGE_ID="$(jq -er '.[0].Image' "$work/replay/new.json")" RT_ARTIFACT_TAG=rt-proof:1.0 go test -mod=readonly ./internal/adapter/runtimeprobe -run '^TestDedicatedEngineArtifact$' -count=1 -v)
(cd backend-go && RT_ENGINE_KIND=docker RT_ENGINE_TARGET_DIR="$work" RT_ENGINE_CONTAINER="$(jq -er '.[0].Id' "$work/replay/new.json")" RT_AUTO_SELECTED=runtime_native_fallback go test -mod=readonly ./internal/adapter/runtimeprobe -run '^TestDedicatedContainerAutoPorts$' -count=1 -v)
[[ $(docker_owned inspect --format '{{.State.Status}}' fixture-group) == created ]]
docker_owned rm fixture-group >/dev/null
# Only the dedicated daemon sees this project; no pulls or host engine access.
printf '%s\n' 'services:' '  worker:' '    image: fixture:old' '    network_mode: none' '    command: /bin/busybox sleep 600' '  api:' '    image: fixture:old' '    network_mode: none' '    depends_on: [worker]' '    command: /bin/busybox sleep 600' | podman exec -i "$engine" docker --host=unix:///owned/docker.sock compose -p review -f - up -d --pull never --scale api=2
docker_owned inspect review-api-2 review-worker-1 review-api-1 > "$work/replay/compose.json"
"${run[@]}" --rm -v "$work/data:/app/backend/data:Z" -v "$work/replay:/replay:Z" -v "$PWD/backend-go/compat/runtime/docker_review_oracle.py:/docker_review_oracle.py:ro" "$image" python /oracle.py
"${run[@]}" --rm -v "$work/replay:/replay:Z" "$image" cp -r /app/backend/static /replay/spa
(cd backend-go && RT_DOCKER_ADMISSION_DIR="$work/replay" go test -mod=readonly ./internal/adapter/runtimeprobe -run '^TestDedicatedDockerAdmissionState$' -count=1 -v)
(cd backend-go && RT_ENGINE_KIND=docker RT_COMPOSE_REVIEW_SOCKET="unix://$work/socket/docker.sock" go test -mod=readonly ./repository/sqlite -run '^TestDedicatedComposeTaskApproval$' -count=1 -v)
for name in review-api-1 review-api-2 review-worker-1; do
    [[ $(docker_owned inspect --format '{{.Id}} {{.Image}} {{.State.StartedAt}}' "$name") == "$(jq -er --arg n "/$name" '.[]|select(.Name==$n)|[.Id,.Image,.State.StartedAt]|join(" ")' "$work/replay/compose.json")" ]]
done
docker_owned rm -f review-api-2 review-api-1 review-worker-1 >/dev/null
volume_check() { (cd backend-go && RT_DOCKER_VOLUME_DB="$work/replay" go test -mod=readonly ./internal/adapter/runtimeprobe -run '^TestDockerLiveRecoveryVolumes$' -count=1 -v); }
docker_owned volume create fixture-data >/dev/null
volume_check
docker_owned volume rm fixture-data >/dev/null
RT_VOLUME_REMOVED=1 volume_check
[[ -z $(docker_owned volume ls -q --filter name=fixture-data) ]]
image_check() { (cd backend-go && RT_DOCKER_IMAGE_DB="$work/replay" go test -mod=readonly ./internal/adapter/runtimeprobe -run '^TestDockerLiveRecoveryImage$' -count=1 -v); }
old_id=$(jq -er '.[0].Image' "$work/replay/old.json")
docker_owned tag fixture:old fixture:retained
docker_owned tag fixture:new fixture:old
image_check
# A different endpoint holding the saved IP must prevent even preparing a replacement.
holder=$(docker_owned run -d --network fixture-aux --ip 192.0.2.10 --name fixture-holder fixture:new /bin/busybox sleep 600)
(cd backend-go && RT_ADDRESS_OCCUPIED=1 RT_DOCKER_CREATE_DB="$work/replay" go test -mod=readonly ./internal/adapter/runtimeprobe -run '^TestDockerLiveRecoveryCreate$' -count=1 -v)
[[ $(docker_owned inspect --format '{{.Id}} {{.State.StartedAt}} {{.State.Running}}' fixture) == "$(jq -r '.[0] | [.Id,.State.StartedAt]|join(" ")' "$work/replay/new.json") true" ]]
[[ $(docker_owned inspect --format '{{.State.Running}}' "$holder") == true ]]
docker_owned rm -f "$holder" >/dev/null
(cd backend-go && RT_DOCKER_CREATE_DB="$work/replay" go test -mod=readonly ./internal/adapter/runtimeprobe -run '^TestDockerLiveRecoveryCreate$' -count=1 -v)
# Exercise the prepared request under a different name; do not remove the currently reviewed container.
created=$(curl -fsS --unix-socket "$work/socket/docker.sock" -H 'Content-Type: application/json' -d @"$work/replay/create.json" 'http://localhost/containers/create?name=restored-copy' | jq -er .Id)
[[ $created =~ ^[0-9a-f]{64}$ ]]
docker_owned start "$created" >/dev/null
docker_owned inspect "$created" > "$work/replay/restored-copy.json"
jq -e --slurpfile old "$work/replay/old.json" '.[0] as $new | $old[0][0] as $saved | $new.State.Running and $new.Image==$saved.Image and ($new.Config | del(.Image))==($saved.Config | del(.Image)) and $new.HostConfig.NetworkMode==$saved.HostConfig.NetworkMode' "$work/replay/restored-copy.json" >/dev/null
jq -e --slurpfile old "$work/replay/old.json" '.[0] as $n | $old[0][0] as $s | $n.Mounts==$s.Mounts and ([$n.HostConfig | .ReadonlyRootfs,.PidsLimit,.CapDrop]==[$s.HostConfig | .ReadonlyRootfs,.PidsLimit,.CapDrop])' "$work/replay/restored-copy.json" >/dev/null
jq -e --slurpfile old "$work/replay/old.json" '.[0].NetworkSettings.Networks["fixture-net"] as $n | $old[0][0].NetworkSettings.Networks["fixture-net"] as $s | $n.NetworkID==$s.NetworkID and ($n.Aliases|index("fixture-api"))!=null' "$work/replay/restored-copy.json" >/dev/null
jq -e --slurpfile old "$work/replay/old.json" '.[0].NetworkSettings.Networks["fixture-aux"] as $n | $n.NetworkID==$old[0][0].NetworkSettings.Networks["fixture-aux"].NetworkID and ($n.Aliases|index("fixture-peer"))!=null' "$work/replay/restored-copy.json" >/dev/null
docker_owned rm -f "$created" >/dev/null
docker_owned image save fixture:retained > "$work/replay/retained.tar"
docker_owned image rm fixture:retained >/dev/null
[[ $(docker_owned image inspect --format '{{.Id}}' fixture:old) != "$old_id" ]]
RT_IMAGE_REMOVED=1 image_check
[[ $(docker_owned inspect --format '{{.Id}} {{.State.Running}}' fixture) == "$(jq -r '.[0].Id' "$work/replay/new.json") true" ]]
podman exec -i "$engine" docker --host=unix:///owned/docker.sock image load < "$work/replay/retained.tar" >/dev/null
(cd backend-go && TZ=UTC RT_DOCKER_REVIEW_DB="$work/replay" go test -mod=readonly ./repository/sqlite -run '^TestDockerLiveReviewSPA$' -count=1 -v)
[[ $(docker_owned inspect --format '{{.Image}} {{.State.Running}}' fixture) == "$old_id true" ]]
[[ $(docker_owned inspect --format '{{.Id}}' fixture) == "$(<"$work/replay/restored-id")" ]]
# The TLS listener is reachable only inside the private daemon's network namespace.
(cd backend-go && go test -mod=readonly -c -o "$work/docker-test" ./internal/adapter/runtimeprobe)
pid=$(podman inspect -f '{{.State.Pid}}' "$engine")
[[ $pid =~ ^[1-9][0-9]*$ && $(readlink "/proc/$pid/ns/net") != "$(readlink /proc/self/ns/net)" ]]
RT_DOCKER_CREATE_DB="$work/replay" RT_DOCKER_TEST_CERTS="$work/certs/client" RT_REPLACE_FIXTURE=1 nsenter -n -t "$pid" "$work/docker-test" -test.run '^TestDockerLiveRecoveryCreate$' -test.v
[[ $(docker_owned inspect --format '{{.Image}} {{.State.Running}}' fixture) == "$old_id true" ]]
# Replace the network, not the running fixture. Its new namesake cannot satisfy the saved network ID.
docker_owned inspect fixture | jq -e --slurpfile old "$work/replay/old.json" '.[0].NetworkSettings.Networks as $n | $old[0][0].NetworkSettings.Networks as $s | ($n|keys)==($s|keys) and all($s|keys[]; . as $k | $n[$k].NetworkID==$s[$k].NetworkID and ($n[$k].Aliases|sort)==($s[$k].Aliases|sort))' >/dev/null
docker_owned inspect fixture | jq -e '.[0].NetworkSettings.Networks["fixture-aux"] | .IPAMConfig.IPv4Address=="192.0.2.10" and .IPAddress=="192.0.2.10"' >/dev/null
original=$(docker_owned inspect -f '{{.Id}} {{.State.StartedAt}}' fixture)
docker_owned network disconnect fixture-aux fixture
docker_owned network rm fixture-aux >/dev/null
docker_owned network create --internal --subnet 192.0.2.0/24 fixture-aux >/dev/null
docker_owned network connect --alias fixture-peer fixture-aux fixture
RT_DOCKER_CREATE_DB="$work/replay" RT_DOCKER_TEST_CERTS="$work/certs/client" RT_REPLACED_NETWORK=1 nsenter -n -t "$pid" "$work/docker-test" -test.run '^TestDockerLiveRecoveryCreate$' -test.v
[[ $(docker_owned inspect -f '{{.Id}} {{.State.StartedAt}} {{.State.Running}}' fixture) == "$original true" ]]
# A name reused after preflight must not make the captured create request runnable on the wrong network.
if candidate=$(curl -fsS --unix-socket "$work/socket/docker.sock" -H 'Content-Type: application/json' -d @"$work/replay/create.json" 'http://localhost/containers/create?name=drift-copy' | jq -er .Id); then
    [[ $candidate =~ ^[0-9a-f]{64}$ ]]
    if docker_owned start "$candidate"; then echo 'stale request started on a replacement network' >&2; exit 1; fi
    docker_owned rm "$candidate" >/dev/null
fi
