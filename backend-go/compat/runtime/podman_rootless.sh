#!/usr/bin/env bash
# Exercise a native rootless service. No daemon socket, subordinate ID range or registry is required.
set -euo pipefail
[[ ${RT_RUN_ROOTLESS_PODMAN_TESTS:-} == 1 && $(id -u) == 0 ]] || { echo 'requires opt-in and a disposable host with runuser' >&2; exit 2; }
cd "$(git rev-parse --show-toplevel)"
work=$(mktemp -d /data/temp/pi-task.XXXXXX)
export TMPDIR=$work/build TMP=$work/build TEMP=$work/build GOTMPDIR=$work/build
u=$work/user
svc=''
p=(runuser -u nobody -- env -i PATH=/usr/bin:/bin HOME="$u/home" TMPDIR="$u/tmp" TMP="$u/tmp" TEMP="$u/tmp" XDG_RUNTIME_DIR="$u/runtime" podman --cgroup-manager=cgroupfs --storage-driver=vfs --root "$u/graph" --runroot "$u/run" --tmpdir "$u/libpod" --events-backend none)
cleanup() {
    if [[ -n $svc ]]; then kill "$svc" 2>/dev/null || :; wait "$svc" 2>/dev/null || :; fi
    if [[ -d $u/graph ]]; then
        "${p[@]}" pod rm --ignore -f -t 1 review >/dev/null && "${p[@]}" rm -f --ignore -t 1 approval worker retained static-proof "rt-retired-${RT_RETAINED_CONTAINER:-unused}" "rt-candidate-${RT_RETAINED_CONTAINER:-unused}" >/dev/null && "${p[@]}" system migrate >/dev/null || return 1
    fi
    if findmnt -rn -o TARGET | grep -F "$work/" >/dev/null; then echo "Mounted: $work" >&2; return 1; fi
    rm -rf -- "$work" && test ! -e "$work"
}
trap 'rc=$?; cleanup || { echo "Cleanup failed: $work" >&2; exit 1; }; exit "$rc"' EXIT
trap 'exit 130' INT TERM
chmod 711 "$work"
mkdir -m 700 "$work/build"
install -d -m 700 -o nobody -g "$(id -gn nobody)" "$u" "$u/home" "$u/runtime" "$u/tmp"
if [[ ${RT_PODMAN_NAMED_NET:-0} == 1 ]]; then
    install -d -m 700 -o nobody -g "$(id -gn nobody)" "$u/home/.config" "$u/home/.config/containers"
    printf '[network]\ndefault_rootless_network_cmd="slirp4netns"\n' > "$u/home/.config/containers/containers.conf"
fi
# catatonit is the static pause binary shipped with Podman on the acceptance host.
tar -C /usr/bin --owner=0 --group=0 -cf - catatonit | "${p[@]}" import - localhost/rt-rootless:1 >/dev/null
id=$("${p[@]}" run -d --name approval --network=none --cgroups=disabled --pull=never --cap-drop=ALL --read-only localhost/rt-rootless:1 /catatonit -P)
ln -s "$u/native.sock" "$work/native.sock"
"${p[@]}" system service -t 0 "unix://$u/native.sock" >"$work/service.log" 2>&1 & svc=$!
curl -fsS --unix-socket "$u/native.sock" --retry 10 --retry-all-errors --retry-delay 1 http://localhost/v4.0.0/libpod/info | jq -e --arg root "$u/graph" '.host.security.rootless==true and .store.graphRoot==$root' >/dev/null
before=$("${p[@]}" inspect approval | jq -cer '.[0] | [.Id,.Image,.Config.Image,.State.StartedAt,.State.Running]')
jq -e --arg id "$id" '.[0]==$id and .[4]==true' <<<"$before" >/dev/null
export RT_ENGINE_KIND=podman RT_ENGINE_TARGET_DIR=$work RT_ENGINE_CONTAINER=$id
RT_ARTIFACT_IMAGE_ID=$(jq -er '.[1]' <<<"$before"); export RT_ARTIFACT_IMAGE_ID
RT_ENGINE_IMAGE=$(jq -er '.[2]' <<<"$before"); export RT_ENGINE_IMAGE
(cd backend-go && go test -mod=readonly ./internal/adapter/runtimeprobe -run '^TestDedicatedPodmanMTLSInspect$' -count=1 -v && go test -mod=readonly ./repository/sqlite -run '^TestDedicatedPodmanTaskApproval$' -count=1 -v)
# Serve a second image from the test-owned digest-only TLS registry.
tar -C /usr/bin --owner=0 --group=0 -cf - catatonit | "${p[@]}" import --change 'ENV FIXTURE=approved' - localhost/rt-rootless:2 >/dev/null
RT_APPROVED_PODMAN_ID=$("${p[@]}" image inspect --format '{{.Id}}' localhost/rt-rootless:2); export RT_APPROVED_PODMAN_ID
"${p[@]}" save -q --format oci-dir -o "$u/image" localhost/rt-rootless:2
"${p[@]}" rmi localhost/rt-rootless:2 >/dev/null
single_mount=()
if [[ ${RT_PODMAN_SINGLE_BIND:-0} == 1 ]]; then
    install -d -m 700 -o nobody -g "$(id -gn nobody)" "$u/source-retained"
    printf 'retained\n' >"$u/source-retained/proof"
    single_mount=(--volume "$u/source-retained:/fixture-bind:ro")
