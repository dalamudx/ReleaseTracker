#!/usr/bin/env bash
# Explicitly opted-in live test. No application database or existing workload is used.
set -euo pipefail
shopt -s inherit_errexit
[[ ${RT_RUN_K3S_ACCEPTANCE:-} == 1 ]] || { echo 'Set RT_RUN_K3S_ACCEPTANCE=1 for the isolated live acceptance test.' >&2; exit 2; }
cd "$(git rev-parse --show-toplevel)/backend-go"
umask 077
work=$(mktemp -d /data/temp/pi-task.XXXXXX)
export TMPDIR=$work TMP=$work TEMP=$work
owner=$(openssl rand -hex 12)
ns="rt-go-check-$owner"
k=(kubectl --cache-dir="$work/cache" --request-timeout=20s)
created=0
cleanup() {
    if ((created)); then
        if [[ $("${k[@]}" get namespace "$ns" -o jsonpath='{.metadata.labels.rt-test-owner}') != "$owner" ]]; then
            echo "Ownership check failed; inspect namespace $ns" >&2; return 1
        fi
        "${k[@]}" delete namespace "$ns" --wait=true --timeout=150s || { echo "Cleanup incomplete: namespace $ns" >&2; return 1; }
    fi
    rm -rf -- "$work" && test ! -e "$work"
}
trap 'rc=$?; cleanup || exit 1; exit "$rc"' EXIT
trap 'exit 130' INT TERM
kind=${RT_K3S_KIND:-Deployment}; export RT_K3S_KIND=$kind
case $kind in
    Deployment) resource=deployments; controller_spec='  replicas: 1' ;;
    StatefulSet) resource=statefulsets; controller_spec=$'  serviceName: fixture\n  replicas: 1' ;;
    DaemonSet) resource=daemonsets; controller_spec='' ;;
    *) echo 'Unsupported fixture controller' >&2; exit 2 ;;
esac
# Especially for DaemonSets: never schedule the acceptance workload across the cluster.
node=$("${k[@]}" get nodes -l kubernetes.io/arch=amd64,kubernetes.io/os=linux -o json | jq -er 'first(.items[]|select((.spec.unschedulable!=true) and any(.status.conditions[]?;.type=="Ready" and .status=="True") and all(.spec.taints[]?;.effect!="NoSchedule" and .effect!="NoExecute"))).metadata.name')
[[ $node =~ ^[a-z0-9]([a-z0-9.-]*[a-z0-9])?$ ]]
repo=docker.io/library/nginx
image() {
    local tag=$1
    timeout 90 skopeo inspect --retry-times 3 --raw "docker://$repo:$tag" > "$work/$tag-index"
    local manifest
    manifest=$(jq -er 'first(.manifests[] | select(.platform.os=="linux" and .platform.architecture=="amd64")).digest' "$work/$tag-index")
    [[ $manifest =~ ^sha256:[0-9a-f]{64}$ ]]
    timeout 90 skopeo inspect --retry-times 3 --raw "docker://$repo@$manifest" > "$work/$tag-manifest"
    [[ sha256:$(sha256sum "$work/$tag-manifest" | cut -d' ' -f1) == "$manifest" ]]
    printf '%s@sha256:%s' "$repo" "$(sha256sum "$work/$tag-index" | cut -d' ' -f1)"
}
old=$(image 1.27); new_index=$(image 1.28); new="$repo:1.28"; [[ $old != "$new_index" ]]
"${k[@]}" create -f - <<EOF
apiVersion: v1
kind: Namespace
metadata:
  name: $ns
  labels: {rt-test-owner: "$owner", pod-security.kubernetes.io/enforce: restricted}
EOF
created=1
"${k[@]}" -n "$ns" create -f - <<EOF
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata: {name: isolate}
spec: {podSelector: {}, policyTypes: [Ingress, Egress]}
---
apiVersion: v1
kind: ServiceAccount
metadata: {name: rt-probe}
automountServiceAccountToken: false
---
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata: {name: fixture-only}
rules:
- apiGroups: [apps]
  resources: [$resource]
  resourceNames: [fixture]
  verbs: [get, patch]
- apiGroups: [apps]
  resources: [deployments, statefulsets, daemonsets]
  verbs: [list]
- apiGroups: [apps]
  resources: [replicasets, controllerrevisions]
  verbs: [get, list]
- apiGroups: [""]
  resources: [pods]
  verbs: [list]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata: {name: fixture-only}
