#!/usr/bin/env bash
# Dedicated release, namespaced RBAC; no production release, service, database or Pod is used.
set -euo pipefail
[[ ${RT_RUN_HELM_ACCEPTANCE:-} == 1 ]] || exit 2
cd "$(git rev-parse --show-toplevel)/backend-go"
umask 077
work=$(mktemp -d /data/temp/pi-task.XXXXXX); export TMPDIR=$work TMP=$work TEMP=$work
owner=$(openssl rand -hex 12); ns=rt-helm-$owner; created=0
k=(kubectl --cache-dir="$work/cache" --request-timeout=20s)
cleanup(){ if ((created)); then [[ $("${k[@]}" get namespace "$ns" -o jsonpath='{.metadata.labels.rt-test-owner}') == "$owner" ]] && "${k[@]}" delete namespace "$ns" --timeout=150s --wait=true || { echo "Cleanup incomplete: namespace $ns" >&2; return 1; }; fi; rm -rf -- "$work" && test ! -e "$work"; }
trap 'rc=$?; cleanup || exit 1; exit "$rc"' EXIT; trap 'exit 130' INT TERM
"${k[@]}" create -f - <<EOF
apiVersion: v1
kind: Namespace
metadata: {name: $ns, labels: {rt-test-owner: "$owner", pod-security.kubernetes.io/enforce: restricted}}
EOF
created=1
"${k[@]}" -n "$ns" create serviceaccount fixture
"${k[@]}" -n "$ns" create role fixture --verb=get,list,watch,create,patch,update,delete --resource=secrets,configmaps
"${k[@]}" -n "$ns" create rolebinding fixture --role=fixture --serviceaccount="$ns:fixture"
"${k[@]}" -n "$ns" create role fixture-read --verb=get,list --resource=deployments.apps,statefulsets.apps,daemonsets.apps
"${k[@]}" -n "$ns" create rolebinding fixture-read --role=fixture-read --serviceaccount="$ns:fixture"
"${k[@]}" -n "$ns" create token fixture --duration=10m > "$work/token"
server=$("${k[@]}" config view --minify -o jsonpath='{.clusters[0].cluster.server}'); ca=$("${k[@]}" config view --minify --flatten --raw -o jsonpath='{.clusters[0].cluster.certificate-authority-data}')
[[ $server == https://* && -n $ca ]]
jq -n --arg ns "$ns" --arg s "$server" --arg ca "$ca" --rawfile t "$work/token" '{apiVersion:"v1",kind:"Config","current-context":"f",clusters:[{name:"f",cluster:{server:$s,"certificate-authority-data":$ca}}],users:[{name:"f",user:{token:($t|rtrimstr("\n"))}}],contexts:[{name:"f",context:{cluster:"f",user:"f",namespace:$ns}}]}' > "$work/bound.json"
export HELM_CACHE_HOME="$work/cache-helm" HELM_CONFIG_HOME="$work/config-helm" HELM_DATA_HOME="$work/data-helm" HELM_PLUGINS="$work/plugins"
mkdir -p "$work/rt-chart/templates"; echo 'setting: default' > "$work/rt-chart/values.yaml"
cat > "$work/rt-chart/templates/config.yaml" <<'EOF'
apiVersion: v1
kind: ConfigMap
metadata: {name: fixture}
data:
  version: {{ .Chart.Version | quote }}
  setting: {{ .Values.setting | quote }}
EOF
for v in 1.0.0 1.1.0; do printf 'apiVersion: v2\nname: rt-chart\nversion: %s\n' "$v" > "$work/rt-chart/Chart.yaml"; helm package "$work/rt-chart" -d "$work" >/dev/null; done
helm --kubeconfig "$work/bound.json" -n "$ns" install fixture "$work/rt-chart-1.0.0.tgz" --set-string setting=operator >/dev/null
RT_HELM_NS=$ns RT_HELM_DIR=$work go test -mod=readonly ./internal/adapter/helmrelease -run '^TestDedicatedRelease$' -count=1 -v
RT_HELM_NS=$ns RT_HELM_DIR=$work go test -mod=readonly ./repository/sqlite -run '^TestHelmReleaseQueue$' -count=1 -v
"${k[@]}" -n "$ns" get configmap fixture -o json | jq -e '.data=={"version":"1.0.0","setting":"operator"}' >/dev/null
helm --kubeconfig "$work/bound.json" -n "$ns" history fixture -o json | jq -e '[.[].revision]==[1,2,3,4,5]' >/dev/null

# A valid index may omit the digest; the verified archive is still committed before the write.
RT_HELM_NO_INDEX_DIGEST=1 RT_HELM_NS=$ns RT_HELM_DIR=$work go test -mod=readonly ./repository/sqlite -run '^TestHelmReleaseQueue$' -count=1 -v
"${k[@]}" -n "$ns" get configmap fixture -o json | jq -e '.data=={"version":"1.0.0","setting":"operator"}' >/dev/null
helm --kubeconfig "$work/bound.json" -n "$ns" history fixture -o json | jq -e '[.[].revision]==[1,2,3,4,5,6,7]' >/dev/null
# Reinstall only the release created above. Helm will reuse revision 2 for a different archive of the same chart version.
h=(helm --kubeconfig "$work/bound.json" -n "$ns")
"${h[@]}" uninstall fixture >/dev/null
"${h[@]}" install fixture "$work/rt-chart-1.0.0.tgz" --set-string setting=operator >/dev/null
mkdir "$work/repacked"
printf '\n  build: replacement\n' >> "$work/rt-chart/templates/config.yaml"
helm package "$work/rt-chart" -d "$work/repacked" >/dev/null
"${h[@]}" upgrade fixture "$work/repacked/rt-chart-1.1.0.tgz" --reuse-values >/dev/null
replacement=sha256:$(sha256sum "$work/repacked/rt-chart-1.1.0.tgz" | cut -d' ' -f1)
[[ $replacement != "$(jq -er .Digest "$work/accepted-artifact.json")" ]]
"${k[@]}" -n "$ns" get configmap fixture -o json | jq -e '.data.build=="replacement"' >/dev/null
"${h[@]}" status fixture -o json | jq '{name,namespace,version,info:{status:.info.status}}' > "$work/status.json"
"${h[@]}" get metadata fixture -o json | jq '{name,namespace,revision,chart,version,status,appVersion}' > "$work/metadata.json"
jq -n --arg new "$replacement" --slurpfile old "$work/accepted-artifact.json" --slurpfile status "$work/status.json" --slurpfile metadata "$work/metadata.json" '{previous:$old[0],replacement:$new,status:$status[0],metadata:$metadata[0]}' > "$work/release-facts.json"
RT_HELM_NS=$ns RT_HELM_DIR=$work go test -mod=readonly ./internal/adapter/helmrelease -run '^TestRecreatedRelease$' -count=1 -v
RT_HELM_RECREATED=1 RT_HELM_NS=$ns RT_HELM_DIR=$work go test -mod=readonly ./repository/sqlite -run '^TestHelmReleaseQueue$' -count=1 -v
"${h[@]}" history fixture -o json | jq -e '[.[].revision]==[1,2,3]' >/dev/null
"${k[@]}" -n "$ns" get configmap fixture -o json | jq -e '.data=={"version":"1.1.0","setting":"operator"}' >/dev/null
cd ..; RT_HELM_FACTS="$work/release-facts.json" bash backend-go/compat/run-oracle.sh helm-recreated