fi
retained_net=(--network=none)
if [[ ${RT_PODMAN_NAMED_NET:-0} == 1 ]]; then
    [[ $(readlink /proc/self/ns/net) != "$(readlink /proc/1/ns/net)" && ${RT_ROOTLESS_PUBLISHED_PORT:-0} != 1 ]]
    "${p[@]}" network create --disable-dns --subnet 192.0.2.0/24 rt-review >/dev/null
    retained_net=(--network rt-review --network-alias review-api)
fi
if [[ ${RT_ROOTLESS_PUBLISHED_PORT:-0} == 1 ]]; then
    [[ $(readlink /proc/self/ns/net) != "$(readlink /proc/1/ns/net)" ]] || { echo 'requires isolated network namespace' >&2; exit 2; }
    retained_net=(--network=slirp4netns -p 127.0.0.1::8080)
fi
RT_RETAINED_CONTAINER=$("${p[@]}" run -d --name retained "${retained_net[@]}" "${single_mount[@]}" --cgroups=disabled --pull=never --cap-drop=ALL --read-only -e FIXTURE=retained localhost/rt-rootless:1 /catatonit -P); export RT_RETAINED_CONTAINER
if [[ ${RT_PODMAN_NAMED_NET:-0} == 1 ]]; then
    addr=192.0.2.100
    static=$("${p[@]}" run -d --name static-proof --network "rt-review:ip=$addr" --network-alias review-api --cgroups=disabled --pull=never localhost/rt-rootless:1 /catatonit -P)
    for c in "$static" "$RT_RETAINED_CONTAINER"; do
        want=dynamic; [[ $c != "$static" ]] || want=static
        api="http://localhost/v4.0.0/libpod/containers/$c/json"
        before=$(curl -fsS --unix-socket "$work/native.sock" "$api" | jq -cer '[.Id,.State.StartedAt,.State.Running]')
        curl -fsS --unix-socket "$work/native.sock" "$api" | jq -e --arg addr "$addr" --arg want "$want" '.NetworkSettings.Networks["rt-review"] | .IPAMConfig==null and ((.IPAddress==$addr)==($want=="static")) and (.Aliases|index("review-api")!=null)' >/dev/null
        "${p[@]}" generate spec -c "$c" | jq -e --arg addr "$addr" --arg want "$want" '(.Networks["rt-review"].static_ips // []) == (if $want=="static" then [$addr] else [] end)' >/dev/null
        (cd backend-go && RT_PROOF_CONTAINER="$c" go test -mod=readonly ./internal/adapter/runtimeprobe -run '^TestRootlessPodmanAmbiguousNetwork$' -count=1 -v)
        [[ $(curl -fsS --unix-socket "$work/native.sock" "$api" | jq -cer '[.Id,.State.StartedAt,.State.Running]') == "$before" ]]
    done
    exit 0