subjects: [{kind: ServiceAccount, name: rt-probe, namespace: $ns}]
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: Role, name: fixture-only}
---
apiVersion: apps/v1
kind: $kind
metadata: {name: fixture}
spec:
$controller_spec
  selector: {matchLabels: {app: fixture}}
  template:
    metadata: {labels: {app: fixture}}
    spec:
      automountServiceAccountToken: false
      terminationGracePeriodSeconds: 1
      nodeSelector: {kubernetes.io/arch: amd64}
      affinity:
        nodeAffinity:
          requiredDuringSchedulingIgnoredDuringExecution:
            nodeSelectorTerms:
            - matchFields: [{key: metadata.name, operator: In, values: ["$node"]}]
      securityContext: {runAsNonRoot: true, runAsUser: 65532, seccompProfile: {type: RuntimeDefault}}
      initContainers:
      - name: verify-init
        image: $old
        imagePullPolicy: IfNotPresent
        command: ["true"]
        resources: {requests: {cpu: 5m, memory: 8Mi}, limits: {cpu: 50m, memory: 32Mi}}
        securityContext: {allowPrivilegeEscalation: false, readOnlyRootFilesystem: true, capabilities: {drop: [ALL]}}
      containers:
      - name: web
        image: $old
        imagePullPolicy: IfNotPresent
        command: [sleep, '900']
        resources: {requests: {cpu: 5m, memory: 8Mi}, limits: {cpu: 50m, memory: 32Mi}}
        securityContext: {allowPrivilegeEscalation: false, readOnlyRootFilesystem: true, capabilities: {drop: [ALL]}}
EOF
verify_pod(){
    local ref=$1 tag=$2 config got
    kubectl --cache-dir="$work/cache" -n "$ns" rollout status "$resource/fixture" --timeout=150s
    local platform index
    platform=sha256:$(sha256sum "$work/$tag-manifest" | cut -d' ' -f1)
    index=sha256:$(sha256sum "$work/$tag-index" | cut -d' ' -f1)
    got=$("${k[@]}" -n "$ns" get pods -l app=fixture -o json | jq -er --arg ref "$ref" 'first(.items[] | select(.metadata.deletionTimestamp==null and .spec.containers[0].image==$ref) | .status.containerStatuses[] | select(.name=="web" and .ready==true)).imageID')
    [[ $got == *"@$platform" || $got == *"@$index" ]] || { echo 'Pod does not report the target index or its platform manifest' >&2; return 1; }
    printf 'Ready Pod: expected index=%s platform=%s imageID=%s\n' "$index" "$platform" "$got"
}
verify_pod "$old" 1.27
"${k[@]}" -n "$ns" create token rt-probe --duration=10m > "$work/token"
server=$("${k[@]}" config view --minify -o jsonpath='{.clusters[0].cluster.server}')
ca=$("${k[@]}" config view --minify --flatten --raw -o jsonpath='{.clusters[0].cluster.certificate-authority-data}')
[[ $server == https://* && -n $ca ]]
jq -n --arg s "$server" --arg ca "$ca" --rawfile t "$work/token" '{apiVersion:"v1",kind:"Config","current-context":"fixture",clusters:[{name:"local",cluster:{server:$s,"certificate-authority-data":$ca}}],users:[{name:"fixture",user:{token:($t|rtrimstr("\n"))}}],contexts:[{name:"fixture",context:{cluster:"local",user:"fixture"}}]}' > "$work/access.json"
export RT_K3S_NS=$ns RT_K3S_KUBECONFIG="$work/access.json" RT_K3S_OLD=$old RT_K3S_NEW=$new RT_K3S_NEW_INDEX=$new_index RT_K3S_DIR=$work
RT_K3S_PHASE=forward go test -mod=readonly ./repository/sqlite -run '^TestIsolatedK3sWrite$' -v -count=1
verify_pod "$new" 1.28
RT_K3S_PHASE=claimed-rollback go test -mod=readonly ./repository/sqlite -run '^TestIsolatedK3sRollback$' -v -count=1
verify_pod "$old" 1.27
if [[ $kind == Deployment ]]; then
    # Never pull the unique nonexistent image. The kubelet supplies an actual ErrImageNeverPull status.
    fixture=("${k[@]}" --kubeconfig="$work/access.json" -n "$ns")
    image="docker.io/library/nginx@sha256:$(openssl rand -hex 32)"
    before=$("${fixture[@]}" get deployment fixture -o json | jq -c '.metadata|{uid,generation}')
    start=$(date +%s)
    patch=$(jq -cn --arg i "$image" '{spec:{template:{metadata:{labels:{diagnosis:"never"}},spec:{containers:[{name:"web",image:$i,imagePullPolicy:"Never"}]}}}}')
    after=$("${fixture[@]}" patch deployment fixture --type=strategic -p "$patch" -o json | jq -c '.metadata|{uid,generation}')
    jq -n --argjson b "$before" --argjson a "$after" --argjson at "$start" --arg i "$image" '{baseline:{workloads:{"Deployment/fixture":{metadata:$b}}},target:{kind:"kubernetes_workload",workloads:{"Deployment/fixture":{metadata:$a}},submitted_images:{web:$i}},submitted_at:$at,target_digests:{web:($i|split("@")[1])},services:[{service:"web",to_version:$i}]}' > "$work/diagnosis.json"
    RT_K3S_POD_DIAGNOSIS=1 go test -mod=readonly ./internal/adapter/runtimeprobe -run '^TestIsolatedK3sPodDiagnosis$' -count=1 -v
    "${fixture[@]}" get pods -l diagnosis=never -o json | jq -er 'any(.items[].status.containerStatuses[]?; .name=="web" and .state.waiting.reason=="ErrImageNeverPull")'
fi
