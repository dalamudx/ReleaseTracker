#!/usr/bin/env bash
# The oracle never mounts a real instance, the repository tree, or a runtime socket.
set -euo pipefail
cd "$(git rev-parse --show-toplevel)"
case ${1:-} in
    vectors) entry=compat/vectors/oracle.py ;;
    version-order) entry=compat/vectors/version_order.py ;;
    current-view) entry=compat/currentview/oracle.py ;;
    queue) entry=compat/queue/oracle.py ;;
    fetch-ingress) entry=compat/queue/fetch.py ;;
    schedule) entry=compat/schedule/oracle.py ;;
    github) entry=compat/github/oracle.py ;;
    registry) entry=compat/registry/oracle.py ;;
    registry-window) entry=compat/registry/window.py ;;
    tracker-management) entry=compat/management/oracle.py ;;
    executor-history) entry=compat/management/executor_history.py ;;
    logout|session-refresh|browser-session|local-auth|oidc) entry=compat/management/logout.py ;;
    credentials-keys) entry=compat/management/security_keys.py ;;
    settings-policy) entry=compat/management/settings_policy.py ;;
    notification-templates) entry=compat/management/notification_templates.py ;;
    notifiers-outbox) entry=compat/management/notifiers_outbox.py ;;
    observability) entry=compat/management/observability.py ;;
    backup-restore) entry=compat/management/backup_restore.py ;;
    cli-commands) entry=compat/management/cli_commands.py ;;
    snapshot-locks) entry=compat/management/snapshot_locks.py ;;
    docker-live-review|docker-live-update) entry=compat/management/snapshot_locks.py ;;
    task-commands) entry=compat/management/task_commands.py ;;
    source-removal) entry=compat/management/source_removal.py ;;
    runtime-material) entry=compat/runtime/material.py ;;
    runtime-portainer) entry=compat/runtime/portainer.py ;;
    engine-images) entry=compat/runtime/engine_images.py ;;
    engine-projection) entry=compat/runtime/engine_projection.py ;;
    docker-identity) entry=compat/runtime/docker_identity.py ;;
    podman-lineage) entry=compat/runtime/podman_lineage.py ;;
    engine-capture|podman-live-review) entry=compat/runtime/engine_capture.py ;;
    podman-compose-review) entry=compat/runtime/podman_compose_review.py ;;
    portainer-podman-identity) entry=compat/runtime/portainer_podman_identity.py ;;
    configuration-images) entry=compat/runtime/configuration_images.py ;;
    deploy-plan) entry=compat/deployplan/oracle.py ;;
    deploy-approval) entry=compat/deployplan/approval.py ;;
    deploy-stage) entry=compat/deployplan/staging.py ;;
    deploy-plan-http) entry=compat/deployplan/http.py ;;
    approval-windows) entry=compat/deployplan/approval_windows.py ;;
    outbound-policy) entry=compat/deployplan/outbound_policy.py ;;
    application-http) entry=compat/deployplan/application_http.py ;;
    application-tcp) entry=compat/deployplan/application_tcp.py ;;
    application-derived) entry=compat/deployplan/application_derived.py ;;
    application-auto) entry=compat/deployplan/application_auto.py ;;
    readiness-handoff) entry=compat/deployplan/readiness.py ;;
    runtime-health-watch) entry=compat/deployplan/watch.py ;;
    ssh-recovery) entry=compat/ssh/recovery.py ;;
    ssh-image-plan) entry=compat/ssh/image_plan.py ;;
    ssh-artifact) entry=compat/ssh/artifact.py ;;
    engine-artifact) entry=compat/runtime/engine_artifact.py ;;
    container-admission) entry=compat/runtime/container_admission.py ;;
    compose-admission) entry=compat/runtime/compose_admission.py ;;
    ssh-readiness) entry=compat/ssh/readiness.py ;;
    ssh-readiness-probe) entry=compat/ssh/readiness_probe.py ;;
    portainer-readiness-probe) entry=compat/portainer/readiness_probe.py ;;
    ssh-override) entry=compat/ssh/override.py ;;
    ssh-discovery) entry=compat/ssh/discovery.py ;;
    ssh-project) entry=compat/ssh/project.py ;;
    ssh-identity) entry=compat/ssh/identity.py ;;
    portainer-identity) entry=compat/runtime/stack_identity.py ;;
    portainer-stack-plan) entry=compat/runtime/stack_plan.py ;;
    helm-recreated) entry=compat/helmrelease/recreated.py ;;
    workload-digest) entry=compat/runtime/workload_digest.py ;;
    pod-diagnosis) entry=compat/runtime/pod_diagnosis.py ;;
    workload-rollout) entry=compat/runtime/workload_rollout.py ;;
    workload-plan) entry=compat/runtime/workload.py ;;
    workload-snapshot) entry=compat/runtime/workload_snapshot.py ;;
    portainer-member) entry=compat/runtime/stack_member.py ;;
    kube-admission) entry=compat/runtime/kube_admission.py ;;
    helm-admission) entry=compat/runtime/helm_admission.py ;;
    kube-artifacts) entry=compat/runtime/kube_artifacts.py ;;
    kube-snapshot) entry=compat/runtime/kube_snapshot.py ;;
    kube-version-evidence) entry=compat/runtime/kube_version_evidence.py ;;
    manual-windows) entry=compat/management/manual_windows.py ;;
    recovery-snapshot) entry=compat/runtime/recovery_snapshot.py ;;
    recovery-workload) entry=compat/runtime/recovery_workload.py ;;
    recovery-submission) entry=compat/runtime/recovery_submission.py ;;
    runtime-kube) entry=compat/runtime/kube.py ;;
    providers) entry=compat/providers/oracle.py ;;
    candidates|candidate-readback) entry=compat/candidates/oracle.py ;;
    retained-history|retained-readback|retention-protection|retention-quota) entry=compat/candidates/retained_history.py ;;
    channel-patterns) entry=compat/candidates/channel_patterns.py ;;
    binding-readback) entry=compat/candidates/binding_readback.py ;;
    legacy-bindings) entry=compat/candidates/legacy_bindings.py ;;
    changelog) entry=compat/changelog/oracle.py ;;
    source-history) entry=compat/candidates/source_history.py ;;
    tracker-history) entry=compat/candidates/tracker_history.py ;;
    version-preview) entry=compat/candidates/version_preview.py ;;
    templates) entry=compat/templates/oracle.py ;;
    inventory) entry=compat/inventory/oracle.py ;;
    benchmark) entry=compat/benchmark/oracle.py ;;
    fixture|preflight|taskpage) entry=compat/fixture/oracle.py ;;
    *) echo 'usage: bash compat/run-oracle.sh {vectors|version-order|current-view|queue|fetch-ingress|schedule|github|registry|registry-window|tracker-management|executor-history|snapshot-locks|task-commands|source-removal|runtime-material|engine-images|engine-projection|docker-identity|podman-lineage|engine-capture|configuration-images|runtime-portainer|runtime-kube|deploy-plan|deploy-approval|deploy-stage|deploy-plan-http|approval-windows|readiness-handoff|application-derived|application-auto|application-tcp|application-http|outbound-policy|runtime-health-watch|ssh-recovery|ssh-image-plan|ssh-artifact|engine-artifact|container-admission|compose-admission|ssh-readiness|ssh-override|ssh-discovery|ssh-project|ssh-identity|portainer-identity|portainer-stack-plan|helm-recreated|workload-digest|pod-diagnosis|workload-rollout|workload-plan|workload-snapshot|helm-admission|kube-admission|kube-artifacts|recovery-snapshot|recovery-workload|recovery-submission|providers|candidates|candidate-readback|retained-history|retained-readback|retention-protection|retention-quota|binding-readback|legacy-bindings|channel-patterns|version-preview|changelog|source-history|tracker-history|templates|inventory|benchmark|fixture|preflight|taskpage}' >&2; exit 2 ;;
