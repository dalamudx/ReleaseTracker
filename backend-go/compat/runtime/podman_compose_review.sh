# Sourced by run-oracle.sh. Only the private graph and socket are used.
mkdir -m 700 "$work/replay"
"${p[@]}" system service -t 0 "unix://$work/native.sock" >"$work/service.log" 2>&1 &
service_pid=$!
trap 'rc=$?; kill "$service_pid" 2>/dev/null || :; wait "$service_pid" 2>/dev/null || :; "${p[@]}" pod rm --ignore -f -t 1 review >/dev/null && "${p[@]}" rm --ignore -f -t 1 worker >/dev/null && cleanup || exit 1; exit "$rc"' EXIT
get() { curl -fsS --retry 5 --retry-all-errors --retry-delay 1 --unix-socket "$work/native.sock" "http://localhost/v4.0.0/libpod/$1"; }
get info > "$work/replay/info.json"
pod=$("${p[@]}" pod create --name review --network=none --infra-image "$image" --infra-command '/bin/sleep 600')
[[ $pod =~ ^[0-9a-f]{64}$ ]]
for name in worker api-1 api-2; do
    args=(--network=none); labels=(--label io.podman.compose.project=review --label "com.docker.compose.service=${name%-*}")
    if [[ $name == api-* ]]; then
        args=(--pod "$pod"); labels+=(--label com.docker.compose.depends_on=worker --label "com.docker.compose.container-number=${name#api-}")
    fi
    "${p[@]}" run -d --name "$name" --pull=never --no-healthcheck --cap-drop=ALL "${args[@]}" "${labels[@]}" --entrypoint /bin/sleep "$image" 600 >/dev/null
done
get 'containers/json?all=true' > "$work/replay/list.json"
while read -r id; do
    [[ $id =~ ^[0-9a-f]{64}$ ]]; get "containers/$id/json" > "$work/replay/$id.json"
done < <(jq -er '.[].Id' "$work/replay/list.json")
get "pods/$pod/json" > "$work/replay/pod.json"
# libpod can enumerate the same shared namespaces in different orders.
for i in {1..24}; do
    get "pods/$pod/json" | jq -c .SharedNamespaces
done > "$work/replay/orders"
printf 'Distinct namespace orders in 24 native inspections: '; sort -u "$work/replay/orders" | wc -l
jq -es --slurpfile first "$work/replay/pod.json" 'all(.[]; sort == ($first[0].SharedNamespaces|sort))' "$work/replay/orders" >/dev/null
"${run[@]}" --rm -v "$work/replay:/replay:ro" "$image" python /oracle.py > "$work/expected.json"
jq -e --arg id "$pod" '(.members|map(.name))==["worker","api-1","api-2"] and .members[0].relation.pod_id==null and all(.members[1:][]; .relation.pod_id==$id and .relation.pod_name=="review")' "$work/expected.json" >/dev/null
printf 'Distinct released deployment-state HMACs on order-only replay: '; jq -er .distinct_states "$work/expected.json"
(cd backend-go && RT_NATIVE_COMPOSE_DIR="$work" go test -mod=readonly ./internal/adapter/runtimeprobe -run '^TestDedicatedPodmanComposeRelations$' -count=1 -v)
(cd backend-go && RT_ENGINE_KIND=podman RT_COMPOSE_REVIEW_SOCKET="unix://$work/native.sock" go test -mod=readonly ./repository/sqlite -run '^TestDedicatedComposeTaskApproval$' -count=1 -v)
for name in worker api-1 api-2; do
    id=$(jq -er --arg name "$name" '.[]|select(.Names|index($name))|.Id' "$work/replay/list.json")
    get "containers/$id/json" | jq -e --slurpfile saved "$work/replay/$id.json" '[.Id,.Image,.State.StartedAt]==($saved[0]|[.Id,.Image,.State.StartedAt])' >/dev/null
done
