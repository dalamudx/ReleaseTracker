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
run_replace() { RT_APPROVED_PIN="$pin" RT_DOCKER_UPDATE_DIR="$work/replay" RT_DOCKER_TEST_CERTS="$work/certs/client" RT_DOCKER_REPLACE_MODE="$1" nsenter -n -t "$pid" "$work/docker-test" -test.run '^TestDockerLiveUpdatePreflight$' -test.v; }
run_replace retag
[[ -z $(docker_owned ps -aq --filter name=rt-candidate-) ]]
for failure in late-retag receipt; do
    docker_owned tag fixture:new "$repo:approved"
    run_replace "$failure"
    stopped=$(docker_owned ps -aq --filter name=rt-candidate-)
    [[ $stopped =~ ^[0-9a-f]{12}$ && $(docker_owned inspect -f '{{.State.Status}}' "$stopped") == created ]]
    if [[ $failure == late-retag ]]; then [[ $(docker_owned inspect -f '{{.Image}}' "$stopped") == "$(docker_owned image inspect -f '{{.Id}}' fixture:old)" ]]; fi
    [[ $(docker_owned inspect -f '{{.Id}} {{.Image}} {{.State.StartedAt}}' update-source) == "$original" ]]
    docker_owned rm "$stopped" >/dev/null
done
docker_owned inspect update-source > "$work/replay/before-update.json"
if ! run_replace success; then
    # Print differing field names/types only, never raw inspect configuration.
    cid=$(docker_owned ps -aq --filter name=rt-candidate-)
    if [[ $cid =~ ^[0-9a-f]{12}$ ]]; then docker_owned inspect "$cid" | jq -c --slurpfile old "$work/replay/before-update.json" '.[0].HostConfig as $n|$old[0][0].HostConfig as $o|[$o|keys[]|. as $k|select($o[$k]!=$n[$k])|[$k,($o[$k]|type),($n[$k]|type)]]' >&2; fi
    exit 1
fi
docker_owned inspect update-source | jq -e --arg id "$(cat "$work/replay/updated-id")" --arg iid "$(docker_owned image inspect -f '{{.Id}}' fixture:new)" --arg target "$repo:approved" --slurpfile before "$work/replay/before-update.json" '.[0] as $n | $before[0][0] as $o | $n.Id==$id and $n.Id!=$o.Id and $n.State.Running and $n.Image==$iid and $n.Config.Image==$target and $n.Mounts==$o.Mounts and $n.Config.Env==$o.Config.Env and $n.Config.Labels["releasetracker.io/deployment-id"]=="run"' >/dev/null
[[ -z $(docker_owned ps -aq --filter "id=${original%% *}") ]]
echo 'Docker mTLS replacement: moved tag and rejected receipt protected source; acknowledged candidate replaced original by exact ID.'
# Exercise the forward path with the two saved network identities, aliases and an explicitly assigned address.
docker_owned rm -f update-source >/dev/null
docker_owned run --network fixture-net --network-alias update-api --name update-source -d fixture:old /bin/busybox sleep 300 >/dev/null
docker_owned network connect --ip 192.0.2.30 --alias update-peer fixture-aux update-source
net_state() { docker_owned inspect update-source | jq -cS '.[0].NetworkSettings.Networks|with_entries(.value|={NetworkID,Aliases:(.Aliases|sort),IPAMConfig})'; }
before_net=$(net_state); run_replace success; [[ $(net_state) == "$before_net" ]]
docker_owned inspect update-source | jq -e --arg id "$(docker_owned image inspect -f '{{.Id}}' fixture:new)" '.[0]|.State.Running and .Image==$id and .NetworkSettings.Networks["fixture-aux"].IPAddress=="192.0.2.30"' >/dev/null
compose_fixture() {
    for member in api-1 api-2 worker-1; do
        docker_owned run -d --name "review-$member" --network none --label com.docker.compose.project=review-group --label "com.docker.compose.service=${member%-*}" --label "com.docker.compose.container-number=${member##*-}" fixture:old /bin/busybox sleep 300 >/dev/null
    done
}
compose_state() { docker_owned inspect -f '{{.Id}} {{.Image}} {{.State.StartedAt}}' "$@"; }
compose_test() { RT_COMPOSE_REPLACE="$1" RT_DOCKER_UPDATE_DIR="$work/replay" RT_DOCKER_TEST_CERTS="$work/certs/client" RT_APPROVED_PIN="$pin" nsenter -n -t "$pid" "$work/docker-test" -test.run '^TestDedicatedDockerComposeSelectedMembers$' -test.v; }
(cd backend-go && go test -mod=readonly -c -o "$work/docker-queue-test" ./repository/sqlite)
for mode in restore reject-restore reject-second success rebind; do
    compose_fixture
    before=$(compose_state review-api-1 review-api-2 review-worker-1)
    compose_test ''
    compose_test deny
    [[ $(compose_state review-api-1 review-api-2 review-worker-1) == "$before" ]]
    worker=$(docker_owned inspect review-worker-1 | jq -c '.[0]|[.Id,.Image,.State.StartedAt,.Config,.HostConfig,.Mounts,.NetworkSettings.Networks]')
    old2=$(compose_state review-api-2)
    (cd backend-go/repository/sqlite && RT_DOCKER_QUEUE_DIR="$work" RT_APPROVED_PIN="$pin" RT_DOCKER_QUEUE_SOURCE="${old2%% *}" RT_DOCKER_QUEUE_COMPOSE="$mode" nsenter -n -t "$pid" "$work/docker-queue-test" -test.run '^TestDedicatedDockerQueueUpdate$' -test.v)
    if [[ $mode == success ]]; then
        "${run[@]}" --rm -v "$work/replay:/replay:ro,Z" -v "$PWD/backend-go/compat/runtime/docker_group_readback.py:/readback.py:ro" "$image" python /readback.py
    fi
    mapfile -t receipts <"$work/group-receipt"
    [[ $(docker_owned inspect review-worker-1 | jq -c '.[0]|[.Id,.Image,.State.StartedAt,.Config,.HostConfig,.Mounts,.NetworkSettings.Networks]') == "$worker" ]]
    slots=(1)
    if [[ $mode == reject-second ]]; then
        [[ $(compose_state review-api-2) == "$old2" && $(docker_owned inspect -f '{{.State.Status}}' "rt-candidate-${old2%% *}") == created ]]
        docker_owned rm "rt-candidate-${old2%% *}" >/dev/null
    else slots+=(2); fi
    if [[ $mode == restore || $mode == reject-restore ]]; then
        for slot in 1 2; do
            expected=$(jq -r --argjson n "$((slot-1))" '.[$n] // empty' "$work/restored-members")
            if [[ -n $expected ]]; then
                [[ $(docker_owned inspect -f '{{.Id}} {{.Image}} {{.State.Running}}' "review-api-$slot") == "$expected $(docker_owned image inspect -f '{{.Id}}' fixture:old) true" ]]
                [[ -z $(docker_owned ps -aq --filter "id=${receipts[slot-1]}") ]]
                docker_owned inspect "review-api-$slot" | jq -e --arg n "$slot" '.[0]|.Config.Labels["com.docker.compose.service"]=="api" and .Config.Labels["com.docker.compose.container-number"]==$n and .Config.Labels["releasetracker.io/deployment-id"]==null and .HostConfig.NetworkMode=="none" and .Config.Cmd==["/bin/busybox","sleep","300"]' >/dev/null
            else
                [[ $mode == reject-restore && $slot == 2 && $(docker_owned inspect -f '{{.Id}} {{.Image}} {{.State.Running}}' review-api-2) == "${receipts[1]} $(docker_owned image inspect -f '{{.Id}}' fixture:new) true" ]]
                [[ $(docker_owned inspect -f '{{.State.Status}}' "rt-restore-${receipts[1]}") == created ]]
                docker_owned rm "rt-restore-${receipts[1]}" >/dev/null
            fi
        done
        slots=()
    fi
    for slot in "${slots[@]}"; do
        docker_owned inspect "review-api-$slot" | jq -e --arg cid "${receipts[slot-1]}" --arg owner "${receipts[2]}" --arg iid "$(docker_owned image inspect -f '{{.Id}}' fixture:new)" --arg slot "$slot" --arg pin "$pin" '.[0]|.Id==$cid and .State.Running and .Image==$iid and .Config.Image==$pin and .Config.Labels["com.docker.compose.container-number"]==$slot and .Config.Labels["com.docker.compose.service"]=="api" and .Config.Labels["releasetracker.io/deployment-id"]==$owner' >/dev/null
    done
    docker_owned rm -f review-api-1 review-api-2 review-worker-1 >/dev/null
