---
title: Trackers and version rules
---

# Trackers and version rules

Trackers discover and filter versions; they do not modify services. Runtime updates require an [executor](executors.md).

## Add version sources {#sources}

Under **Trackers → Add tracker**, choose an immutable tracker name and add one or more version sources. Paste a Git repository URL or a full image reference. For a tagged image, choose an exact match for a specific channel or ignore the tag and keep the existing rules. A digest cannot be pinned as a tracking rule.

Choose a primary source from the enabled sources. Source keys must be unique within a tracker. Edit a key in place to keep version history, fetch records, executor bindings, and the primary and custom changelog selections. Removing and re-adding a source creates a new source without the old history, even if you reuse the key.

| Source | Required information | Notes |
| --- | --- | --- |
| GitHub | `owner/repo` | Start with REST-first without credentials; GraphQL-first requires a PAT |
| GitLab | Project ID or `group/project` | Set the instance URL for self-hosted GitLab |
| Gitea | `owner/repo`, instance URL (default `https://gitea.com`) | Private repositories require a token |
| Forgejo | `owner/repo`, instance URL (default `https://codeberg.org`) | Choose `https://code.forgejo.org` or a self-hosted instance |
| Gitee / GitCode | `owner/repo` | Use a token for the selected service. Creation time is not treated as publication time |
| CNB | `organization/repo`, including nested organizations | For a 401 response, configure a CNB token with repository read access |
| Helm chart | Chart name, repository URL | Private repositories can use Basic Auth |
| OCI image | Image name, registry address | Private registries require matching credentials |