esac
image=$(jq -er .image compat/baseline/release.json)
work=$(mktemp -d /data/temp/pi-task.XXXXXX)
export TMPDIR=$work TMP=$work TEMP=$work
p=(podman --root "$work/graph" --runroot "$work/run" --tmpdir "$work/libpod" --events-backend none)
cleanup() {
    "${p[@]}" rm -f -t 1 oracle >/dev/null 2>&1 || true
    if findmnt -rn -o TARGET | grep -F "$work/" >/dev/null; then echo "Mounted: $work" >&2; return 1; fi
    rm -rf -- "$work" && test ! -e "$work"
}
trap 'rc=$?; cleanup || exit 1; exit "$rc"' EXIT
trap 'exit 130' INT TERM
"${p[@]}" pull --quiet "$image" >&2
run=("${p[@]}" run --name oracle --pull=never --network=none --no-healthcheck --cap-drop=ALL --security-opt=no-new-privileges -v "$PWD/$entry:/oracle.py:ro")
if [[ $1 == docker-live-review || $1 == docker-live-update ]]; then
    source compat/runtime/docker_live_review.sh
    exit 0
fi
if [[ $1 == portainer-podman-identity ]]; then
    source compat/runtime/portainer_podman_identity.sh
    exit 0
fi
if [[ $1 == podman-compose-review ]]; then
    source compat/runtime/podman_compose_review.sh
    exit 0
fi
if [[ $1 == engine-capture || $1 == podman-live-review ]]; then
    source compat/runtime/podman_capture.sh
    exit 0
fi
if [[ $1 == podman-lineage ]]; then
    mkdir -m 700 "$work/data"
    "${run[@]}" --rm -v "$work/data:/app/backend/data:Z" "$image" python /oracle.py
    (cd backend && RT_PODMAN_LINEAGE="$work/data" go test -mod=readonly ./repository/sqlite -run '^TestReleasedPodmanSnapshotLineage$' -count=1 -v)
    exit 0
fi
if [[ $1 == docker-identity ]]; then
    "${run[@]}" --rm "$image" python /oracle.py > "$work/docker-identity.json"
    (cd backend && RT_DOCKER_IDENTITY="$work/docker-identity.json" go test -mod=readonly ./internal/adapter/runtimeprobe -run '^TestReleasedDockerIdentity$' -count=1 -v)
    exit 0
fi
if [[ $1 == engine-projection ]]; then
    "${run[@]}" --rm "$image" python /oracle.py > "$work/engine-projection.json"
    (cd backend && RT_ENGINE_PROJECTION="$work/engine-projection.json" go test -mod=readonly ./domain/recovery -run '^TestReleasedEngineContainerProjection$' -count=1 -v)
    exit 0
fi
if [[ $1 == configuration-images ]]; then
    "${run[@]}" --rm "$image" python /oracle.py > "$work/configuration-images.json"
    (cd backend && RT_CONFIGURATION_IMAGES="$work/configuration-images.json" go test -mod=readonly ./internal/adapter/runtimeprobe -run '^TestReleasedConfigurationImages$' -count=1 -v)
    exit 0
fi
if [[ $1 == engine-images ]]; then
    "${run[@]}" --rm "$image" python /oracle.py > "$work/engine-images.json"
    (cd backend && RT_ENGINE_IMAGES="$work/engine-images.json" go test -mod=readonly ./internal/adapter/runtimeprobe -run '^TestReleasedEngineImages$' -count=1 -v)
    exit 0
fi
if [[ $1 == benchmark ]]; then
    mkdir "$work/data"
    run+=(--cpus=1 --memory=512m --memory-swap=512m -v "$work/data:/app/backend/data:Z" -e "IMAGE_SIZE=$("${p[@]}" image inspect --format '{{.Size}}' "$image")" -e "IMAGE=$image")
    for mode in migrate-and-serve serve; do
        start=$(python -c 'import time; print(time.monotonic())')
        "${run[@]}" -d "$image" "$mode" >/dev/null
        timeout 95 "${p[@]}" exec oracle python /oracle.py ready "$start" > "$work/$mode.json"
        "${p[@]}" stop -t 15 oracle >/dev/null
        "${p[@]}" rm oracle >/dev/null
    done
    "${run[@]}" --rm "$image" python /oracle.py workload | jq --slurpfile empty "$work/migrate-and-serve.json" --slurpfile existing "$work/serve.json" '. + {empty:$empty[0],existing:$existing[0]}'
elif [[ $1 == recovery-submission ]]; then
    mkdir -m 700 "$work/data"
    (cd backend && RT_HANDOFF_EXPORT="$work/data" TZ=UTC go test -mod=readonly ./repository/sqlite -run ^TestFetchToDesiredQueue$ -count=1)
    "${run[@]}" --rm -v "$work/data:/app/backend/data:Z" "$image" python /oracle.py
    (cd backend && TZ=UTC RT_REVIEWED_ROLLBACK="$work/data" go test -mod=readonly ./repository/sqlite -run ^TestReleasedRollbackConfirmation$ -count=1)
