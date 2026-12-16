---
title: Troubleshooting
---

# Troubleshooting

Record the time, executor / tracker name, run ID, and error category first. Remove tokens, passwords, Webhook URLs, kubeconfigs, and sensitive snapshot fields before sharing logs.

## Login or password unavailable {#login}

- The setup code is not a login password. If it expires, restart the service. Use the latest code from the [startup log](../getting-started/installation.md#3-first-login).
- For a forgotten or blocked legacy default password, follow [Administrator recovery](../operations/accounts-and-oidc.md#password-recovery) and run `releasetracker reset-admin-password`. Enter the password at the prompts. The reset revokes existing sessions. Never delete user tables or key files.
- If sign-in attempts are limited, wait before trying again. If several clients hit the limit together, check [trusted reverse proxies](../operations/reverse-proxy.md).

## OIDC failure {#oidc}

- For `redirect_uri_mismatch`, check the HTTPS scheme, sub-path and slug in the IdP callback URL.
- If the provider is configured but login fails, verify the administrator binding.
- For binding or callback failures, check HTTPS, cookies, system time and IdP signing settings. Share only the error category. Keep the authorization URL private.

Start a fresh login flow after fixing configuration; do not replay old callbacks. See [Administrator and OIDC](../operations/accounts-and-oidc.md#oidc).

## Home page opens but data or assets fail to load {#proxy}

Check the [reverse proxy configuration](../operations/reverse-proxy.md). Preserve paths at the root or strip the sub-path prefix exactly once. Set **Public Base URL** to the full external address. Reload and verify that the tracker list, styles and images load correctly.

## Missing or unexpected versions {#versions}

Check one source manually. Verify its address, credentials, rate limits and request errors, then check fetch depth, release channels and include/exclude rules. Rules match tags only, never release bodies.

For Git sources, check release and tag fallback. For images, compare tags in **Ordering rules and preview** and verify the digest. Image timestamps do not affect ranking. See [Version rules](../guides/trackers.md#channels).

## New version but no update {#not-running}

1. Verify the executor’s bound source, release channel and target digest. A tag can change digest, and the tracker’s latest version may come from another source.
2. Check executor and runtime status, manual mode, the maintenance window and the deployed version.
3. Check the task queue and execution history for active runs, pending approvals and skip reasons. See [Execution policies](../guides/executors.md#policies).

## Deployment environment or discovery failure {#connections}

| Target | Check first |
| --- | --- |
| Docker / Podman | `unix://` or `tcp://` prefix, Socket mount, process permissions, listening service |
| TLS connection | Verify the certificate chain, expiry and hostname. For Docker / Podman connections by IP, the certificate’s IP SAN must match that address. Keep verification enabled |
| Kubernetes | Context, valid credentials, namespace permissions, ServiceAccount |
| Portainer | API key, Endpoint ID, platform availability, stack type |
| SSH | Host key fingerprint changes, authentication, jump host, remote Compose tool and file permissions |

See [Credentials and deployment environments](../guides/deployment-environments.md) for configuration.

## Health-check failure {#health}

Check that the target supports the selected checks and is reachable from the instance. HTTP probes reject private addresses and redirects. If an HTTPS hostname resolves to a proxy’s fake-IP pool, check [Trusted IP ranges](settings.md#global). Adjust grace periods and probe windows for slow startup. TCP success only proves the port accepts connections.

Checks never roll back automatically; use [Health checks and rollback](../guides/health-and-rollback.md) to decide next steps.

## Update timeout {#update-timeout}

Identify which step timed out: version fetching, a [runtime operation](settings.md#operation-policy) or a health probe.

A timed-out write may already have succeeded. Pause automatic updates. Compare live images, service state and platform events with execution history before retrying.

## Missing or invalid snapshot {#snapshots}

Check the [support matrix](support.md#runtimes), whether a snapshot-producing update ran, and whether retention removed it. `legacy_unverified` does not mean corrupted; `invalid` must not be used for recovery. Review the [rollback preview](../guides/health-and-rollback.md#preview) in snapshot history. Never edit digests to bypass checks.

## Notification not received {#notifications}

Send a test. Check that the notifier is enabled, the channel matches the endpoint, and the event is subscribed. Verify the public address, allowed ports and receiver requirements for rate limits, keywords and signing. Each notification gets up to four delivery attempts including the first, with no replay after final failure. See [Notifications](../guides/notifications.md).

## Repository webhook does not trigger a refresh {#repository-webhooks}

Check the delivery log. For missing entries, verify the public base URL and connectivity from the Git platform. For signature failures, check the secret and authentication mode. For ignored events, check event types and branch or workflow filters. If a refresh finds no new version, check [source rules](#versions).

## Deployment awaits approval or is blocked {#approval}

Check the task details. For first deployment, configuration drift or version limits, [review the plan](../guides/executors.md#approval) before approving. Another owner or conflicting markers block approval until you resolve ownership.

## Startup, write, or migration failure {#startup}

1. Read the actual logged error. Check the mount path, write permissions, disk space, and filesystem restrictions; do not broadly loosen permissions recursively.
2. Ensure only one instance is active and `releases.db` and `system-secrets.json` belong together.
3. If migration fails, stop the service and check the logs. Fix the reported problem, then run `releasetracker migrate` against the same data directory to retry. Do not edit tables manually.
4. For downgrades or inconsistent data, follow [Recovery with matching versions](../operations/backup-and-upgrade.md#restore).

Include the version, deployment method, reproduction steps, and redacted logs in issues, not real databases, key files, or complete snapshots.
