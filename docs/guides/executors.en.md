---
title: Executors and update policies
---

# Executors and update policies

Executors bind a source's release channel to a running service. First verify [version filtering](trackers.md#verify), [runtime connectivity](runtime-connections.md#verify), and the target's [support status](../reference/support.md#runtimes).

## Create and bind {#bindings}

1. Create an executor, select a runtime connection, and discover targets.
2. Bind the target to a specific tracker source and release channel; for multi-service targets review each binding and do not point different services at the same image source.
3. Start in manual mode and review the target image or chart version before saving.

![Selecting version sources and release channels for executor services](../images/executors-binding.png)

## SSH Compose targets {#ssh-compose}

After selecting an [SSH host connection](runtime-connections.md#ssh), Compose projects on the remote host can be discovered automatically. If discovery is unreliable, enter the working directory, Compose files (in load order), environment files and profiles manually. **Analyze** parses the project read-only so you can confirm the Compose tool, services and where each version comes from.

| Write strategy | Behavior |
| --- | --- |
| Edit original files / environment | Update the image reference in place in the Compose or environment file |
| Separate image override file | Create and maintain a ReleaseTracker-owned override file without touching the originals; use it when variables come from the process environment |

Only the images of selected services change; complex image expressions, shared variables or build-only services are refused. A project can be owned by one executor only. Project files are snapshotted before updating. If a disconnect leaves the result uncertain, the project stays locked: confirm the remote command has stopped, then choose **Restore configuration files** or **Verify and unlock** in the executor. Restoring files does not roll back running containers.

## Triggers {#policies}

| Mode | Execution behavior |
| --- | --- |
| Manual | Triggered explicitly in the UI |
| Immediate | Runs automatically when a new target version is detected |
| Maintenance window | Runs automatically only on allowed days and times, interpreted in the system time zone |

The window constrains only the first remote write of an automatic deployment; multi-step updates and readiness observation already in progress may finish after it closes. Runs are skipped when no matching target version exists, the configuration is disabled, or the target is already current.

## Image selection {#images}

| Policy | Use when |
| --- | --- |
| Replace current image tag | Keep the current registry/repository and use the source's version tag |
| Use tracker image and tag | Use the image repository configured in the OCI source |
| Digest reference | Pin a specific build when the source supplies a usable digest |
| Tag reference | Reference a version label; upstream can republish the same tag |

Tag mode keeps `image:tag`; queueing and unchanged tags never append a digest. An update is skipped only when immutable image evidence proves the artifact is unchanged. A republished tag with a new digest is pulled and rebuilt while retaining the tag reference. Digest mode pins the running reference to a specific build. Switching between Tag and Digest applies the new reference form even when the artifact digest matches.

Helm releases do not use these fields; they select chart versions. A matching Git tag does not guarantee an image tag exists; check the repository and build publication rules.

## Automatic version limits {#version-policy}

Choose no limit (default), minor-and-patch only, or patch only. Range checks share target-selection parsing and retain comparable legacy formats; prereleases still need review. Out-of-range changes go to [deployment plan approval](#approval) without spending retries. **Every policy and manual trigger requires explicit approval for downgrades or unknown direction.** No limit allows major upgrades, not unattended downgrades. Containers use running image tags; Helm uses chart versions, not appVersion; groups compare bound services only. Missing reliable running versions always require approval. Manual initiation bypasses upgrade-range limits, not direction checks. A changed digest under one tag is an artifact change, not necessarily an upgrade.

After selection rules change, old tasks retain their original targets but cannot reuse old approval to execute. Review the new target and create a new task; an approved target is never silently replaced.

## Deployment plan approval {#approval}

Before deploying, ReleaseTracker reads the target state and builds a deployment plan. The task stops at **Deployment plan approval required** and sends a "Deployment approval required" notification when:

- the target is onboarded for the first time, or lacks ReleaseTracker ownership markers;
- the running configuration differs from the last managed baseline (configuration drift);
- an automatic update is outside the [version limit](#version-policy), or any update is a downgrade, has unknown direction or carries other review requirements;
- historical approval or baseline evidence is missing, or a legacy identity needs review.

A managed target with no configuration drift can run a forward manual update under the same safety checks as an automatic update, without an extra review solely because it was triggered manually. Manual updates bypass upgrade-range limits; risk, downgrade, unknown direction, unmanaged targets, drift and legacy-evidence requirements still require review. Existing parked plans retain their historical reason. Refresh reevaluates current evidence; changed rules do not authorize reusing an old approval.

Deployment results, readiness and managed baselines are recorded separately. Missing runtime evidence is retried with backoff by an independent worker. Missing historical approval proof or conflicting configuration/ownership produces **Baseline needs review**, without changing deployment success to failure or blocking unrelated instances solely for baseline review. The next actual update still requires configuration review. Automatic reconciliation accepts only evidence proven to match the original target and approved configuration.

Task details link to blocking tasks and provide **Recheck baseline**. When evidence retries are exhausted, they retain the last specific cause and the stage (target validation, runtime inspection or baseline verification), without exposing raw exceptions. Causes distinguish unavailable or mismatched Chart versions, missing Chart receipts, mismatched Chart digests, unverified artifacts, and inspection timeouts or failures. This is a read-only operation: it neither redeploys nor approves configuration, and cannot reconstruct missing historical approval. Baseline checks stop when a newer deployment supersedes them. After a successful deployment applies the same configuration and target, older parked tasks can be marked **Superseded** with reason **Target applied** and a link to the task that fulfilled them; they do not repeat the update. Interrupted writes and unknown runtime outcomes retain their safety gates until reconciled.

Helm downloads the Chart archive first and, when the target includes a SHA256 digest, verifies it before upgrading from that exact file. The same version with a different digest is not skipped. The receipt is bound to the Helm release revision, so external upgrades invalidate the old artifact proof. Repositories without digests retain version-based selection without an approval-time content guarantee. OCI manifest digests cannot verify Chart archive bytes.

Helm admission and the write guard bind user values and declared manifests from one revision. Post-upgrade checks verify the target Chart and exact user values while allowing expected template/default changes. Declarations participate in subsequent drift checks; this is not a complete audit of live workloads. Public deployment/recovery diffs and snapshot details mask the documents completely, including potentially secret mapping keys. Older approvals without the expanded proof require configuration review rather than silently accepting current settings.

The Helm executor needs to list Deployments, StatefulSets and DaemonSets in the target namespace and to get and `patch` the workloads managed by the release. After an upgrade, it checks the revision record UID and workload ownership, then writes management annotations only on the workloads, not their Pod templates. If marking fails, check the live revision and workloads before retrying. Native Helm readiness checks the target revision, Chart version and `deployed` status, not application endpoint availability.

Mutation gates narrow to an engine or cluster only with verified runtime identity. SDK, Portainer and SSH routes to one Docker engine share a domain; Helm and workload executors in one Kubernetes cluster still conflict. Missing proof, native Podman and legacy domains retain conservative gates.

Helm 3 `status -o json` carries no chart block. A shared reader obtains the chart version and revision from `helm get metadata`, using `helm list --all` only when metadata is absent. It checks release coordinates, status and revision; concurrent upgrades cannot combine conflicting evidence, and permission or command errors are not silently ignored. Missing live versions never fall back to a saved version or create an unreliable recovery snapshot. List parsing preserves complete SemVer prerelease and build suffixes and leaves ambiguous names unknown. Discovery prefers live metadata to workload labels.

Legacy Helm identities containing Chart version or digest receipts can enter **identity review** only when approved write history, configured coordinates, runtime and live deployment markers agree. Refresh only stages a plan. Human approval converts the identity while preserving the old baseline until a new deployment is verified. Missing evidence or a real target change stays blocked.

Helm `app_version` is Chart runtime metadata and does not identify the target. If an upgrade fails after a legacy identity review, first confirm that remote work has stopped and verify its state. Review can resume only with the original approval chain, unchanged baseline, fixed coordinates and verified management markers. Renewed approval neither marks the old task successful nor clears its baseline; newer writes or baseline changes invalidate it.

In the task details, review the target, runtime identity, configuration fingerprint, recovery scope and configuration diff (sensitive values hidden), then click **Approve and continue**. Approvals expire and are bound to the current evidence; if the configuration changes before execution, **Refresh plan** and approve again. A plan whose diff is not fully displayed cannot be approved.

If the target is owned by another instance or executor, its markers conflict, or the marker version is unsupported, the deployment is **blocked**; approval cannot override it and ownership must be resolved first.

If the previous executor was deleted and local history proves an approved write matching the runtime, target and stale markers, the target can be reviewed again as a first onboarding. Markers are replaced only after approval and execution, never automatically. Without verifiable history the target stays blocked.

## Verify one update {#verify}

Before running, check the target version, image policy and service bindings. Afterwards inspect status, target versions and per-service diagnostics in execution history and the **Task queue**, then check application availability.

- Tune task queue concurrency and polling in [global settings](../reference/settings.md#global): deployment and recovery share one limit, a reduction only limits new claims and never interrupts running work, and a saved poll interval applies immediately.
- Enable Immediate or Maintenance Window only after a successful manual run.
- If a task shows that its execution state needs confirmation, verify the actual runtime state before unblocking it.
- A write timeout does not mean nothing changed; see [Update timeout](../reference/troubleshooting.md#update-timeout). For validation and recovery see [Health checks and rollback](health-and-rollback.md).