elif [[ $1 == recovery-workload ]]; then
    "${run[@]}" --rm "$image" python /oracle.py > "$work/recovery-workload.json"
    (cd backend && RT_RECOVERY_WORKLOAD="$work/recovery-workload.json" go test -mod=readonly ./internal/adapter/runtimeprobe -run ^TestReleasedRecoveryWorkload$ -count=1)
elif [[ $1 == recovery-snapshot ]]; then
    mkdir -m 700 "$work/data"
    (cd backend && RT_HANDOFF_EXPORT="$work/data" TZ=UTC go test -mod=readonly ./repository/sqlite -run ^TestFetchToDesiredQueue$ -count=1)
    "${run[@]}" --rm -e TZ=UTC -v "$work/data:/app/backend/data:Z" "$image" python /oracle.py
    (cd backend && RT_RECOVERY_DB="$work/data" go test -mod=readonly ./repository/sqlite -run ^TestReleasedRecoverySnapshot$ -count=1)
    (cd backend && RT_RECOVERY_DB="$work/data" go test -mod=readonly ./repository/sqlite -run ^TestReleasedSSHEnvelope$ -count=1)
    "${run[@]}" --rm -e RT_READ_GO_SSH_SNAPSHOT=1 -v "$work/data:/app/backend/data:Z" "$image" python /oracle.py
elif [[ $1 == manual-windows ]]; then
    mkdir -m 700 "$work/data"
    (cd backend && RT_HANDOFF_EXPORT="$work/data" TZ=UTC go test -mod=readonly ./repository/sqlite -run ^TestFetchToDesiredQueue$ -count=1)
    "${run[@]}" --rm -e TZ=UTC -v "$work/data:/app/backend/data:Z" "$image" python /oracle.py
    if [[ ${RT_EXECUTOR_UI:-0} == 1 ]]; then
        "${run[@]}" --rm -v "$work/data:/replay:Z" "$image" cp -r /app/backend/static /replay/spa
    fi
    (cd backend && TZ=UTC RT_MANUAL_WINDOWS_DB="$work/data" go test -mod=readonly ./repository/sqlite -run ^TestReleasedManualWindows$ -count=1 -v)
elif [[ $1 == workload-snapshot ]]; then
    mkdir -m 700 "$work/data"
    (cd backend && RT_HANDOFF_EXPORT="$work/data" TZ=UTC go test -mod=readonly ./repository/sqlite -run ^TestFetchToDesiredQueue$ -count=1)
    if [[ -n ${RT_SSH_QUEUE_PEER:-} ]]; then
        [[ $RT_SSH_QUEUE_PEER =~ ^/data/temp/pi-task\.[a-zA-Z0-9_\-]+/ssh-peer\.json$ && -f $RT_SSH_QUEUE_PEER && ! -L $RT_SSH_QUEUE_PEER ]] || exit 2
        cp -- "$RT_SSH_QUEUE_PEER" "$work/data/ssh-peer.json"
        run+=(-e RT_SSH_QUEUE_ORACLE=1)
    fi
    "${run[@]}" --rm -e TZ=UTC -v "$work/data:/app/backend/data:Z" "$image" python /oracle.py
    (cd backend && TZ=UTC RT_WORKLOAD_DB="$work/data" go test -mod=readonly ./repository/sqlite -run ^TestReleasedWorkloadSnapshot$ -count=1)
    if [[ -n ${RT_SSH_QUEUE_PEER:-} ]]; then cp -a -- "$work/data" "$work/ssh-recover"; fi
    if [[ -n ${RT_SSH_QUEUE_PEER:-} ]]; then (cd backend && RT_WORKLOAD_DB="$work/data" go test -mod=readonly ./repository/sqlite -run '^TestLiveReleasedSSH(TaskPreview|RecoveryPreflight|DiscoveryHTTP)$' -count=1 -v); fi
    if [[ -n ${RT_SSH_QUEUE_PEER:-} ]]; then
        (cd backend && RT_WORKLOAD_DB="$work/ssh-recover" go test -mod=readonly ./repository/sqlite -run '^TestReleasedSSHRestoreFileTask$' -count=1 -v)
        # Only the fixture operator changes the simulated native image; restoring files must not do this.
        touch "${RT_SSH_QUEUE_PEER%/*}/operator-reconciled"
        (cd backend && RT_WORKLOAD_DB="$work/ssh-recover" go test -mod=readonly ./repository/sqlite -run '^TestReleasedSSHUnlockTask$' -count=1 -v)
    fi
    (cd backend && TZ=UTC RT_WORKLOAD_DB="$work/data" go test -mod=readonly ./repository/sqlite -run ^TestReleasedSSHQueueReview$ -count=1)
elif [[ $1 == outbound-policy ]]; then
    "${run[@]}" --rm "$image" python /oracle.py > "$work/http-policy.json"
    (cd backend && RT_HTTP_POLICY="$work/http-policy.json" go test -mod=readonly ./internal/adapter/outboundhttp -run '^TestReleasedAddressPolicy$' -count=1 -v)
elif [[ $1 == application-http ]]; then
    # Assign the test address only on a private loopback. Neither implementation gets a route off-host.
    unshare --net bash -eu -c '
        ip link set lo up; ip addr add 11.0.0.1/32 dev lo
        work=$1; image=$2; entry=$3; shift 3
        "$@" run --rm --name oracle --pull=never --network="ns:/proc/$$/ns/net" --no-healthcheck --cap-drop=ALL --security-opt=no-new-privileges -v "$PWD/$entry:/oracle.py:ro" "$image" python /oracle.py > "$work/application.json"
        cd backend; RT_APPLICATION_HTTP="$work/application.json" go test -mod=readonly -count=1 -v ./internal/adapter/healthprobe -run "^TestReleasedManualHTTP$"
        RT_APPLICATION_HTTP="$work/application.json" go test -mod=readonly -count=1 -v ./repository/sqlite -run "^TestManualHTTPReadinessAfterRestart$"
    ' _ "$work" "$image" "$entry" "${p[@]}"
