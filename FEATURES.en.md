# Feature Screenshots

[Back to README](README.en.md) · [Task queue](#task-queue) · [简体中文](FEATURES.md)

## Login and Account Settings

![Login](docs/images/sign-in-en.png)
![Change your avatar and email in User Settings](docs/images/account-settings-en.png)

## Dashboard

![Dashboard](docs/images/dashboard-overview-en.png)

“New in 24 hours” counts versions first recorded in the last 24 hours and links to the matching history. The 7- or 30-day trend uses upstream publication dates in the instance time zone and excludes versions without a known publication time. Select an item under “Needs attention” to open the filtered list, or select a recent deployment or recovery to view the task.

## Trackers

![Trackers](docs/images/tracker-list-en.png)
![Release Notes](docs/images/release-notes-en.png)

Define release sources. Supports GitHub, GitLab, Gitea, Forgejo, Gitee, GitCode, CNB, Helm charts, and OCI registries; release channel rules separate Stable, Pre-Release, Beta, and Canary streams.

### Add or Edit a Tracker

![Tracker identity and fetch preferences](docs/images/tracker-configuration-en.png)
![Container and GitHub release channels](docs/images/release-channels-en.png)
![Custom changelog source and extraction rules](docs/images/custom-changelog-en.png)

## Executors

![Executors](docs/images/executor-list-en.png)
![Deployment snapshots and recovery actions](docs/images/snapshot-history-en.png)

Bind an OCI image or Helm chart channel to a service. Update manually, automatically on release, or during a maintenance window. Snapshot and recovery options depend on the target.

### Add or Edit an Executor

![Select a deployment target](docs/images/executor-target-en.png)
![Bind services to release channels](docs/images/executor-bindings-en.png)
![Choose an update policy](docs/images/update-policy-en.png)
![Review executor settings before saving](docs/images/executor-review-en.png)

## Task Queue

![Deployment plan and image changes](docs/images/deployment-approval-en.png)

Expand a pending task to review the target, recovery scope and configuration diff. **Run now** prioritizes an eligible queued deployment and skips its maintenance window once. Required approvals and deployment checks still apply.

The **Unresolved failures** count includes only enabled executors. A successful subsequent deployment or recovery, or a successful readiness recheck of the original deployment, clears the alert. Queuing, retries, pending approvals and clearing finished tasks do not. An administrator can expand a failed task and select **Mark as resolved** with an optional note. This preserves the failure and neither redeploys nor releases execution locks. Disabling an executor hides its alert until it is enabled again, unless the failure has been resolved.

![Mark a failure as resolved with an optional note](docs/images/resolve-failure-en.png)

## Deployment Environments

![Deployment Environments](docs/images/deployment-environments-en.png)

Connect Docker, Podman, Portainer, Kubernetes environments and SSH hosts. Connection secrets are managed and encrypted through the credentials module.

## Release History

![Release History](docs/images/release-history-en.png)

Browse past releases by tracker, channel and release type. Executors use the current channel selection, not a version picked from history.

## Credentials

![Credentials](docs/images/credential-list-en.png)

Central store for Git tokens, container registry credentials, and deployment environment secrets. Sensitive fields are encrypted before persistence.

## Notifications

![Notifications](docs/images/notification-channels-en.png)

Generic Webhook, WeCom, Feishu, DingTalk, Discord, Slack and Telegram notifications with per-event subscriptions and custom message templates; repository webhooks trigger immediate refreshes on releases or successful builds.

## System Settings

![System Settings](docs/images/system-settings-en.png)
![Session and encryption key rotation](docs/images/security-keys-en.png)
![OIDC provider and administrator binding](docs/images/oidc-provider-en.png)

Time zone, log level, history and snapshot retention, backup policy, BASE URL, key rotation and OIDC are all configurable from the Web UI; the backup page supports online backup and restore.