A tracker can combine GitHub releases, OCI images and Helm charts. The detail page groups matching versions across sources. Each source applies its own filters. Bind container executors and individual group services to an image source and channel, and Helm executors to a chart source. Git releases cannot serve as deployment targets. See [Credentials and runtimes](deployment-environments.md#credentials) for authentication and HTTPS requirements.

Type or search for an instance URL, registry or chart repository. Suggestions combine built-in addresses, credential addresses and saved sources. Search by host or credential name. A bare hostname defaults to HTTPS. Registries use `host[:port]`; Helm keeps the full repository path.

- On a new source, choose a credential first to fill in its address. The option shows which instance it will switch to. Alternatively, choose an address to filter credentials. Selecting an address does not enable authentication.
- **Add Credential** uses the current provider and address. Saving selects the new credential without saving the tracker. Changing the project on the same instance keeps the credential; switching instances clears it.
- Paste an HTTPS or SSH URL into the repository or project field to detect its provider and path. Known self-hosted instances use the longest matching base path. For unknown hosts, choose the platform first. GitHub Enterprise Server takes an HTTPS origin such as `https://git.example.org`, without `/api/v3`.

Gitea sources are not migrated automatically. Switching between Gitea and Forgejo for the same instance and repository preserves the source ID, history, channels and existing webhook protocol. Check the repository's webhook settings after switching.

Gitee, GitCode and CNB support scheduled and manual checks, not repository webhooks. A tag push does not confirm a release.

Pasting an `atomgit.com` repository URL selects GitCode. Releases, tags and changelogs are read from `api.gitcode.com`. For private repositories, use a GitCode credential valid for that API.

## Filter release channels {#channels}

Each source supports `stable`, `prerelease`, `beta` and `canary` channels. The channel name alone does not filter upstream releases.

| Setting | Rule |
| --- | --- |
| Release type | Git platforms except GitLab can filter releases by prerelease status. Use tag patterns for GitLab and tag-only sources |
| Include pattern | Keep matching version tags; blank means unrestricted |
| Exclude pattern | Remove matches after inclusion; exclusion takes precedence |

For example, `^v?1\.2\.\d+$` selects three-part versions on the `1.2.x` line. Run a manual check and verify the tags before binding this channel to an executor.

### Reuse and test matching rules

Expand a channel and click **Choose template** next to **Include regex** or **Exclude regex**. Search by name, description or pattern. Click a result or use the arrow keys and Enter; Esc closes the picker. Only that field changes. Undo a replacement or edit the copied expression directly. Choosing an exact match for a pasted image tag also leaves the exclude regex intact.

- **Save as template** stores one regex with optional sample tags. For example, use “Common prerelease markers” to include tags in a preview channel or exclude them in a stable channel. Custom templates are shared within the instance and included in backups. Older templates containing two distinct patterns are split into two. Manage them under **System settings → Regex templates** or from the picker. Editing or deleting a template does not change existing channels.
- **Test regex** checks a single expression in the template editor or both patterns in a channel. Enter tags or add this source’s tags from the tracker’s latest 100 history records. Results show matches, include misses, exclusions and any `version` and `revision` captures. The test uses the same backend engine as fetching without contacting the upstream service.
- **Test source** contacts the upstream service with the draft settings and shows candidates for all enabled channels in one request to ReleaseTracker. It does not consult history, save configuration or releases, or trigger deployments.

## Fetching and latest detection {#fetching}

| Setting | Selection guidance |
| --- | --- |
| Check interval | Default 360 minutes; shorter intervals increase upstream requests |
| Fetch depth | Default 10 entries; increase for frequently updated projects |
| Request timeout | Default 15 seconds; applies to source fetching, not runtime updates |
| Version selection | Highest comparable version; Helm compares chart version, not appVersion |
| Version discovery | Choose releases only, Git tags only, or releases first per source. Releases first reads tags only after a successful release request with no matches across any channel, never after a request failure. Existing sources retain their fallback settings |

If any source in a check fails, ReleaseTracker saves observations without publishing new deployment targets. The next successful check updates only the sources it covers.

### General tag ordering

- Standard versions sort by version order; integers sort numerically (and do not compete with dotted versions); patterned tags like `build-99` and `build-100` sort numerically.
- Pin floating tags like `latest` or `nightly` with an exact include pattern (e.g. `^nightly$`). Hexadecimal tags of 7–64 characters containing a letter (e.g. `361952a`) are skipped as commit hashes unless pinned or parsed explicitly.
- Incomparable tags stay in history; dates never rank versions, and unclassifiable changes still require review.

For complex tags, capture `version` (integer or dotted numbers) and optional `revision` (integer) with `(?<version>...)` or `(?P<version>...)`. Example comparing build then revision while ignoring the hash:

```regex
^(?<version>\d+)\.v[\w_]+-(?<revision>\d+)$
```

Test sample tags in **Ordering rules and preview** without saving or fetching. The detail page flags patterns that exclude every available tag.

### Image tags and digests

Each tag tracks the digest confirmed by the latest valid check; `A → B → A` counts as two target changes. Unconfirmed digests or conflicting artifacts for equivalent versions mark the channel pending or conflicted rather than falling back to a lower version.

### Image dates

The detail page displays **push time → registration time → registry modification time**, or **Unknown** if none exist (hover/focus for full timestamp and source). Config blobs, build timestamps, OCI labels, and discovery time are never used.

| Registry | Date source |
| --- | --- |
| Docker Hub | Public tag API `tag_last_pushed` (push time; no credentials sent) |
| GHCR | GitHub Packages `created_at` (registration time) |
| Quay / self-hosted Quay | `start_ts` (registration) and `last_modified` (modification) |
| Harbor | Artifact `push_time` (push time) |
| JFrog / other OCI registries | `Last-Modified` on the digest manifest response (modification time; no extra request) |

- **Limits**: Provider dates must match the tag and top-level manifest digest; each scan budgets up to 10 extra requests within 5 seconds. Failures never block tag/digest resolution, and known dates persist only for the same digest.
- **Credentials**: Reuses pull credentials and blocks cross-origin redirects. GHCR sends only GitHub tokens (requiring `read:packages`) to `api.github.com`, never OCI bearer tokens; self-hosted Quay and Harbor keep credentials on the same origin.

### History retention

History limits apply per source channel (e.g. 20 each); shared records count per channel and pruning keeps the union. Custom ordering also applies to history. Records referenced by current targets or active deployments/restores are protected, and pruning never alters current selections.

## Custom changelog {#changelog}

Keep Release Notes when upstream already supplies them. Use a custom changelog only when notes live in a repository file. Disabling the selected repository switches to another enabled Git source, or resets to Release Notes if none remain.

| File layout | Path template | Extraction mode |
| --- | --- | --- |
| One file, multiple versions | `CHANGELOG.md` | Matched version section |
| One file per version | `docs/releases/{version}.md` | Entire file |
| Kubernetes-style | `CHANGELOG/CHANGELOG-{major}.{minor}.md` | From subheading in matched section |

Paths support `{tag}`, `{version}`, `{major}`, `{minor}`, and `{patch}`. Read from the default branch, release tag, or a specified branch / tag / commit. Leave the heading template blank for automatic matching; specify it if matching fails. Subheading extraction needs a prefix such as `Changelog since`.

![Custom changelog source, path, and extraction settings](../images/custom-changelog-en.png)

## Repository webhooks {#repository-webhooks}

Repository webhooks schedule a refresh under the existing tracker rules. Payloads never create releases or deploy directly. Subsequent updates follow executor policies.

1. Under **Webhooks → Repository Webhooks**, select a Git source and protocol (GitHub, GitLab, Gitea or Forgejo).
2. Set a verification secret of 16–512 characters. For GitLab, use its generated signing token (`whsec_`). Reserve secret tokens for legacy instances.
3. **Release published** refreshes only the Git source. **Actions run succeeded** (including a successful GitLab pipeline) can also refresh OCI images and Helm charts selected under **Linked artifact sources** on the same tracker.
4. Branch and workflow filters apply only to workflow events. Separate patterns with commas. Events missing a field required by a filter do not match.
5. Copy the webhook URL and enter it with the secret on your Git platform. Enable the webhook and check the delivery log for a matching event.

Requests that fail verification are rejected. Duplicate deliveries appear in the log without scheduling another refresh.

## Verify the result {#verify}

After a manual check, inspect the version tag, source, channel, and release notes. Disabling a tracker stops scheduled checks without deleting configuration. Use [missing or unexpected versions](../reference/troubleshooting.md#versions) to troubleshoot. Fix the rules before enabling automatic execution.
