---
title: Executors and update policies
---

# Executors and update policies

Executors bind a source's release channel to a running service. First verify [version filtering](trackers.md#verify), [runtime connectivity](runtime-connections.md#verify), and the target's [support status](../reference/support.md#runtimes).

## Create and bind {#bindings}

1. Create an executor, select a runtime connection, and discover targets.
2. Choose an enabled source and release channel. Bind containers and grouped services to OCI image sources and Helm releases to Helm chart sources. Git releases cannot be bound directly.
3. Start in manual mode and review the target image or chart version before saving.

![Selecting version sources and release channels for executor services](../images/executors-binding.png)

Check each service binding in a group. Services with valid targets can update independently. Other services do not reuse stale versions.

**Portainer** updates standalone stacks through its API. Editing the stack file requires all services. Updating one service in a multi-service Docker stack requires Tag mode, an unchanged image reference and a verifiable digest. Only that service's replicas are replaced by digest. The stack file and other services stay untouched. Failed checks stop the update without redeploying the stack.

## Remote Compose targets (via SSH) {#ssh-compose}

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
| Maintenance window | Uses the selected time zone and checks the new day's weekday after midnight |

The window constrains only the first remote write of an automatic deployment; multi-step updates and readiness observation already in progress may finish after it closes. Runs are skipped when no matching target version exists, the configuration is disabled, or the target is already current.

## Image selection {#images}

| Policy | Use when |
| --- | --- |
| Replace current image tag | Keep the current registry/repository and use the source's version tag |
| Use tracker image and tag | Use the image repository configured in the OCI source |
| Digest reference | Pin a specific build when the source supplies a usable digest |
| Tag reference | Reference a version label; upstream can republish the same tag |

Tag mode selects the target by `image:tag`. A tag can point to different builds. An update is skipped only when both the running artifact and reference match. Switching between Tag and Digest applies the new reference even if the digest matches.

**Kubernetes workloads** set the affected container's `imagePullPolicy` to `Always` when a new digest is confirmed for the same tag. An explicit `Never` blocks this by default. Enable **Allow changing Never to Always** under **Binding** for that executor. Approval and pre-write checks still apply. Turning the switch off leaves the template unchanged. This setting does not apply to Helm.

## Automatic version limits {#version-policy}

Automatic updates allow all versions (default), minor and patch releases, or patches only. Changes outside the range require [plan approval](#approval) without spending retries. Manual upgrades bypass the range limit. **Downgrades and changes of unknown direction always require approval**, including prereleases that cannot be compared reliably.

Containers use image tags, groups compare only the services being updated, and Helm uses chart versions. A new digest under the same tag indicates a different build. A changed target requires a new plan and cannot reuse the previous approval.

## Deployment plan approval {#approval}

**Deployment plan requires approval** appears for first-time management, missing markers or approval records, configuration drift or [version limits](#version-policy). Subscribed channels receive a notification. A manual trigger alone does not require extra approval.

1. In task details, check the target, runtime identity, configuration fingerprint, recovery scope and configuration diff. Sensitive values are hidden. A truncated diff prevents approval.
2. Select **Approve and continue**. If approval expires or the configuration changes before execution, select **Refresh plan** and review it again. Refreshing neither approves nor modifies the target.

**Ownership conflicts** block deployment. Approval cannot override another instance or executor's ownership, conflicting markers or an unsupported marker version. If the former executor was deleted, local approved write history must match the runtime, target and remaining markers before a new onboarding review. Markers change only after approval and execution.

**Baseline verification** is recorded separately from deployment and readiness. Temporary read failures are retried in the background. Exhausted retries, missing approval records, or conflicting configuration or ownership trigger **Baseline needs review**. A successful deployment stays successful. Only configuration matching the original target and approved scope can become the baseline.

Check the blocking task and verification failure in task details. Once resolved, select **Recheck baseline**. This read-only check cannot redeploy, approve configuration or reconstruct missing approval records. A newer deployment supersedes earlier checks.

Interrupted writes and unknown outcomes block conflicting deployments and recoveries. Different connections can reach the same engine or cluster. Verify the live state before unblocking tasks.

### Helm releases

- Upgrade an existing release through a Kubernetes connection. Grant access to Helm revision records and permission to list Deployments, StatefulSets and DaemonSets in the namespace and to get and `patch` the release's workloads. Ownership annotations go on workload metadata only. If marking fails, check the live revision and workloads before retrying.
- Use the live chart version and revision. `appVersion` is for display only. A saved version cannot replace missing live metadata or establish a recovery snapshot.
- ReleaseTracker locates the archive through `index.yaml`, verifies the chart name, version and available SHA-256 digests, then runs `helm upgrade --reuse-values` with that file. A changed digest still matters for the same version. Without a repository digest, the package may have changed since approval. An OCI manifest digest cannot verify the archive.
- Before writing, ReleaseTracker checks user values and the manifest from the same revision. After upgrading, it checks the new revision, chart version and user values. Templates and defaults may change. Manifest checks do not cover all live workload settings. Diffs and snapshot details hide both documents. An external upgrade invalidates the previous revision's digest evidence.
- For a Helm identity review, check the original approval, target, runtime and ownership markers. Approval converts the identity. The baseline still needs verification. After a failed upgrade, confirm remote work has stopped and verify the live state. Review can resume only while the original approval and baseline remain valid. The failed task's result stays unchanged.

## Verify one update {#verify}

Before running, check the target version, image policy and service bindings. Afterwards inspect status, target versions and per-service diagnostics in execution history and the **Task queue**, then check application availability.

- In the **Task queue**, expand an unstarted deployment that is queued or waiting for a maintenance window. Select **Run now** and confirm to prioritize that task and skip the window once. The target and executor settings stay unchanged. Approvals, concurrency limits and resource locks still apply. If the target has changed, refresh and review the new task.
- Tune task queue concurrency and polling in [global settings](../reference/settings.md#global): deployment and recovery share one limit, a reduction only limits new claims and never interrupts running work, and a saved poll interval applies immediately.
- Enable Immediate or Maintenance Window only after a successful manual run.
- If a task shows that its execution state needs confirmation, verify the actual runtime state before unblocking it.
- A write timeout does not mean nothing changed; see [Update timeout](../reference/troubleshooting.md#update-timeout). For validation and recovery see [Health checks and rollback](health-and-rollback.md).
