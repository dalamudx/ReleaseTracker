# Sourced by run-oracle.sh. Never mount a host service socket, only this disposable graph's socket.
[[ ${RT_RUN_REAL_PORTAINER_TESTS:-} == 1 ]] || { echo 'requires RT_RUN_REAL_PORTAINER_TESTS=1' >&2; exit 2; }
umask 077
mkdir "$work/replay"
ce='docker.m.daocloud.io/portainer/portainer-ce@sha256:18616fff2998f8ca0e8ebe7f028658ae1682859cf43f212f81a849c1093ad639'
"${p[@]}" pull --quiet "$ce" >/dev/null
"${p[@]}" system service -t 0 "unix://$work/native.sock" >"$work/service.log" 2>&1 &
service_pid=$!
trap 'rc=$?; "${p[@]}" rm -f --ignore -t 1 -v rt-ce >/dev/null; kill "$service_pid" 2>/dev/null || :; wait "$service_pid" 2>/dev/null || :; cleanup || exit 1; exit "$rc"' EXIT
curl -fsS --unix-socket "$work/native.sock" --retry 10 --retry-all-errors --retry-delay 1 http://localhost/v4.0.0/libpod/info | jq -e --arg root "$work/graph" '.store.graphRoot==$root' >/dev/null
"${p[@]}" run --name rt-ce -d -p 127.0.0.1::9000 -v "$work/native.sock:/var/run/podman/podman.sock" "$ce" --http-enabled --no-setup-token >/dev/null
addr=$("${p[@]}" port rt-ce 9000/tcp)
[[ $addr =~ ^127\.0\.0\.1:[0-9]+$ ]]
base=http://$addr
api=$base/api
req=(curl -fsS --noproxy '*' --max-time 20)
"${req[@]}" --retry 20 --retry-all-errors --retry-delay 1 "$api/status" | jq -e '.Version=="2.45.4"' >/dev/null
openssl rand -hex 32 | jq -R '{Username:"fixture",Password:.}' >"$work/admin"
post=("${req[@]}" -H 'Content-Type: application/json')
user=$("${post[@]}" -d @"$work/admin" "$api/users/admin/init" | jq -er .Id)
"${post[@]}" -d @"$work/admin" "$api/auth" | jq -er '"Authorization: Bearer " + .jwt' >"$work/auth"
jq '{Description:"fixture",Password}' "$work/admin" | "${post[@]}" -H @"$work/auth" -d @- "$api/users/$user/tokens" | jq -er '.rawAPIKey // .RawAPIKey' >"$work/key"
endpoint=$("${req[@]}" -H @"$work/auth" -F Name=owned-podman -F EndpointCreationType=1 -F ContainerEngine=podman -F URL=unix:///var/run/podman/podman.sock "$api/endpoints" | jq -er .Id)
for route in info version; do "${req[@]}" -H @"$work/auth" "$api/endpoints/$endpoint/docker/$route" >"$work/replay/$route.json"; done
"${req[@]}" -H @"$work/auth" "$api/endpoints/$endpoint" >"$work/replay/route.json"
jq -e --arg root "$work/graph" '.DockerRootDir==$root and (.Rootless|type)=="boolean"' "$work/replay/info.json" >/dev/null
"${req[@]}" -H @"$work/auth" "$api/endpoints/$endpoint/docker/info" | jq -e --slurpfile saved "$work/replay/info.json" '.ID!=$saved[0].ID' >/dev/null
printf '%s' "$base" >"$work/replay/base"
"${run[@]}" --rm -v "$work/replay:/replay:ro" "$image" python /oracle.py >"$work/identity"
(cd backend-go && RT_PORTAINER_PODMAN_DIR="$work" go test -mod=readonly ./internal/adapter/runtimeprobe -run '^TestOwnedPortainerPodmanIdentity$' -count=1 -v)