elif [[ $1 == application-derived ]]; then
    "${run[@]}" --rm "$image" python /oracle.py > "$work/derived.json"
    (cd backend && RT_DERIVED_CASES="$work/derived.json" go test -mod=readonly ./internal/adapter/runtimeprobe -run '^TestReleasedDerivedEndpoint$' -count=1 -v)
    (cd backend && RT_DERIVED_CASES="$work/derived.json" go test -mod=readonly ./internal/adapter/healthprobe -run '^TestReleasedGroupedApplication$' -count=1 -v)
elif [[ $1 == application-auto ]]; then
    "${run[@]}" --rm "$image" python /oracle.py > "$work/application-auto.json"
    (cd backend && RT_AUTO_CASES="$work/application-auto.json" go test -mod=readonly ./internal/adapter/runtimeprobe -run '^TestReleasedEngineAutoProbe$' -count=1 -v)
elif [[ $1 == application-tcp ]]; then
    "${run[@]}" --rm "$image" python /oracle.py > "$work/application.json"
    (cd backend && RT_APPLICATION_TCP="$work/application.json" go test -mod=readonly ./internal/adapter/healthprobe -run '^TestApplicationAfterNative$' -count=1 -v)
elif [[ $1 == runtime-health-watch ]]; then
    "${run[@]}" --rm "$image" python /oracle.py > "$work/watch.json"
    (cd backend && RT_WATCH_CASES="$work/watch.json" go test -mod=readonly ./usecase/readiness -run '^TestReleasedWatchEpisodes$' -count=1 -v)
elif [[ $1 == readiness-handoff ]]; then
    mkdir -m 700 "$work/data"
    (cd backend && RT_HANDOFF_EXPORT="$work/data" TZ=UTC go test -mod=readonly ./repository/sqlite -run ^TestFetchToDesiredQueue$ -count=1)
    "${run[@]}" --rm -e TZ=UTC -v "$work/data:/app/backend/data:Z" "$image" python /oracle.py
    (cd backend && RT_READINESS_CASES="$work/data/readiness-steps.json" go test -mod=readonly ./usecase/readiness -run ^TestReleasedTransitions$ -count=1)
    (cd backend && TZ=UTC RT_FINALIZE_DIR="$work/data" go test -mod=readonly ./repository/sqlite -run '^TestReleasedReadiness(Recheck|Finalization|RecheckSettlement|Profiles)$' -count=1 -v)
elif [[ $1 == pod-diagnosis ]]; then
    "${run[@]}" --rm "$image" python /oracle.py > "$work/pod-diagnosis.json"
    (cd backend && RT_POD_DIAGNOSIS="$work/pod-diagnosis.json" go test -mod=readonly ./internal/adapter/runtimeprobe -run '^TestReleasedPodDiagnosis$' -count=1 -v)
elif [[ $1 == workload-rollout ]]; then
    "${run[@]}" --rm "$image" python /oracle.py > "$work/rollout.json"
    (cd backend && RT_ROLLOUT_ORACLE="$work/rollout.json" go test -mod=readonly ./internal/adapter/runtimeprobe -run ^TestReleasedRolloutConditions$ -count=1)
elif [[ $1 == ssh-recovery ]]; then
    if [[ -n ${RT_SSH_RECONCILE_RECORD:-} ]]; then
        [[ $RT_SSH_RECONCILE_RECORD =~ ^/data/temp/pi-task\.[a-zA-Z0-9_\-]+/reconcile\.json$ && -f $RT_SSH_RECONCILE_RECORD && ! -L $RT_SSH_RECONCILE_RECORD ]] || exit 2
        "${run[@]}" --rm -e RT_SSH_RECONCILE_REPLAY=1 -v "$RT_SSH_RECONCILE_RECORD:/reconcile.json:ro,Z" "$image" python /oracle.py
    fi
    "${run[@]}" --rm "$image" python /oracle.py > "$work/ssh-recovery.json"
    (cd backend && RT_SSH_RECOVERY="$work/ssh-recovery.json" go test -mod=readonly ./internal/adapter/sshruntime -run ^TestReleasedRecoveryFiles$ -count=1)
elif [[ $1 == ssh-image-plan ]]; then
    "${run[@]}" --rm "$image" python /oracle.py > "$work/plan.json"
    (cd backend && RT_SSH_IMAGE_PLAN="$work/plan.json" go test -mod=readonly ./internal/adapter/sshruntime -run ^TestReleasedComposeImagePlan$ -count=1)
elif [[ $1 == portainer-readiness-probe ]]; then
    "${run[@]}" --rm "$image" python /oracle.py > "$work/probe.json"
    (cd backend && RT_STACK_PROBE="$work/probe.json" go test -mod=readonly ./usecase/readiness -run '^TestReleasedStackProbe$' -count=1 -v)
elif [[ $1 == ssh-readiness-probe ]]; then
    "${run[@]}" --rm "$image" python /oracle.py > "$work/probe.json"
    (cd backend && RT_SSH_PROBE="$work/probe.json" go test -mod=readonly ./usecase/readiness -run "TestReleasedSSHProbe|TestSSHIdentityEnrollmentRequiresDurability" -count=1 -v)
elif [[ $1 == ssh-readiness ]]; then
    "${run[@]}" --rm "$image" python /oracle.py > "$work/readiness.json"
    (cd backend && RT_SSH_BASELINE="$work/readiness.json" go test -mod=readonly ./internal/adapter/sshruntime -run ^TestReleasedSSHBaseline$ -count=1 -v)
elif [[ $1 == compose-admission ]]; then
    "${run[@]}" --rm "$image" python /oracle.py > "$work/admission.json"
    (cd backend && RT_COMPOSE_ADMISSION="$work/admission.json" go test -mod=readonly ./domain/deployplan -run '^TestReleasedComposeConfigurations$' -count=1 -v)
elif [[ $1 == container-admission ]]; then
    "${run[@]}" --rm "$image" python /oracle.py > "$work/admission.json"
    (cd backend && RT_CONTAINER_ADMISSION="$work/admission.json" go test -mod=readonly ./domain/deployplan -run ^TestReleasedContainerAdmission$ -count=1 -v)
elif [[ $1 == engine-artifact ]]; then
    "${run[@]}" --rm "$image" python /oracle.py > "$work/artifact.json"
    (cd backend && RT_ENGINE_ARTIFACT="$work/artifact.json" go test -mod=readonly ./domain/deployplan -run ^TestReleasedEngineArtifact$ -count=1 -v)
