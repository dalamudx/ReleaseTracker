---
title: Credentials and deployment environments
---

# Credentials and deployment environments

Credentials hold authentication material; deployment environments hold platform addresses and reference credentials. Public version tracking needs neither. Running updates requires a working deployment environment.

## Source credentials {#credentials}

Create the matching type under **Credentials** and reference it from a source or deployment environment. Secrets are encrypted in the database; backups must include both the [database and system keys](../operations/backup-and-upgrade.md#backup).

| Use | Credential material |
| --- | --- |
| GitHub / GitLab / Gitea / Forgejo / Gitee / GitCode / CNB | Access token with repository read permission |
| Helm chart repository | Basic Auth username and password |
| Private OCI registry | Username and password / PAT |
| Docker / Podman | TLS CA, client certificate and private key when required |
| Kubernetes | kubeconfig outside the cluster or a ServiceAccount inside it |
| Portainer | API key |
| Host SSH | Private key (optionally with passphrase) or password |

GitLab, Gitea, Forgejo, Docker Registry and Helm credentials can be bound to an address. Include non-default ports and deployment prefixes. Existing unbound credentials keep working. Adding an address must match all existing source references. Changing a bound address requires a new token or password and must not conflict with existing sources.

GitHub.com credentials also work with `ghcr.io`. GitLab.com uses `registry.gitlab.com`. To reuse a self-hosted GitLab token for images, specify the actual registry address in the credential; it is not inferred from the Git host. Create a separate GitHub Enterprise Server credential with the same HTTPS origin as the source. It cannot be shared with GitHub.com or another enterprise instance.

Credentialed Git, Helm and custom changelog requests require HTTPS and reject cross-origin credential forwarding or HTTP downgrade. OCI redirects are controlled separately in [System settings](../reference/settings.md#global).

## Docker / Podman {#containers}

- Use `unix:///var/run/docker.sock` for a local connection, not the bare path; for Podman use its actual Socket path with the `unix://` prefix.
- When ReleaseTracker runs in a container, mount the Socket into it, for example append `- /var/run/docker.sock:/var/run/docker.sock` to the Compose `volumes`.
- For remote access use `tcp://host:2376` with TLS verification; normally leave the API version blank.
- **Podman mode requires the native `/libpod/` API.** For a Docker-API-only Socket Proxy select **Docker**; use a native Podman service/socket for Pods and native Podman update/recovery.
- Direct IP connections require TLS. The server certificate must chain to a trusted CA and list the address in an IP SAN. For a DNS-only certificate, use the matching hostname or reissue the certificate with the IP SAN.
- Paste PEM contents into the credential fields. Mutual TLS requires both the client certificate and its private key.

::: warning Runtime access is privileged
Docker Socket access is usually equivalent to host administration, and a read-only bind mount does not make the API read-only. Never expose an unauthenticated plaintext Docker TCP endpoint.
:::

## Kubernetes / Helm {#kubernetes}

Workloads and Helm releases share a Kubernetes connection. Restrict namespaces and grant only the permissions needed for discovery and updates.

- Inside the cluster, enable **In-Cluster** to use the Pod's ServiceAccount and mounted CA.
- Outside the cluster, select a kubeconfig credential and check the context. Embed the token or client certificate and key. External authentication plugins, token files, client certificate paths and skipping TLS verification are unsupported.

See [Image selection](executors.md#images) for workload pull policies when a tag is republished.

## Portainer {#portainer}

Enter the instance URL (prefer HTTPS), select a Portainer credential, then discover the endpoint and standalone stack. Check the [service bindings](executors.md#bindings). Individual containers cannot be selected directly.

For Podman behind Portainer, endpoint identity binds to the route, host, storage directory, and rootless state rather than the changing Docker-compatible ID; allow reading the Endpoint, `/docker/info`, and `/docker/version`. Missing or changed fields block operations, full ownership/replica/immutable-image evidence is still required, and old random-ID Podman snapshots must be recaptured.

## SSH hosts {#ssh}

Use SSH to update Compose-managed projects on a remote host without exposing the Docker API.

1. Save an SSH key or password under **Credentials**. Go to **Deployment Environments → Add Deployment Environment**, choose **SSH**, enter the host, port and username, and select the saved credential.
2. Click **Fetch host key**, compare it with the host's real fingerprint, **Confirm fingerprint**, then **Test connection**. A later key change is rejected.
3. If the host is not directly reachable, choose another SSH connection with **Allow as proxy** enabled as a jump host (single hop).

The remote host needs `docker compose`, `docker-compose`, `podman compose` or `podman-compose`, and the SSH user must be able to read and write project files and run Compose. See [Remote Compose targets (via SSH)](executors.md#ssh-compose) for project discovery and write strategies.

## Verify the connection {#verify}

Select the deployment environment while creating an executor and run target discovery. Confirm the target name, namespace or endpoint before binding a source. For failures, follow [connection troubleshooting](../reference/troubleshooting.md#connections). Never disable TLS verification to bypass certificate problems.

## Public registry read-only probe {#registry-probe}

To investigate slow image version fetching, run from `backend/` in a source checkout:

```bash
go run ./cmd/probe-registry-manifest \
  --registry registry.example.com --image team/app
```

The probe reads public registries anonymously. It never fetches Config blobs, reads the database or stored credentials, or deploys. JSON output lists request counts and timings by stage. Defaults are 10 versions, 10 seconds per request and 240 seconds overall. A tag-list timeout occurs before manifest requests begin.
