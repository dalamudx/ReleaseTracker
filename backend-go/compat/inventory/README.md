# 1.1.19 compatibility inventory

From the root, with the frontend's locked `typescript` installed: `set -o pipefail; bash backend-go/compat/run-oracle.sh inventory | node backend-go/compat/inventory/frontend.cjs /dev/stdin | diff - backend-go/compat/inventory/release.json`.

`release.json` enumerates assembled routes including mounts, protocol docs, hidden health checks and the SPA fallback. Each HTTP entry has a method, path, handler and delivery milestone. Dependencies and OpenAPI input/status metadata are indexing aids, not an access-control guarantee or a complete response contract. Frontend callers are pinned git source + line; `RETRY` reuses the original request and auth config rather than inventing an extra path. Background startup services, image dispatch commands (excluding intentional arbitrary command passthrough), and argparse CLI commands are listed separately. All entries mean **baseline identified, Go behavior not yet signed off**. M1 current-version reads are reused by M2; M3 connection management is shared with the native adapters completed in M4.

| Integration / job | Milestone | Evidence required at the implementing task |
|---|---|---|
| GitHub, GitLab, Gitea, Helm chart repositories | M2 | Realistic auth, pagination, failures and exact selected version |
| OCI registries (Docker Hub, GHCR, Quay, Harbor and generic) | M2 | Immutable digest, trustworthy date type, no Config blob requests |
| Manual / scheduled / repository webhook fetch | M2 | Dedupe, retry, clock, fail-closed selection |
| Kubernetes Workload, Helm release, Portainer Stack, SSH Compose | M3 | Ownership, plan approval, remote mutation count, convergence and restore |
| Native Docker, Podman container and pod, supported Compose targets | M4 | Runtime-specific config and recovery; do not infer Podman parity from Docker |
| Browser local auth, OIDC provider and callback | M1 read / M4 writes | Legacy identity read, CSRF, cookie headers, renewal, revocation and old sessions |
| Webhook, Telegram, Discord, Slack, DingTalk, Feishu, WeCom | M4 | Public payload, allowed redirects, retry and outbox semantics |
| Scheduled backup, rotation, restore maintenance, history retention | M4 | Consistent DB/key archive, exclusion of stale authority, protected history |
| Inbound auth/policy, outbound HTTPS, metrics scrapers | M4 | Access control, proxy boundaries, metrics token and cardinality |

No endpoint, worker or adapter was enabled in Go by generating this inventory.