elif [[ $1 == ssh-artifact ]]; then
    "${run[@]}" --rm "$image" python /oracle.py > "$work/artifact.json"
    (cd backend && RT_SSH_ARTIFACT="$work/artifact.json" go test -mod=readonly ./domain/deployplan -run ^TestReleasedSSHArtifact$ -count=1 -v)
elif [[ $1 == ssh-override ]]; then
    "${run[@]}" --rm "$image" python /oracle.py > "$work/override.json"
    (cd backend && RT_SSH_OVERRIDE="$work/override.json" go test -mod=readonly ./internal/adapter/sshruntime -run ^TestReleasedOverride$ -count=1 -v)
elif [[ $1 == ssh-discovery ]]; then
    "${run[@]}" --rm "$image" python /oracle.py > "$work/discovery.json"
    (cd backend && RT_SSH_DISCOVERY="$work/discovery.json" go test -mod=readonly ./internal/adapter/sshruntime -run ^TestReleasedDiscovery$ -count=1 -v)
elif [[ $1 == ssh-project ]]; then
    "${run[@]}" --rm "$image" python /oracle.py > "$work/project.json"
    (cd backend && RT_SSH_PROJECT="$work/project.json" go test -mod=readonly ./internal/adapter/sshruntime -run ^TestReleasedComposeProject$ -count=1)
elif [[ $1 == ssh-identity ]]; then
    "${run[@]}" --rm "$image" python /oracle.py > "$work/ssh.json"
    (cd backend && RT_SSH_IDENTITY="$work/ssh.json" go test -mod=readonly ./internal/adapter/sshruntime -run ^TestReleasedSSHIdentity$ -count=1)
elif [[ $1 == portainer-identity ]]; then
    "${run[@]}" --rm "$image" python /oracle.py > "$work/identity.json"
    (cd backend && RT_PORTAINER_IDENTITY="$work/identity.json" go test -mod=readonly ./internal/adapter/runtimeprobe -run ^TestReleasedPortainerIdentity$ -count=1)
elif [[ $1 == portainer-stack-plan ]]; then
    "${run[@]}" --rm "$image" python /oracle.py > "$work/stack.json"
    (cd backend && RT_STACK_PLAN="$work/stack.json" go test -mod=readonly ./internal/adapter/runtimeprobe -run ^TestReleasedStackPlan$ -count=1)
elif [[ $1 == helm-recreated ]]; then
    [[ ${RT_HELM_FACTS:-} =~ ^/data/temp/pi-task\.[a-zA-Z0-9]+/release-facts.json$ && -f $RT_HELM_FACTS && ! -L $RT_HELM_FACTS ]] || exit 2
    mkdir "$work/scratch"
    "${run[@]}" --rm -v "$RT_HELM_FACTS:/helm-facts.json:ro" -v "$work/scratch:/data/temp/oracle:Z" -e TMPDIR=/data/temp/oracle -e TMP=/data/temp/oracle -e TEMP=/data/temp/oracle -e PYTHONDONTWRITEBYTECODE=1 "$image" python /oracle.py
elif [[ $1 == workload-digest ]]; then
    "${run[@]}" --rm "$image" python /oracle.py
elif [[ $1 == workload-plan ]]; then
    "${run[@]}" --rm "$image" python /oracle.py > "$work/workload.json"
    (cd backend && RT_WORKLOAD_CASES="$work/workload.json" go test -mod=readonly ./internal/adapter/runtimeprobe -run ^TestReleasedWorkloadPlan$ -count=1)
elif [[ $1 == approval-windows ]]; then
    mkdir "$work/data" "$work/replay"
    "${run[@]}" --rm -v "$work/data:/app/backend/data:Z" -v "$work/replay:/replay:Z" "$image" python /oracle.py
    (cd backend && RT_APPROVAL_WINDOWS_DB="$work/replay" go test -mod=readonly ./repository/sqlite -run '^TestReleasedApprovalWindows$' -count=1 -v)
elif [[ $1 == deploy-plan ]]; then
    "${run[@]}" --rm "$image" python /oracle.py > "$work/plan.json"
    (cd backend && RT_DEPLOY_PLAN="$work/plan.json" go test -mod=readonly ./domain/deployplan -run ^TestReleasedReview$ -count=1)