done
for failure in 1 rebind 0 rollback; do
    src=$(docker_owned run -d --name queue-source --network none -e REVIEW=preserved fixture:old /bin/busybox sleep 300)
    before=$(docker_owned inspect -f '{{.Id}} {{.Image}} {{.State.StartedAt}}' "$src")
    (cd backend-go/repository/sqlite && RT_DOCKER_QUEUE_DIR="$work" RT_APPROVED_PIN="$pin" RT_DOCKER_QUEUE_SOURCE="$src" RT_DOCKER_FAIL_RECEIPT="$failure" nsenter -n -t "$pid" "$work/docker-queue-test" -test.run '^TestDedicatedDockerQueueUpdate$' -test.v)
    if [[ $failure == 1 ]]; then
        [[ $(docker_owned inspect -f '{{.Id}} {{.Image}} {{.State.StartedAt}}' queue-source) == "$before" ]]
        [[ $(docker_owned inspect -f '{{.State.Status}}' "rt-candidate-$src") == created ]]
        docker_owned rm "rt-candidate-$src" >/dev/null
        docker_owned rm -f "$src" >/dev/null
    elif [[ $failure == rollback ]]; then
        old_image=$(docker_owned image inspect -f '{{.Id}}' fixture:old)
        [[ $(docker_owned inspect -f '{{.Id}} {{.Image}} {{.Config.Image}} {{.State.Running}}' queue-source) == "$(<"$work/restored-id") $old_image $old_image true" ]]
        [[ -z $(docker_owned ps -aq --filter "id=$(<"$work/queue-receipt")") ]]
        docker_owned inspect queue-source | jq -e '.[0] | (.Config.Env|index("REVIEW=preserved")) != null and .HostConfig.NetworkMode=="none"' >/dev/null
        docker_owned rm -f "$(<"$work/restored-id")" >/dev/null
    else
        [[ $(docker_owned inspect -f '{{.Id}} {{.Config.Image}} {{.Image}} {{.State.Running}}' queue-source) == "$(<"$work/queue-receipt") $pin $(docker_owned image inspect -f '{{.Id}}' fixture:new) true" ]]
        docker_owned rm -f "$(<"$work/queue-receipt")" >/dev/null
    fi
done