fi
source_state() { "${p[@]}" inspect retained | jq -ce '.[0] | [.Id,.Image,.Config,.HostConfig,.State.StartedAt,.State.Running]'; }
source_before=$(source_state)
check_forwarding() {
    if [[ ${RT_PODMAN_SINGLE_BIND:-0} == 1 ]]; then
        "${p[@]}" inspect retained | jq -e --arg src "$u/source-retained" '.[0].Mounts | map(select(.Destination=="/fixture-bind")) | length==1 and .[0].Type=="bind" and .[0].Source==$src and .[0].RW==false' >/dev/null
        [[ $(<"$u/source-retained/proof") == retained ]]
    fi
    if [[ ${RT_ROOTLESS_PUBLISHED_PORT:-0} == 1 ]]; then
        "${p[@]}" inspect retained | jq -e --argjson before "$source_before" '.[0] as $c | ($before[3].PortBindings["8080/tcp"]) as $p | ($p|length)==1 and $p[0].HostIp=="127.0.0.1" and ($p[0].HostPort|tonumber)>0 and $c.NetworkSettings.Ports["8080/tcp"]==$p' >/dev/null
    fi
}
for drop in 1 0; do
    (cd backend-go && RT_DROP_PODMAN_RECEIPT=$drop go test -mod=readonly ./internal/adapter/runtimeprobe -run '^TestRootlessPodmanPullApprovedManifest$' -count=1 -v)
    candidate=rt-candidate-$RT_RETAINED_CONTAINER
    if [[ $drop == 1 ]]; then
        [[ $(source_state) == "$source_before" ]]
        "${p[@]}" inspect "$candidate" | jq -e '.[0].State.Running==false' >/dev/null
        "${p[@]}" rm "$candidate" >/dev/null
    else
        "${p[@]}" inspect retained | jq -e --arg old "$RT_RETAINED_CONTAINER" --arg id "${RT_APPROVED_PODMAN_ID#sha256:}" '.[0] | .Id!=$old and (.Image|ltrimstr("sha256:"))==$id and .State.Running==true and (.Config.Env|index("FIXTURE=retained")!=null) and .Config.Labels["releasetracker.io/deployment-id"]=="1"' >/dev/null
        if "${p[@]}" container exists "$RT_RETAINED_CONTAINER"; then exit 1; else [[ $? == 1 ]]; fi
    fi
done
# Repeat through an approved SQLite task; compare the stored receipt with the CLI, not with an API acknowledgement.
"${p[@]}" rm -f -t 1 retained >/dev/null
RT_RETAINED_CONTAINER=$("${p[@]}" run -d --name retained "${retained_net[@]}" "${single_mount[@]}" --cgroups=disabled --pull=never --cap-drop=ALL --read-only -e FIXTURE=retained localhost/rt-rootless:1 /catatonit -P)
source_before=$(source_state)
for drop in 1 0; do
    (cd backend-go && RT_DROP_PODMAN_RECEIPT=$drop go test -mod=readonly ./repository/sqlite -run '^TestRootlessPodmanQueueUpdate$' -count=1 -v)
    if [[ $drop == 1 ]]; then
        [[ $(source_state) == "$source_before" ]]
        candidate=rt-candidate-$RT_RETAINED_CONTAINER
        "${p[@]}" inspect "$candidate" | jq -e '.[0].State.Running==false' >/dev/null
        "${p[@]}" rm "$candidate" >/dev/null
    else
        "${p[@]}" inspect retained | jq -e --arg cid "$(<"$work/podman-receipt")" --arg iid "${RT_APPROVED_PODMAN_ID#sha256:}" '.[0] | .Id==$cid and (.Image|ltrimstr("sha256:"))==$iid and .State.Running and (.Config.Env|index("FIXTURE=retained")!=null)' >/dev/null
        check_forwarding
        updated=$(source_state)
        (cd backend-go && go test -mod=readonly ./repository/sqlite -run '^TestRootlessPodmanQueueRestore$' -count=1 -v)
        if [[ ${RT_PODMAN_DROP_RESTORE_RECEIPT:-0} == 1 ]]; then
            [[ $(source_state) == "$updated" ]]
            "${p[@]}" inspect "rt-candidate-$(<"$work/podman-receipt")" | jq -e '.[0].State.Running==false' >/dev/null
            exit 0
        fi
        "${p[@]}" inspect retained | jq -e --arg cid "$(<"$work/restored-id")" --arg prev "$(<"$work/podman-receipt")" --arg iid "${RT_ARTIFACT_IMAGE_ID#sha256:}" '.[0] | .Id==$cid and .Id!=$prev and (.Image|ltrimstr("sha256:"))==$iid and .State.Running and (.Config.Env|index("FIXTURE=retained")!=null) and .Config.Labels["releasetracker.io/managed-by"]==null' >/dev/null
        check_forwarding
    fi