elif [[ $1 == source-history || $1 == tracker-history || $1 == fetch-ingress || $1 == tracker-management || $1 == browser-session || $1 == local-auth || $1 == oidc || $1 == credentials-keys || $1 == settings-policy || $1 == notification-templates || $1 == notifiers-outbox || $1 == observability || $1 == backup-restore || $1 == cli-commands || $1 == session-refresh || $1 == logout || $1 == executor-history || $1 == snapshot-locks || $1 == task-commands || $1 == source-removal || $1 == runtime-material || $1 == runtime-portainer || $1 == runtime-kube || $1 == deploy-approval || $1 == deploy-stage || $1 == deploy-plan-http ]]; then
    mkdir "$work/data" "$work/replay"
    oracle_args=()
    if [[ $1 == browser-session || $1 == local-auth || $1 == oidc ]]; then oracle_args+=("$1"); fi
    "${run[@]}" --rm -v "$work/data:/app/backend/data:Z" -v "$work/replay:/replay:Z" "$image" python /oracle.py "${oracle_args[@]}"
    if [[ $1 == task-commands ]]; then
        (cd backend && TZ=UTC RT_TASK_COMMANDS_DB="$work/replay" go test -mod=readonly ./repository/sqlite -run '^TestReleasedTask(Commands|Detail)$' -count=1 -v)
        if [[ ${RT_EXECUTOR_UI:-0} == 1 ]]; then
            "${run[@]}" --rm -v "$work/replay:/replay:Z" "$image" cp -r /app/backend/static /replay/spa
            (cd backend && TZ=UTC RT_TASK_UI_DB="$work/replay" go test -mod=readonly ./repository/sqlite -run '^TestTaskCommandsSPA$' -count=1 -v)
        fi
    elif [[ $1 == snapshot-locks ]]; then
        if [[ ${RT_EXECUTOR_UI:-0} == 1 ]]; then
            "${run[@]}" --rm -v "$work/replay:/replay:Z" "$image" cp -r /app/backend/static /replay/spa
            (cd backend && TZ=UTC RT_SNAPSHOT_UI_DB="$work/replay" go test -mod=readonly ./repository/sqlite -run '^TestSnapshotManagementSPA$' -count=1 -v)
        fi
        (cd backend && TZ=UTC RT_SNAPSHOT_LOCK_DB="$work/replay" go test -mod=readonly ./repository/sqlite -run '^TestReleasedSnapshotLocks$' -count=1 -v)
    elif [[ $1 == local-auth ]]; then
        (cd backend && TZ=UTC RT_LOCAL_AUTH_DB="$work/replay" go test -mod=readonly ./repository/sqlite -run '^TestReleasedLocalAuth$' -count=1 -v)
        "${run[@]}" --rm -v "$work/replay:/app/backend/data:Z" -v "$work/replay:/replay:Z" "$image" python /oracle.py local-auth-readback
    elif [[ $1 == oidc ]]; then
        (cd backend && TZ=UTC RT_OIDC_DB="$work/replay" go test -mod=readonly ./repository/sqlite -run '^TestReleasedOIDC$' -count=1 -v)
        "${run[@]}" --rm -v "$work/replay:/app/backend/data:Z" -v "$work/replay:/replay:Z" "$image" python /oracle.py oidc-readback
    elif [[ $1 == credentials-keys ]]; then
        (cd backend && TZ=UTC RT_CRED_KEYS_DB="$work/replay" go test -mod=readonly ./repository/sqlite -run '^TestReleasedCredentialsAndKeys$' -count=1 -v)
        "${run[@]}" --rm -v "$work/replay:/app/backend/data:Z" -v "$work/replay:/replay:Z" "$image" python /oracle.py readback
    elif [[ $1 == settings-policy ]]; then
        (cd backend && TZ=UTC RT_SETTINGS_DB="$work/replay" go test -mod=readonly ./repository/sqlite -run '^TestReleasedSettingsAndInboundPolicy$' -count=1 -v)
    elif [[ $1 == notification-templates ]]; then
        (cd backend && TZ=UTC RT_TEMPLATES_DB="$work/replay" go test -mod=readonly ./repository/sqlite -run '^TestReleasedNotificationTemplatesOracle$' -count=1 -v)
    elif [[ $1 == notifiers-outbox ]]; then
        (cd backend && TZ=UTC RT_NOTIFIERS_DB="$work/replay" go test -mod=readonly ./repository/sqlite -run '^TestReleasedNotifiersAndChannelPayloadsOracle$' -count=1 -v)
    elif [[ $1 == observability ]]; then
        (cd backend && TZ=UTC RT_OBSERVABILITY_DB="$work/replay" go test -mod=readonly ./repository/sqlite -run '^TestReleasedObservabilityOracle$' -count=1 -v)
    elif [[ $1 == backup-restore ]]; then
        (cd backend && TZ=UTC RT_BACKUP_RESTORE_DB="$work/replay" go test -mod=readonly ./repository/sqlite -run '^TestReleasedBackupAndRestoreOracle$' -count=1 -v)
        "${run[@]}" --rm -v "$work/replay:/replay:ro" "$image" python /oracle.py --verify-go-zip
    elif [[ $1 == cli-commands ]]; then
        (cd backend && TZ=UTC RT_CLI_ORACLE_DB="$work/replay" go test -mod=readonly ./internal/cli -run '^TestReleasedCLICommandsOracle$' -count=1 -v)
        "${run[@]}" --rm -v "$work/replay:/replay:ro" "$image" python /oracle.py --verify-go-reset
    elif [[ $1 == browser-session ]]; then
        (cd backend && TZ=UTC RT_BROWSER_DB="$work/replay" go test -mod=readonly ./repository/sqlite -run '^TestReleasedBrowserSession$' -count=1 -v)
    elif [[ $1 == session-refresh ]]; then
        (cd backend && TZ=UTC RT_REFRESH_DB="$work/replay" go test -mod=readonly ./repository/sqlite -run '^TestRefreshReleasedPair$' -count=1 -v)
        "${run[@]}" --rm -v "$work/replay:/app/backend/data:Z" -v "$work/replay:/replay:Z" "$image" python /oracle.py readback
    elif [[ $1 == logout ]]; then
        (cd backend && TZ=UTC RT_LOGOUT_DB="$work/replay" go test -mod=readonly ./repository/sqlite -run '^TestReleasedLogout$' -count=1 -v)
    elif [[ $1 == executor-history ]]; then
        (cd backend && TZ=UTC RT_EXECUTOR_HISTORY_DB="$work/replay" go test -mod=readonly ./repository/sqlite -run '^TestReleasedExecutorHistory' -count=1 -v)
        if [[ ${RT_EXECUTOR_UI:-0} == 1 ]]; then
            "${run[@]}" --rm -v "$work/replay:/replay:Z" "$image" cp -r /app/backend/static /replay/spa
            (cd backend && TZ=UTC RT_EXECUTOR_UI_DB="$work/replay" go test -mod=readonly ./repository/sqlite -run '^TestExecutorConfigSPA$' -count=1 -v)
        fi
    elif [[ $1 == tracker-management ]]; then
        (cd backend && TZ=UTC RT_MANAGEMENT_DB="$work/replay" go test -mod=readonly ./repository/sqlite -run '^TestReleasedTracker(Pages|Commands|Edits)$' -count=1)
    elif [[ $1 == deploy-stage ]]; then
        (cd backend && RT_STAGE_DB="$work/replay" go test -mod=readonly ./repository/sqlite -run ^TestReleasedDeploymentStage$ -count=1 -v)
    elif [[ $1 == deploy-plan-http ]]; then
        (cd backend && TZ=UTC RT_PLAN_HTTP_DB="$work/replay" go test -mod=readonly ./repository/sqlite -run ^TestReleasedDeploymentPlanHTTP$ -count=1 -v)
        if [[ ${RT_EXECUTOR_UI:-0} == 1 ]]; then
            cp "$work/replay/base.db" "$work/replay/releases.db"
            cp "$work/replay/stored/system-secrets.json" "$work/replay/"
            "${run[@]}" --rm -v "$work/replay:/replay:Z" "$image" cp -r /app/backend/static /replay/spa
            (cd backend && TZ=UTC RT_PLAN_UI_DB="$work/replay" go test -mod=readonly ./repository/sqlite -run '^TestDeploymentReviewSPA$' -count=1 -v)
        fi
    elif [[ $1 == deploy-approval ]]; then
        (cd backend && RT_APPROVAL_DB="$work/replay" go test -mod=readonly ./repository/sqlite -run ^TestReleasedApprovalCheck$ -count=1)
    elif [[ $1 == runtime-kube ]]; then
        (cd backend && RT_KUBE_PROBE="$work/replay" go test -mod=readonly ./internal/adapter/runtimeprobe -run '^(TestReleasedKube|TestReleasedWorkloadTargets)$' -count=1)
        (cd backend && TZ=UTC RT_KUBE_PROBE="$work/replay" go test -mod=readonly ./repository/sqlite -run ^TestReleasedRuntimeDiscoveryHTTP$ -count=1)
    elif [[ $1 == runtime-portainer ]]; then
        (cd backend && RT_PORTAINER_PROBE="$work/replay" go test -mod=readonly ./internal/adapter/runtimeprobe -run ^TestReleasedPortainer$ -count=1)
    elif [[ $1 == runtime-material ]]; then
        (cd backend && RT_MATERIAL_DB="$work/replay" go test -mod=readonly ./repository/sqlite -run ^TestReleasedRuntimeMaterial$ -count=1)
    elif [[ $1 == source-removal ]]; then
        if [[ ${RT_REMOVAL_UI:-0} == 1 ]]; then
            "${run[@]}" --rm -v "$work/replay:/replay:Z" "$image" cp -r /app/backend/static /replay/spa
            (cd backend && TZ=UTC RT_REMOVAL_DB="$work/replay" go test -mod=readonly ./repository/sqlite -run '^TestReleasedManagementSPA$' -count=1)
        fi
        (cd backend && TZ=UTC RT_REMOVAL_DB="$work/replay" go test -mod=readonly ./repository/sqlite -run TestReleasedRemovalConflict -count=1)
    elif [[ $1 == source-history ]]; then
        (cd backend && RT_SOURCE_HISTORY_DB="$work/replay" go test -mod=readonly ./repository/sqlite -run '^TestReleased(SourceHistory|InventoryBootstrap)$' -count=1)
    elif [[ $1 == fetch-ingress ]]; then
        (cd backend && RT_FETCH_DB="$work/replay" go test -mod=readonly ./repository/sqlite -run '^TestReleasedFetch(Ingress|Receipts|Dispatch|HTTP|Started|Outcomes|SignedFlow)$' -count=1)
    else
        (cd backend && RT_TRACKER_HISTORY_DB="$work/replay" go test -mod=readonly ./repository/sqlite -run '^TestReleased(TrackerHistory|CheckedHistory)$' -count=1) >&2
    fi
