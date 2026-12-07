# Sourced inside the dedicated, network-isolated DinD fixture only.
registry=docker.m.daocloud.io/library/registry@sha256:a3d8aaa63ed8681a604f1dea0aa03f100d5895b6a58ace528858a7b332415373
skopeo copy --retry-times 2 "docker://$registry" "docker-archive:$work/registry.tar:fixture-registry:2" >/dev/null
podman exec -i "$engine" docker --host=unix:///owned/docker.sock load < "$work/registry.tar" >/dev/null
docker_owned run -d --network=host --name registry fixture-registry:2 >/dev/null
for _ in {1..30}; do podman exec "$engine" wget -qO /dev/null http://127.0.0.1:5000/v2/ && break; sleep 1; done
repo=127.0.0.1:5000/review/app
docker_owned tag fixture:new "$repo:approved"
docker_owned push "$repo:approved" >/dev/null
pin=$(docker_owned image inspect --format '{{index .RepoDigests 0}}' "$repo:approved")
[[ $pin == "$repo@sha256:"* ]]
# Keep the approved manifest locally, but move the mutable tag back to the old image.
docker_owned tag fixture:old "$repo:approved"
docker_owned run --name update-source --network none -d --mount type=volume,src=fixture-persist,dst=/data,readonly --cap-drop NET_RAW -e REVIEW=retained fixture:old /bin/busybox sleep 300 >/dev/null
original=$(docker_owned inspect -f '{{.Id}} {{.Image}} {{.State.StartedAt}}' update-source)
podman exec "$engine" sh -ec 'cd /; tar cf - bin/busybox lib/ld-musl-* | docker --host=unix:///owned/docker.sock import --change "ENV UNREVIEWED=added" - "$1"' sh "$repo:rejected" >/dev/null
docker_owned push "$repo:rejected" >/dev/null
bad=$(docker_owned image inspect --format '{{index .RepoDigests 0}}' "$repo:rejected")
(cd backend-go && go test -mod=readonly -c -o "$work/docker-test" ./internal/adapter/runtimeprobe)
pid=$(podman inspect -f '{{.State.Pid}}' "$engine")
[[ $pid =~ ^[1-9][0-9]*$ && $(readlink "/proc/$pid/ns/net") != "$(readlink /proc/self/ns/net)" ]]
RT_DOCKER_UPDATE_DIR="$work/replay" RT_DOCKER_TEST_CERTS="$work/certs/client" RT_APPROVED_PIN="$pin" RT_REJECTED_PIN="$bad" nsenter -n -t "$pid" "$work/docker-test" -test.run '^TestDockerLiveUpdatePreflight$' -test.v
[[ $(docker_owned image inspect -f '{{.Id}}' "$pin") == "$(docker_owned image inspect -f '{{.Id}}' fixture:new)" && $(docker_owned image inspect -f '{{.Id}}' "$repo:approved") != "$(docker_owned image inspect -f '{{.Id}}' "$pin")" ]]
[[ $(jq -er .Image "$work/replay/update.json") == "$pin" ]]
candidate=$(curl -fsS --unix-socket "$work/socket/docker.sock" -H 'Content-Type: application/json' -d @"$work/replay/update.json" 'http://localhost/containers/create?name=update-candidate' | jq -er .Id)
docker_owned start "$candidate" >/dev/null
docker_owned inspect update-source "$candidate" | jq -e --arg id "$(docker_owned image inspect -f '{{.Id}}' fixture:new)" '.[0] as $a | .[1] as $b | $a.State.Running and $b.State.Running and $a.Image != $id and $b.Image==$id and ($a.Config|del(.Image))==($b.Config|del(.Image)) and $a.Mounts==$b.Mounts and $a.HostConfig.CapDrop==$b.HostConfig.CapDrop' >/dev/null
[[ $(docker_owned inspect -f '{{.Id}} {{.Image}} {{.State.StartedAt}}' update-source) == "$original" ]]
echo 'Docker mTLS preflight: approved digest used after retag; unreviewed defaults rejected; candidate and unchanged source independently inspected.'