done
[[ $("${p[@]}" inspect approval | jq -cer '.[0] | [.Id,.Image,.Config.Image,.State.StartedAt,.State.Running]') == "$before" ]]
pod=$("${p[@]}" pod create --name review --share-parent=false "${retained_net[@]}" --infra-image localhost/rt-rootless:1 --infra-command '/catatonit -P')
[[ $pod =~ ^[a-f0-9]{64}$ ]]
for name in api-1 api-2 worker; do
    args=(--network=none)
    if [[ $name == api-* ]]; then args=(--pod "$pod" -e FIXTURE=retained --label "com.docker.compose.container-number=${name#api-}" --label com.docker.compose.depends_on=worker); fi
    if [[ ${RT_PODMAN_GROUP_VOLUMES:-0} == 1 && $name == api-* ]]; then
        vol=review-$name
        "${p[@]}" volume create "$vol" >/dev/null
        data=$("${p[@]}" volume inspect --format '{{.Mountpoint}}' "$vol")
        [[ $data == "$u/graph/volumes/$vol/_data" ]]
        printf '%s\n' "$name" >"$data/proof"
        args+=(--volume "$vol:/fixture:ro")
    fi
    if [[ ${RT_PODMAN_GROUP_BINDS:-0} == 1 && $name == api-* ]]; then
        install -d -m 700 -o nobody -g "$(id -gn nobody)" "$u/source-$name"
        printf '%s\n' "$name" >"$u/source-$name/proof"
        args+=(--volume "$u/source-$name:/fixture-bind:ro")
    fi
    image=localhost/rt-rootless:1
    if [[ ${RT_PODMAN_MIXED_REFS:-0} == 1 && $name == api-2 ]]; then
        image=localhost/rt-rootless:other
        "${p[@]}" tag localhost/rt-rootless:1 "$image"
    fi
    "${p[@]}" run -d --name "$name" --cgroups=disabled --pull=never --cap-drop=ALL --label io.podman.compose.project=review --label "com.docker.compose.service=${name%-*}" "${args[@]}" "$image" /catatonit -P >/dev/null
done
inventory() { "${p[@]}" inspect api-1 api-2 worker | jq -ce 'map([.Id,.Image,.State.StartedAt,.State.Running,.Pod])'; }
saved=$(inventory)
jq -e --arg pod "$pod" 'all(.[]; .[3]) and .[0][4]==$pod and .[1][4]==$pod and .[2][4]==""' <<<"$saved" >/dev/null
if [[ ${RT_PODMAN_MIXED_REFS:-0} == 1 ]]; then
    "${p[@]}" inspect api-1 api-2 | jq -e '.[0].Image==.[1].Image and .[0].Config.Image!=.[1].Config.Image' >/dev/null
    (cd backend-go && go test -mod=readonly ./internal/adapter/runtimeprobe -run '^TestRootlessPodmanComposeSelectedMembers$' -count=1 -v)
    [[ $(inventory) == "$saved" ]]
    exit 0
fi
(cd backend-go && RT_COMPOSE_REVIEW_SOCKET="unix://$work/native.sock" go test -mod=readonly ./repository/sqlite -run '^TestDedicatedComposeTaskApproval$' -count=1 -v)
(cd backend-go && RT_PARENT_POD=$pod go test -mod=readonly ./internal/adapter/runtimeprobe -run '^TestRootlessPodmanComposeSelectedMembers$' -count=1 -v)
[[ $(inventory) == "$saved" ]]
# Verify native API semantics independently: joining a specific pod does not require replacing it.
infra=$("${p[@]}" pod inspect "$pod" | jq -er 'if type=="array" then .[0].InfraContainerID else .InfraContainerID end')
if [[ ${RT_ROOTLESS_PUBLISHED_PORT:-0} == 1 ]]; then
    infra_state() { "${p[@]}" inspect "$infra" | jq -ce --arg pod "$pod" '.[0] | select(.Pod==$pod and .State.Running) | .NetworkSettings.Ports["8080/tcp"] as $p | select(($p|length)==1 and $p[0].HostIp=="127.0.0.1" and ($p[0].HostPort|tonumber)>0) | [.Id,.State.StartedAt,$p]'; }
    infra_before=$(infra_state)