elif [[ $1 == binding-readback || $1 == legacy-bindings ]]; then
    mkdir "$work/data" "$work/replay"
    (cd backend && RT_BINDING_TEST_EXPORT="$work/replay" go test -mod=readonly ./repository/sqlite -run '^TestScopedContainerPublication$' -count=1) >&2
    if [[ $1 == legacy-bindings ]]; then
        "${run[@]}" --rm -v "$work/data:/app/backend/data:Z" -v "$work/replay:/replay:ro" "$image" python /oracle.py > "$work/results.json"
        (cd backend && RT_LEGACY_MANUAL_DB="$work/data" go test -mod=readonly ./repository/sqlite -run '^TestReleased(ManualImageRequests|GitOnlyAdmission)$' -count=1) >&2
        cat "$work/results.json"
        exit 0
    fi
    "${run[@]}" --rm -v "$work/data:/app/backend/data:Z" -v "$work/replay:/replay:ro" "$image" python /oracle.py > "$work/data/bindings.json"
    (cd backend && RT_BINDING_READBACK="$work/data" go test -mod=readonly ./repository/sqlite -run '^TestReleased(ExecutorBindings|ReturningRevision)$' -count=1) >&2
    cat "$work/data/bindings.json"
elif [[ $1 == retention-quota ]]; then
    mkdir "$work/data" "$work/replay"
    "${run[@]}" --rm -v "$work/data:/app/backend/data:Z" -v "$work/replay:/replay:Z" "$image" python /oracle.py --quota > "$work/quota.json"
    if [[ ${RT_QUOTA_READBACK:-0} == 1 ]]; then
        (cd backend && RT_QUOTA_TEST_DB="$work/replay" go test -mod=readonly ./repository/sqlite -run '^TestReleasedQuota$' -count=1) >&2
    fi
    cat "$work/quota.json"
elif [[ $1 == retention-protection ]]; then
    mkdir "$work/data" "$work/replay"
    "${run[@]}" --rm -v "$work/data:/app/backend/data:Z" -v "$work/replay:/replay:Z" "$image" python /oracle.py --protected --export > "$work/protection.json"
    if [[ ${RT_PROTECTION_READBACK:-0} == 1 ]]; then
        diff compat/candidates/retention_protection.json "$work/protection.json"
        (cd backend && RT_PROTECTION_TEST_DB="$work/replay" go test -mod=readonly ./repository/sqlite -run '^TestReleasedMergedProtection$' -count=1) >&2
    fi
    cat "$work/protection.json"
elif [[ $1 == retained-history || $1 == retained-readback ]]; then
    mkdir "$work/data"
    "${run[@]}" --rm -v "$work/data:/app/backend/data:Z" "$image" python /oracle.py > "$work/retained.json"
    if [[ $1 == retained-readback ]]; then
        diff compat/candidates/retained_history.json "$work/retained.json"
        (cd backend && RT_RETAINED_TEST_DB="$work/data" go test -mod=readonly ./repository/sqlite -run '^TestReleasedRetainedHistory$' -count=1) >&2
    fi
    cat "$work/retained.json"
elif [[ $1 == candidate-readback ]]; then
    (cd backend && RT_CANDIDATE_TEST_EXPORT="$work/replay" go test -mod=readonly ./repository/sqlite -run '^TestReleasedCandidateLedger$' -count=1) >&2
    mkdir "$work/data"
    "${run[@]}" --rm -v "$work/data:/app/backend/data:Z" -v "$work/replay:/replay:ro" -v "$PWD/compat/candidates/release.json:/expected.json:ro" "$image" python /oracle.py --verify-go
elif [[ $1 == current-view || $1 == queue || $1 == candidates || $1 == channel-patterns ]]; then
    mkdir "$work/data"
    "${run[@]}" --rm -v "$work/data:/app/backend/data:Z" "$image" python /oracle.py
