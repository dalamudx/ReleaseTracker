---
title: Executors and update policies
---

# Executors and update policies

Executors bind a source's release channel to a running service. First verify [version filtering](trackers.md#verify), [deployment environment access](deployment-environments.md#verify), and the target's [support status](../reference/support.md#runtimes).

The executor uses the selected deployment environment’s type. When creating or editing an executor via the API, set `deployment_environment_type` to the type of the environment identified by `deployment_environment_id`. Upgrades preserve existing bindings.

## Create and bind {#bindings}

1. Create an executor, pick a deployment environment, and discover targets.
2. Bind enabled sources and channels: containers and Compose groups use OCI image sources, Helm releases use Helm chart sources, and Git releases cannot be bound directly.
3. Start in manual mode and verify the target version before enabling automatic updates.

![Select version sources and channels for executor services](../images/executor-bindings-en.png)

- **Compose groups**: Verify each service binding; services with valid targets can update without waiting for invalid ones.
- **Portainer**: Updates standalone stacks through the Portainer API. Editing the stack file requires covering all services; updating a single service in a multi-service Docker stack requires Tag mode with an unchanged tag and verifiable digest (replaces replicas by digest without editing the stack file or unbound services) and stops if state cannot be verified.

## Remote Compose targets (via SSH) {#ssh-compose}

Select an [SSH deployment environment](deployment-environments.md#ssh) to discover remote Compose projects, or enter the working directory, Compose files (in load order), env files, and profiles manually. Click **Analyze** to inspect the project, Compose CLI, and image sources read-only.

| Write strategy | Behavior |
| --- | --- |
| Edit source/env files | Update image references directly in Compose or env files |
| Dedicated override file | Maintain a ReleaseTracker-managed override file without editing originals; use when variables come from process environment |

Only selected services are modified; complex image expressions, shared variables, or build-only services are rejected. Each project can belong to only one executor. Restore bound services from [snapshot history](health-and-rollback.md#preview). If a connection drops with an unknown outcome, the project stays locked until you confirm remote commands stopped and choose **Restore config files** (does not roll back running containers) or **Verify and unlock**.

## Triggers {#policies}

| Mode | When it runs |
| --- | --- |
| Manual | Triggered by an operator in the UI |
| Immediate | Runs automatically when a new target version is found |
| Maintenance window | Runs automatically on selected days and hours in the configured timezone (overnight windows roll to the next day after midnight) |

Maintenance windows constrain only the first remote write of an automatic deployment; started updates and readiness checks can finish past the window. Runs are skipped when no eligible version exists, the executor is disabled, or the target is already current.

## Image selection {#images}

| Policy | When to use |
| --- | --- |
| Replace tag on current image | Keep the existing repository and update only the version tag |
| Use tracker image and tag | Switch to the repository and tag configured on the OCI source |
| Digest reference | Pin to an exact build when the source provides a digest |
| Tag reference | Deploy by tag (the same tag may be republished upstream) |

In Tag mode, updates are skipped only when both the running artifact and reference mode match; switching between Tag and Digest applies even when the digest is unchanged.

**Kubernetes workloads** switch the container's `imagePullPolicy` to `Always` when a same-tag digest change is confirmed. Explicit `Never` policies are blocked by default unless you enable **Allow changing imagePullPolicy from Never to Always** on the executor's **Bindings** page (normal approvals and pre-write checks still apply; turning it off does not revert templates, and it does not apply to Helm).

## Automatic version limits {#version-policy}

Automatic updates can allow all versions (default), minor and patch, or patch only. Out-of-range updates move to [deployment plan approval](#approval) without consuming retries. Manual upgrades bypass range limits, but **downgrades and indeterminate changes (including incomparable prereleases) always require approval**.

Version comparisons use image tags for containers (only updated services for groups) and chart versions for Helm. Same-tag digest changes count as new builds; any target change requires a fresh plan and invalidates prior approval.

## Deployment plan approval {#approval}

Tasks pause for review on first adoption, missing markers or approval records, configuration drift, or [version limits](#version-policy). A manual trigger alone does not require approval.

1. Expand a task marked **Needs review** to check the reason, target, configuration diff, and recovery scope. Open **Plan details** for the runtime identity and plan fingerprint. Sensitive values are hidden. Incomplete diffs cannot be approved.
2. Click **Approve and continue**. If the plan expires or the configuration changes, select **Refresh plan** and review it again. Refreshing does not approve the plan.

Key safeguards:

- **Ownership conflicts**: Targets managed by another instance or executor, or with conflicting markers, are hard-blocked and cannot be approved around. If the old executor was deleted, re-adoption is allowed only when local approval history matches the live target and markers.
- **Baseline verification**: Tracked separately from deployment and readiness. Temporary read failures retry automatically; missing proof or mismatches trigger **Baseline needs review** without changing a successful deployment. Fix the live state and run read-only **Recheck baseline**; newer deployments supersede older checks.
- **Interrupted writes**: Unknown write outcomes block conflicting deployments and recoveries across connections sharing the same engine or cluster until you verify the live state and unblock.

### Helm releases

- **Permissions & markers**: Uses a Kubernetes connection with access to Helm revisions and permission to list, get, and `patch` target Deployments, StatefulSets, and DaemonSets; ownership annotations are written only on workload metadata.
- **Version & archive checks**: Uses live chart version and revision (`appVersion` is display-only). Locates the package via `index.yaml`, verifies name, version, and SHA-256 digest, and runs `helm upgrade --reuse-values`; same-version digest changes still update, and OCI manifest digests cannot substitute for archive digests.
- **Pre/post checks**: Verifies user values and manifest from the same revision before writing, and checks the new revision, chart version, and user values afterwards (both documents are hidden in diffs/snapshots; external upgrades invalidate prior proof).
- **Identity & failure review**: Identity approval converts ownership only while baseline checks still run; after a failed upgrade, confirm remote work stopped and verify live state before rechecking.

## Verify one update {#verify}

Check the target version, image policy, and bindings before running, then inspect execution history, **Task queue** diagnostics, and application health afterwards.

- **Prechecks**: Transient errors retry every 30 seconds. After 120 failures, or immediately for confirmed configuration errors, the task needs attention. Checks do not count as deployment attempts.
- **Executor status**: Last run, target match and health checks are separate. A matching target does not imply a healthy service.
- **Queued Run now**: On a queued or window-waiting deployment, select **Run now** to prioritize it and skip the maintenance window once without changing the target or settings, or bypassing approvals, concurrency limits, and resource locks.
- **Concurrency & polling**: Adjust in [global settings](../reference/settings.md#global); deployments and recoveries share one limit (lowering it only affects new claims), and poll intervals apply immediately.
- **Rollout tip**: Verify one manual run before enabling Immediate or Maintenance window mode.
- **Exceptions**: If a task shows execution state needs confirmation, verify the live runtime before unblocking. Write timeouts do not mean nothing changed — see [Update timeout](../reference/troubleshooting.md#update-timeout) and [Health checks and rollback](health-and-rollback.md).
