---
title: Trackers and version rules
---

# Trackers and version rules

Trackers discover and filter versions; they do not modify services. Runtime updates require an [executor](executors.md).

## Add version sources {#sources}

Under **Trackers → Add**, choose an immutable tracker name and add one or more sources. The UI's “tracking channel” means a version source, not the release channel described below.

| Source | Required information | Notes |
| --- | --- | --- |
| GitHub | `owner/repo` | Start with REST-first without credentials; GraphQL-first requires a PAT |
| GitLab | Project ID or `group/project` | Set the instance URL for self-hosted GitLab |
| Gitea | `owner/repo`, instance URL | Private repositories require a token |
| Helm chart | Chart name, repository URL | Private repositories can use Basic Auth |
| OCI image | Image name, registry address | Private registries require matching credentials |

A tracker can combine GitHub releases, OCI images and Helm charts. The detail page groups matching versions across sources. Each source applies its own filters. Bind container executors and individual group services to an image source and channel, and Helm executors to a chart source. Git releases cannot serve as deployment targets. See [Credentials and runtimes](runtime-connections.md#credentials) for authentication and HTTPS requirements.

## Filter release channels {#channels}

Each source supports `stable`, `prerelease`, `beta` and `canary` channels. The channel name alone does not filter upstream releases.

| Setting | Rule |
| --- | --- |
| Release type | GitHub / GitLab / Gitea can filter Release or Pre-Release |
| Include pattern | Keep matching version tags; blank means unrestricted |
| Exclude pattern | Remove matches after inclusion; exclusion takes precedence |

For example, `^v?1\.2\.\d+$` selects three-part versions on the `1.2.x` line. Run a manual check and verify the tags before binding this channel to an executor.

## Fetching and latest detection {#fetching}

| Setting | Selection guidance |
| --- | --- |
| Check interval | Default 360 minutes; shorter intervals increase upstream requests |
| Fetch depth | Default 10 entries; increase for frequently updated projects |
| Request timeout | Default 15 seconds; applies to source fetching, not runtime updates |
| Version selection | Highest comparable version; Helm compares chart version, not appVersion |
| Release fallback | Can fetch raw Git tags when upstream returns no releases |

If any source in a check fails, ReleaseTracker saves observations without publishing new deployment targets. The next successful check updates only the sources it covers.

### General tag ordering

- Standard versions follow version order. Integers sort numerically but do not compete with dotted versions. Tags with a common pattern, such as `build-99` and `build-100`, sort by their numbers.
- Pin floating tags such as `latest` or `nightly` with an exact include pattern such as `^nightly$`. Hexadecimal image tags of 7–64 characters containing a letter, such as `361952a`, may be commit hashes. They need an exact pin or explicit numeric fields to enter selection.
- Incomparable tags can remain in history. Dates never rank versions. Changes that cannot be classified under the deployment policy still require review.

For complex tags, capture `version` (an integer or dotted numbers) and optionally `revision` (an integer) in the include pattern. Both `(?<version>...)` and `(?P<version>...)` work. This example compares build numbers first, then revisions, ignoring the hash.

```regex
^(?<version>\d+)\.v[\w_]+-(?<revision>\d+)$
```

Use **Ordering rules and preview** on an image source to compare sample tags without saving or fetching. The detail page flags channels whose patterns exclude every available tag.

### Image tags and digests

A tag follows the digest confirmed by the latest valid check. A change from A to B and back to A counts as two target changes. If the highest candidate lacks a confirmed digest or equivalent versions in a channel identify different artifacts, the channel shows a pending or conflict state. It never deploys a lower version as a fallback.

### Image dates

The detail page prefers push time, then registration time, then registry modification time. If all three are missing, it shows **Unknown**. Hover or focus for the full timestamp and its meaning. ReleaseTracker skips image Config blobs, build times and OCI labels. Discovery time never fills a missing date.

| Registry | Date source |
| --- | --- |
| Docker Hub | Public tag API `tag_last_pushed` records the push. No registry credentials are sent. |
| GHCR | GitHub Packages `created_at` records package version registration. |
| Quay / self-hosted Quay | `start_ts` records tag registration and `last_modified` records modification. |
| Harbor | Artifact `push_time` records the push. |
| JFrog / other OCI registries | `Last-Modified` on the manifest HEAD/GET response supplying the digest records registry modification at no extra request cost. |

Provider dates must match the tag and top-level manifest digest. Each scan allows up to 10 extra requests within 5 seconds. Lookup failures leave tags and digests available, and the manifest modification date can still appear. Known dates persist only for the same digest.

Date lookups reuse the source's pull credential and reject cross-origin redirects. GHCR sends only recognizable GitHub tokens (requiring `read:packages`) to `api.github.com`, never exchanged OCI bearer tokens. Self-hosted Quay and Harbor use same-origin `/v2/auth` and `/service/token` challenges respectively. Their credentials stay on the registry origin.

### History retention

Each source retains history per release channel. With a limit of 20, shared records count toward each channel’s 20 and cleanup keeps the union. History follows custom ordering rules. Records needed by current targets and unfinished deployments or restores have separate protection. Pagination and pruning leave current tag mappings and channel selections intact.

## Custom changelog {#changelog}

Keep Release Notes when upstream already supplies them. Use a custom changelog only when notes live in a repository file; the tracker must include a GitHub, GitLab, or Gitea source.

| File layout | Path template | Extraction mode |
| --- | --- | --- |
| One file, multiple versions | `CHANGELOG.md` | Matched version section |
| One file per version | `docs/releases/{version}.md` | Entire file |
| Kubernetes-style | `CHANGELOG/CHANGELOG-{major}.{minor}.md` | From subheading in matched section |

Paths support `{tag}`, `{version}`, `{major}`, `{minor}`, and `{patch}`. Read from the default branch, release tag, or a specified branch / tag / commit. Leave the heading template blank for automatic matching; specify it if matching fails. Subheading extraction needs a prefix such as `Changelog since`.

![Custom changelog source, path, and extraction settings](../images/trackers-changelog.png)

## Repository webhooks {#repository-webhooks}

Repository webhooks schedule a refresh under the existing tracker rules. Payloads never create releases or deploy directly. Subsequent updates follow executor policies.

1. Under **Webhooks → Repository Webhooks**, select a Git source and protocol (GitHub, GitLab, Gitea or Forgejo).
2. Set a verification secret of 16–512 characters. GitHub, Gitea and Forgejo use HMAC-SHA256 signatures over the request body. For GitLab, use its generated signing token (`whsec_`). Reserve secret tokens for legacy instances.
3. **Release published** refreshes only the Git source. **Actions run succeeded** (including a successful GitLab pipeline) can also refresh OCI images and Helm charts selected under **Linked artifact sources** on the same tracker.
4. Branch and workflow filters apply only to workflow events. Separate patterns with commas. Events missing a field required by a filter do not match.
5. Enter the endpoint (`{BASE URL}/api/webhooks/repository/{id}`) and secret in the Git platform. Make sure it can reach the endpoint, enable the webhook and check the delivery log for a match.

Requests that fail verification are rejected. Duplicate deliveries appear in the log without scheduling another refresh.

## Verify the result {#verify}

After a manual check, inspect the version tag, source, channel, and release notes. Disabling a tracker stops scheduled checks without deleting configuration. Use [missing or unexpected versions](../reference/troubleshooting.md#versions) to troubleshoot. Fix the rules before enabling automatic execution.