elif [[ $1 == taskpage ]]; then
    mkdir -m 700 "$work/source" "$work/vectors" "$work/left" "$work/right"
    (cd backend && CGO_ENABLED=0 go build -mod=readonly -o "$work/preview" ./cmd/releasetracker)
    "${run[@]}" --rm -v "$work/source:/app/backend/data:Z" -v "$work/vectors:/vectors:Z" "$image" python /oracle.py preflight | diff - compat/fixture/shape.json
    sqlite3 "$work/source/releases.db" < compat/taskpage/seed.sql
    "${run[@]}" --rm -v "$work/source:/app/backend/data:Z" -v "$PWD/compat/currentview/oracle.py:/seed-current.py:ro" "$image" python /seed-current.py --seed-copy > "$work/current-report.json"
    diff <(jq -S .two_sources compat/currentview/release.json) <(jq -S .two_sources "$work/current-report.json")
    for side in left right; do
        dir="$work/$side"
        cp "$work/source/"{releases.db,system-secrets.json} "$dir/"
        (cd "$dir" && sha256sum -- * && stat --format '%n %s %y' -- *) > "$work/before"
        "${run[@]}" -d -e GIN_MODE=release -v "$work/preview:/preview:ro" -v "$dir:/app/backend/data:ro,Z" -v "$work/vectors:/vectors:Z" -v "$PWD/compat/taskpage/oracle.py:/probe.py:ro" "$image" python /probe.py "$side" >/dev/null
        if ! timeout 80 node compat/taskpage/browser.cjs "$work/vectors" "$side"; then "${p[@]}" logs oracle >&2; exit 1; fi
        "${p[@]}" stop -t 5 oracle >/dev/null
        "${p[@]}" rm oracle >/dev/null
        (cd "$dir" && sha256sum -- * && stat --format '%n %s %y' -- *) | diff "$work/before" -
    done
    python -B compat/differential/compare.py "$work/left/releases.db" "$work/right/releases.db" "$work/vectors/left.json" "$work/vectors/right.json"
elif [[ $1 == preflight ]]; then
    mkdir "$work/source" "$work/cases" "$work/vectors"
    (cd backend && CGO_ENABLED=0 go build -mod=readonly -o "$work/preview" ./cmd/releasetracker)
    "${run[@]}" --rm -v "$work/source:/app/backend/data:Z" -v "$work/vectors:/vectors:Z" "$image" python /oracle.py preflight | diff - compat/fixture/shape.json
    probe="$PWD/compat/preflight/check.py:/check.py:ro"
    "${run[@]}" --rm -v "$probe" -v "$work/source:/app/backend/data:ro,Z" -v "$work/cases:/cases:Z" "$image" python -B /check.py prepare
    fingerprint() { (cd "$1" && stat --format '%n %s %y' -- * && sha256sum -- *); }
    for dir in "$work/cases"/*; do
        name=${dir##*/}
        opts=()
        if [[ $name == legacy_override ]]; then opts=(-e RELEASETRACKER_DB_PATH=/other/releases.db); fi
        fingerprint "$dir" > "$work/before"
        "${run[@]}" -d "${opts[@]}" -e GIN_MODE=release -v "$work/vectors:/vectors:ro,Z" -v "$probe" -v "$work/preview:/preview:ro" -v "$dir:/app/backend/data:ro,Z" "$image" /preview serve >/dev/null
        reason=$("${p[@]}" exec oracle python -B /check.py "$name")
        "${p[@]}" stop -t 6 oracle >/dev/null
        test "$("${p[@]}" inspect --format '{{.State.ExitCode}}' oracle)" = 0
        "${p[@]}" logs oracle > "$work/probe.log" 2>&1
        if [[ -n $reason ]] && ! jq -se --arg reason "$reason" 'any(.[]; .msg=="preview.preflight_failed" and .reason==$reason and .level=="WARNING")' "$work/probe.log" >/dev/null; then
            printf '%s: expected diagnostic %s\n' "$name" "$reason" >&2; exit 1
        fi
        if grep -Fq '/app/backend/data' "$work/probe.log"; then exit 1; fi
        "${p[@]}" rm oracle >/dev/null
        fingerprint "$dir" > "$work/after"; cmp "$work/before" "$work/after"
        printf '%s: %s; files unchanged\n' "$name" "${reason:-ready}"
    done
elif [[ $1 == helm-admission ]]; then
    "${run[@]}" --rm "$image" python /oracle.py > "$work/helm-admission.json"
    (cd backend && RT_HELM_ADMISSION="$work/helm-admission.json" go test -mod=readonly ./domain/deployplan -run '^TestReleasedHelmConfiguration$' -count=1 -v)
elif [[ $1 == portainer-member ]]; then
    "${run[@]}" --rm "$image" python /oracle.py > "$work/member.json"
    (cd backend && RT_STACK_MEMBER="$work/member.json" go test -mod=readonly ./domain/deployplan -run '^TestReleasedStackMember$' -count=1 -v)
elif [[ $1 == kube-admission ]]; then
    "${run[@]}" --rm "$image" python /oracle.py > "$work/kube-admission.json"
    (cd backend && RT_KUBE_ADMISSION="$work/kube-admission.json" go test -mod=readonly ./domain/deployplan -run '^TestReleasedKubeAdmission$' -count=1 -v)
elif [[ $1 == kube-version-evidence ]]; then
    "${run[@]}" --rm "$image" python /oracle.py > "$work/kube-version-evidence.json"
    (cd backend && RT_KUBE_VERSION_EVIDENCE="$work/kube-version-evidence.json" go test -mod=readonly ./domain/deployplan -run '^TestReleasedKubeVersionEvidence$' -count=1 -v)
elif [[ $1 == kube-snapshot ]]; then
    (cd backend && RT_KUBE_SNAPSHOT_EXPORT="$work/fixtures.json" go test -mod=readonly ./internal/adapter/runtimeprobe -run '^TestWorkloadAdmissionSnapshot$' -count=1)
    "${run[@]}" --rm -v "$work/fixtures.json:/fixtures.json:ro" "$image" python /oracle.py
elif [[ $1 == kube-artifacts ]]; then
    "${run[@]}" --rm "$image" python /oracle.py > "$work/kube-artifacts.json"
    (cd backend && RT_KUBE_ARTIFACTS="$work/kube-artifacts.json" go test -mod=readonly ./internal/adapter/runtimeprobe -run '^TestReleasedKubeArtifacts$' -count=1 -v)
else
    "${run[@]}" --rm "$image" python /oracle.py
fi