fi
api() { curl -fsS --unix-socket "$u/native.sock" "$@"; }
candidate=$(api -H 'Content-Type: application/json' --data-binary @"$work/pod-create.json" http://localhost/v4.0.0/libpod/containers/create | jq -er .Id)
[[ $candidate =~ ^[a-f0-9]{64}$ ]]
"${p[@]}" inspect api-1 "$candidate" | jq -e '(.[0].Config.Hostname == .[1].Config.Hostname) and ((.[0].Config.Env - ["HOSTNAME=" + .[0].Config.Hostname] | sort) == (.[1].Config.Env | sort))' >/dev/null
api -X POST "http://localhost/v4.0.0/libpod/containers/$candidate/start" >/dev/null
"${p[@]}" inspect "$candidate" | jq -e --arg pod "$pod" --arg iid "${RT_APPROVED_PODMAN_ID#sha256:}" '.[0] | .State.Running and .Pod==$pod and (.Image|ltrimstr("sha256:"))==$iid and (.Config.Env|index("FIXTURE=retained")!=null) and .Config.Labels["com.docker.compose.service"]=="api" and .Config.Labels["com.docker.compose.container-number"]=="1"' >/dev/null
"${p[@]}" inspect api-1 "$candidate" | jq -e '([.[0].Config.Env[]]|sort) == ([.[1].Config.Env[]]|sort)' >/dev/null
for ns in net ipc uts; do
    ns_id() { local pid; pid=$("${p[@]}" inspect --format '{{.State.Pid}}' "$1"); runuser -u nobody -- readlink "/proc/$pid/ns/$ns"; }
    candidate_ns=$(ns_id "$candidate"); source_ns=$(ns_id api-1); infra_ns=$(ns_id "$infra")
    [[ -n $candidate_ns && $candidate_ns == "$source_ns" && $candidate_ns == "$infra_ns" ]]
done
[[ $(inventory) == "$saved" ]]
"${p[@]}" rm -f -t 1 "$candidate" >/dev/null
worker_state() { "${p[@]}" inspect worker | jq -ce '.[0] | [.Id,.Image,.Config,.HostConfig,.State.StartedAt,.State.Running]'; }
worker_before=$(worker_state)
mode=${RT_PODMAN_CUTOVER_CASE:-success}
if [[ ${RT_PODMAN_QUEUE_CUTOVER:-0} == 1 ]]; then
    (cd backend-go && RT_PODMAN_COMPOSE_QUEUE=$mode go test -mod=readonly ./repository/sqlite -run '^TestRootlessPodmanComposeQueue$' -count=1 -v)
    owner=$(<"$work/group-owner")
    if [[ $mode == success && ${RT_PODMAN_SNAPSHOT_ORACLE:-0} == 1 ]]; then
        image=$(jq -er .image backend-go/compat/baseline/release.json)
        oracle=(podman --root "$work/oracle-graph" --runroot "$work/oracle-run" --tmpdir "$work/oracle-tmp" --events-backend none)
        mkdir -m 700 "$work/replay"
        base=http://localhost/v4.0.0/libpod
        api "$base/info" >"$work/replay/info.json"
        api "$base/containers/json?all=true" >"$work/replay/list.json"
        api "$base/pods/$pod/json" | jq '.SharedNamespaces |= sort' >"$work/replay/pod.json"
        while read -r cid; do api "$base/containers/$cid/json" >"$work/replay/$cid.json"; done < <(jq -r '.[].Id' "$work/replay/list.json")
        "${oracle[@]}" run --rm --network=none --no-healthcheck --cap-drop=ALL --security-opt=no-new-privileges -v "$work/group-snapshot.json:/snapshot.json:ro,Z" -v "$work/review.json:/review.json:ro,Z" -v "$work/replay:/replay:ro,Z" -v "$PWD/backend-go/compat/runtime/podman_group_readback.py:/readback.py:ro" "$image" python /readback.py
    fi
else
    (cd backend-go && RT_PARENT_POD=$pod RT_PODMAN_GROUP_REPLACE=$mode go test -mod=readonly ./internal/adapter/runtimeprobe -run '^TestRootlessPodmanComposeSelectedMembers$' -count=1 -v)
    owner=group-update
fi
if [[ -n ${RT_PODMAN_GROUP_QUEUE_RESTORE:-} ]]; then
    (cd backend-go && go test -mod=readonly ./repository/sqlite -run '^TestRootlessPodmanGroupQueueRestore$' -count=1 -v)
    mode=$RT_PODMAN_GROUP_QUEUE_RESTORE
    if [[ $mode == restore-reject-second ]]; then "${p[@]}" inspect --format '{{.Id}}' "rt-candidate-$(<"$work/api-2.receipt")" >"$work/api-2.restore"; fi
fi
for i in 1 2; do
    receipt=rt-candidate-$(jq -r --argjson i "$((i-1))" '.[$i][0]' <<<"$saved")
    if [[ -f $work/api-$i.receipt ]]; then receipt=$(<"$work/api-$i.receipt"); fi
    if [[ $mode == restore || $mode == restore-reject-second || $mode == restore-swapped ]]; then
        restored=$(<"$work/api-$i.restore")
        if [[ $i == 2 && $mode == restore-reject-second ]]; then
            "${p[@]}" inspect "$restored" | jq -e '.[0].State.Running==false' >/dev/null
        else
            "${p[@]}" inspect "api-$i" | jq -e --arg id "$restored" --arg iid "$(jq -r --argjson i "$((i-1))" '.[$i][1]' <<<"$saved")" --arg pod "$pod" '.[0] | .Id==$id and .Image==$iid and .Pod==$pod and .State.Running and (.Config.Labels["releasetracker.io/target-id"]==null) and (.Config.Env|index("FIXTURE=retained")!=null)' >/dev/null
            continue
        fi
    fi
    if [[ $i == 2 && $mode == reject-second ]]; then
        [[ $(inventory | jq -c '.[1]') == "$(jq -c '.[1]' <<<"$saved")" ]]
        "${p[@]}" inspect "$receipt" | jq -e '.[0].State.Running==false' >/dev/null
    else
        "${p[@]}" inspect "api-$i" | jq -e --arg owner "$owner" --arg cid "$receipt" --arg iid "${RT_APPROVED_PODMAN_ID#sha256:}" --arg pod "$pod" --arg i "$i" '.[0] | .Id==$cid and (.Image|ltrimstr("sha256:"))==$iid and .Pod==$pod and .State.Running and .Config.Labels["com.docker.compose.container-number"]==$i and .Config.Labels["releasetracker.io/deployment-id"]==$owner and (.Config.Env|index("FIXTURE=retained")!=null)' >/dev/null
    fi
done
[[ $(worker_state) == "$worker_before" ]]
if [[ ${RT_ROOTLESS_PUBLISHED_PORT:-0} == 1 ]]; then [[ $(infra_state) == "$infra_before" ]]; fi
if [[ ${RT_PODMAN_GROUP_BINDS:-0} == 1 ]]; then
    for name in api-1 api-2; do
        "${p[@]}" inspect "$name" | jq -e --arg src "$u/source-$name" '.[0].Mounts | map(select(.Destination=="/fixture-bind")) | length==1 and .[0].Type=="bind" and .[0].Source==$src and .[0].RW==false' >/dev/null
        [[ $(<"$u/source-$name/proof") == "$name" ]]
    done
fi
if [[ ${RT_PODMAN_GROUP_VOLUMES:-0} == 1 ]]; then
    for name in api-1 api-2; do
        vol=review-$name
        "${p[@]}" inspect "$name" | jq -e --arg v "$vol" '.[0].Mounts | map(select(.Destination=="/fixture")) | length==1 and .[0].Name==$v and .[0].Type=="volume" and .[0].RW==false' >/dev/null
        [[ $(<"$u/graph/volumes/$vol/_data/proof") == "$name" ]]
    done
fi
