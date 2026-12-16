import type { TFunction } from "i18next"

import type {
    AggregateTracker,
    ChangelogExtractionMode,
    ChangelogRefStrategy,
    CreateTrackerRequest,
    GitHubFetchMode,
    GitMode,
    GitSourceType,
    ReleaseChannelInput,
    ReleaseNotesSource,
    TrackerChannel,
    TrackerChannelType,
} from "@/api/types"

const RELEASE_CHANNEL_NAME_LABELS: Record<NonNullable<ReleaseChannelInput["name"]>, string> = {
    stable: "channel.stable",
    prerelease: "channel.prerelease",
    beta: "channel.beta",
    canary: "channel.canary",
}

export interface TrackerFormSource {
    source_key: string
    sourceId?: number
    originalKey?: string
    pendingTag?: string
    pendingDigest?: string
    source_type: TrackerChannelType
    enabled: boolean
    credential_name?: string | null
    source_config: TrackerChannel["channel_config"]
    release_channels: ReleaseChannelInput[]
    source_rank: number
}

export interface TrackerReleaseNotesFormValues {
    source: ReleaseNotesSource
    changelog_source_key: string
    path_template: string
    ref_strategy: ChangelogRefStrategy
    ref: string
    extraction_mode: ChangelogExtractionMode
    version_heading_template: string
    subheading_prefix: string
}

export interface TrackerFormValues {
    name: string
    enabled: boolean
    description?: string
    changelog_policy?: "primary_source"
    primary_changelog_source_key: string
    release_notes: TrackerReleaseNotesFormValues
    sources: TrackerFormSource[]
    interval: number
    version_sort_mode: "published_at" | "semver"
    fetch_limit: number
    fetch_timeout: number
    fallback_tags: boolean
    github_fetch_mode: GitHubFetchMode
}

export const RELEASE_CHANNEL_PRESETS: Array<{ name: ReleaseChannelInput["name"] }> = [
    { name: "stable" },
    { name: "prerelease" },
    { name: "beta" },
    { name: "canary" },
]

export const RELEASE_TYPE_OPTIONS: Array<{ value: NonNullable<ReleaseChannelInput["type"]>; labelKey: string }> = [
    { value: "release", labelKey: "tracker.fields.release" },
    { value: "prerelease", labelKey: "tracker.fields.preRelease" },
]

export const REPO_PREFERRED_SOURCE_TYPES: TrackerChannelType[] = ["github", "gitlab", "gitea", "forgejo", "gitee", "gitcode", "cnb"]

export const GIT_MODE_OPTIONS: Array<{ value: GitMode; labelKey: string }> = [
    { value: "release_first", labelKey: "tracker.fields.gitModeOptions.release_first" },
    { value: "releases", labelKey: "tracker.fields.gitModeOptions.releases" },
    { value: "tags", labelKey: "tracker.fields.gitModeOptions.tags" },
]

export const FORGEJO_INSTANCES = ["https://codeberg.org", "https://code.forgejo.org", "https://git.disroot.org"]

export function defaultGitInstance(type: TrackerChannelType) {
    if (type === "forgejo") return FORGEJO_INSTANCES[0]
    if (type === "gitea") return "https://gitea.com"
    if (type === "gitlab") return "https://gitlab.com"
    return ""
}

export const GITHUB_FETCH_MODE_OPTIONS: Array<{ value: GitHubFetchMode; labelKey: string }> = [
    { value: "rest_first", labelKey: "tracker.fields.githubFetchModeRest" },
    { value: "graphql_first", labelKey: "tracker.fields.githubFetchModeGraphql" },
]

export const CHANGELOG_REF_STRATEGY_OPTIONS: Array<{ value: ChangelogRefStrategy; labelKey: string }> = [
    { value: "default_branch", labelKey: "trackers.aggregate.releaseNotes.fields.refStrategyDefaultBranch" },
    { value: "release_tag", labelKey: "trackers.aggregate.releaseNotes.fields.refStrategyReleaseTag" },
    { value: "configured_ref", labelKey: "trackers.aggregate.releaseNotes.fields.refStrategyConfiguredRef" },
]

export const CHANGELOG_EXTRACTION_MODE_OPTIONS: Array<{ value: ChangelogExtractionMode; labelKey: string }> = [
    { value: "whole_file", labelKey: "trackers.aggregate.releaseNotes.fields.extractionModeWholeFile" },
    { value: "version_section", labelKey: "trackers.aggregate.releaseNotes.fields.extractionModeVersionSection" },
    { value: "version_section_from_subheading", labelKey: "trackers.aggregate.releaseNotes.fields.extractionModeFromSubheading" },
]

export function normalizeTrackerSourceType(sourceType?: string | null): TrackerChannelType {
    return (sourceType ?? "github") as TrackerChannelType
}

export function createDefaultSource(index = 0, usedKeys: string[] = []): TrackerFormSource {
    let suffix = index + 1
    while (usedKeys.includes(`source-${suffix}`)) suffix++
    const key = `source-${suffix}`
    return {
        source_key: key,
        originalKey: key,
        source_type: "github",
        enabled: true,
        credential_name: "",
        source_config: { repo: "" },
        release_channels: [createDefaultReleaseChannel("stable", "release", key, 0)],
        source_rank: index,
    }
}

export function createDefaultReleaseChannel(
    name: ReleaseChannelInput["name"],
    type: NonNullable<ReleaseChannelInput["type"]> = "release",
    ownerSourceKey = "source",
    releaseChannelIndex = 0,
): ReleaseChannelInput {
    return {
        release_channel_key: buildReleaseChannelKey(ownerSourceKey, releaseChannelIndex, name),
        name,
        type,
        include_pattern: undefined,
        exclude_pattern: undefined,
        enabled: true,
    }
}

export function createDefaultReleaseNotes(): TrackerReleaseNotesFormValues {
    return {
        source: "release_notes",
        changelog_source_key: "source-1",
        path_template: "CHANGELOG.md",
        ref_strategy: "default_branch",
        ref: "",
        extraction_mode: "version_section",
        version_heading_template: "",
        subheading_prefix: "",
    }
}

export function createDefaultValues(): TrackerFormValues {
    return {
        name: "",
        enabled: true,
        description: "",
        changelog_policy: "primary_source",
        primary_changelog_source_key: "source-1",
        release_notes: createDefaultReleaseNotes(),
        sources: [createDefaultSource(0)],
        interval: 360,
        version_sort_mode: "semver",
        fetch_limit: 10,
        fetch_timeout: 15,
        fallback_tags: false,
        github_fetch_mode: "rest_first",
    }
}

export function normalizeSourceForForm(source: AggregateTracker["sources"][number], index: number): TrackerFormSource {
    const normalizedSourceKey = source.source_key || source.channel_key || `source-${index + 1}`
    const type = normalizeTrackerSourceType(source.source_type ?? source.channel_type)

    return {
        source_key: normalizedSourceKey,
        sourceId: source.id ?? undefined,
        originalKey: normalizedSourceKey,
        source_type: type,
        enabled: source.enabled ?? true,
        credential_name: source.credential_name ?? "",
        release_channels: (source.release_channels ?? []).map((releaseChannel, releaseChannelIndex) => (
            normalizeReleaseChannelForForm(releaseChannel, normalizedSourceKey, releaseChannelIndex)
        )),
        source_rank: source.source_rank ?? source.channel_rank ?? index,
        source_config: {
            repo: source.source_config?.repo ?? source.channel_config?.repo ?? "",
            project: source.source_config?.project ?? source.channel_config?.project ?? "",
            instance: source.source_config?.instance || source.channel_config?.instance || defaultGitInstance(type),
            chart: source.source_config?.chart ?? source.channel_config?.chart ?? "",
            image: source.source_config?.image ?? source.channel_config?.image ?? "",
            registry: source.source_config?.registry ?? source.channel_config?.registry ?? "",
            fetch_mode: source.source_config?.fetch_mode ?? source.channel_config?.fetch_mode,
            git_mode: source.source_config?.git_mode ?? source.channel_config?.git_mode,
            fallback_tags: source.source_config?.fallback_tags ?? source.channel_config?.fallback_tags,
        },
    }
}

export function normalizeReleaseChannelForForm(
    channel: ReleaseChannelInput,
    ownerSourceKey = "source",
    releaseChannelIndex = 0,
): ReleaseChannelInput {
    return {
        release_channel_key: ensureReleaseChannelKey(channel, ownerSourceKey, releaseChannelIndex),
        name: channel.name,
        type: channel.type ?? "release",
        include_pattern: trimOrUndefined(channel.include_pattern),
        exclude_pattern: trimOrUndefined(channel.exclude_pattern),
        enabled: channel.enabled ?? true,
    }
}

export function buildTrackerFormValues(trackerData: AggregateTracker): TrackerFormValues {
    const defaultReleaseNotes = createDefaultReleaseNotes()

    return {
        name: trackerData.name,
        enabled: trackerData.enabled,
        description: trackerData.description ?? "",
        changelog_policy: "primary_source",
        primary_changelog_source_key: trackerData.primary_changelog_source_key ?? "",
        release_notes: {
            ...defaultReleaseNotes,
            ...trackerData.release_notes,
            changelog_source_key: trackerData.release_notes?.changelog_source_key ?? defaultReleaseNotes.changelog_source_key,
            ref: trackerData.release_notes?.ref ?? "",
            version_heading_template: trackerData.release_notes?.version_heading_template ?? "",
            subheading_prefix: trackerData.release_notes?.subheading_prefix ?? "",
        },
        sources: trackerData.sources.map(normalizeSourceForForm),
        interval: trackerData.interval,
        version_sort_mode: "semver",
        fetch_limit: trackerData.fetch_limit,
        fetch_timeout: trackerData.fetch_timeout,
        fallback_tags: trackerData.fallback_tags,
        github_fetch_mode: trackerData.github_fetch_mode ?? "rest_first",
    }
}

export function buildReleaseChannelPayload(
    channel: ReleaseChannelInput,
    sourceType: TrackerChannelType,
    ownerSourceKey = "source",
    releaseChannelIndex = 0,
): ReleaseChannelInput {
    return {
        release_channel_key: ensureReleaseChannelKey(channel, ownerSourceKey, releaseChannelIndex),
        name: channel.name,
        type: REPO_PREFERRED_SOURCE_TYPES.includes(sourceType) ? channel.type ?? "release" : null,
        enabled: channel.enabled ?? true,
        include_pattern: trimOrUndefined(channel.include_pattern),
        exclude_pattern: trimOrUndefined(channel.exclude_pattern),
    }
}

export function supportsReleaseTypeFilter(sourceType: TrackerChannelType): boolean {
    return sourceType !== "gitlab" && REPO_PREFERRED_SOURCE_TYPES.includes(sourceType)
}

export function githubOrigin(instance?: string): string | null {
    const value = instance?.trim() || "https://github.com"
    if (!/^https:\/\/[^/?#@\\\s]+\/?$/i.test(value) || /:\/?$/.test(value)) return null
    const url = URL.parse(value)
    return url && url.port !== "0" ? url.origin : null
}

export function getCredentialTypeFilter(sourceType: TrackerChannelType, instance?: string): string[] {
    if (sourceType === "github") {
        const origin = githubOrigin(instance)
        if (!origin) return []
        return [origin === "https://github.com" ? "github" : "github_enterprise"]
    }
    if (sourceType === "gitea" || sourceType === "forgejo") return ["gitea", "forgejo"]
    if (sourceType === "container") {
        return ["docker", "github", "gitlab"]
    }

    return [sourceType]
}

export function trimOrUndefined(value?: string | null): string | undefined {
    const trimmed = value?.trim()
    return trimmed ? trimmed : undefined
}

function normalizeReleaseChannelKeyPart(value: string | undefined, fallback: string): string {
    const normalizedValue = value?.trim().toLowerCase().replace(/[^a-z0-9]+/g, "-").replace(/^-+|-+$/g, "")
    return normalizedValue || fallback
}

export function buildReleaseChannelKey(
    ownerSourceKey: string | undefined,
    releaseChannelIndex: number,
    name: ReleaseChannelInput["name"],
): string {
    const ownerKeyPart = normalizeReleaseChannelKeyPart(ownerSourceKey, "source")
    const nameKeyPart = normalizeReleaseChannelKeyPart(name, "release-channel")
    return `${ownerKeyPart}-${releaseChannelIndex}-${nameKeyPart}`
}

export function ensureReleaseChannelKey(
    channel: ReleaseChannelInput,
    ownerSourceKey: string | undefined,
    releaseChannelIndex: number,
): string {
    return trimOrUndefined(channel.release_channel_key)
        ?? trimOrUndefined(channel.channel_key)
        ?? trimOrUndefined(channel.key)
        ?? buildReleaseChannelKey(ownerSourceKey, releaseChannelIndex, channel.name)
}

function formatApiErrorDetail(detail: unknown): string | null {
    if (typeof detail === "string") {
        return detail.trim() || null
    }

    if (Array.isArray(detail)) {
        const messages = detail.map((entry) => {
            if (typeof entry === "string") {
                return entry
            }

            if (entry && typeof entry === "object") {
                const message = (entry as { msg?: unknown }).msg
                if (typeof message === "string" && message.trim()) {
                    return message
                }

                try {
                    return JSON.stringify(entry)
                } catch {
                    return String(entry)
                }
            }

            return String(entry)
        }).filter((message) => message.trim().length > 0)

        return messages.length > 0 ? messages.join("; ") : null
    }

    if (detail && typeof detail === "object") {
        const message = (detail as { msg?: unknown }).msg
        if (typeof message === "string" && message.trim()) {
            return message
        }

        try {
            return JSON.stringify(detail)
        } catch {
            return String(detail)
        }
    }

    if (detail == null) {
        return null
    }

    return String(detail)
}

export function boundExecutorLabels(error: unknown): string | null {
    const response = (error as { response?: { status?: number; data?: { executors?: unknown } } })?.response
    const executors = response?.data?.executors
    if (response?.status !== 409 || !Array.isArray(executors) || executors.length === 0) return null
    if (!executors.every(ref => typeof ref?.name === "string" && Number.isInteger(ref.id))) return null
    return executors.map(ref => `${ref.name} (#${ref.id})`).join(", ")
}
export function getApiErrorDetailMessage(error: unknown): string | null {
    const detail = (error as { response?: { data?: { detail?: unknown } } })?.response?.data?.detail
    return formatApiErrorDetail(detail)
}

export function getRequiredConfigKeys(sourceType: TrackerChannelType): Array<"repo" | "chart" | "project" | "instance" | "image" | "registry"> {
    switch (sourceType) {
        case "gitea":
        case "forgejo":
        case "gitcode":
        case "gitee":
        case "cnb":
        case "github":
            return ["repo"]
        case "gitlab":
            return ["project"]
        case "helm":
            return ["repo", "chart"]
        case "container":
            return ["image", "registry"]
    }
}

const gitHosts = new Map<string, GitSourceType>([
    ["gitea.com", "gitea"],
    ["github.com", "github"], ["www.github.com", "github"], ["gitlab.com", "gitlab"],
    ["gitee.com", "gitee"], ["gitcode.com", "gitcode"], ["atomgit.com", "gitcode"], ["cnb.cool", "cnb"],
    ...FORGEJO_INSTANCES.map(url => [new URL(url).host, "forgejo"] as const),
])

export function gitUrl(raw: string) {
    return URL.parse(raw.trim().replace(/^git@([^:]+):/, "https://$1/").replace(/^ssh:\/\/git@/, "https://"))
}

export function detectGitType(raw: string, current: TrackerChannelType) {
    const url = gitUrl(raw)
    return url && gitHosts.get(url.host) || current
}

export function parseGitLocation(type: TrackerChannelType, raw: string, instance?: string) {
    const url = gitUrl(raw)
    const fixed = type === "gitee" || type === "gitcode" || type === "cnb"
    if (url) {
        if (!/^https?:$/.test(url.protocol) || url.username || url.password) return null
        const detected = gitHosts.get(url.host)
        if ((fixed || detected) && detected !== type) return null
        if (type === "github" && url.protocol !== "https:") return null
    }
    let path = (url?.pathname ?? raw.trim()).replace(/^\/+|\/+$/g, "")
    let base = url?.origin
    if (type === "gitlab" || type === "cnb") {
        path = path.split("/-/")[0]
        const configured = type === "gitlab" && instance && URL.parse(instance)
        if (configured && configured.origin === base && configured.pathname !== "/") {
            const prefix = configured.pathname.replace(/\/+$/, "")
            if (path.startsWith(prefix.slice(1) + "/")) {
                path = path.slice(prefix.length)
                base += prefix
            }
        }
    } else if (url) {
        if (type === "forgejo" || type === "gitea") {
            const parts = path.split("/")
            const view = parts.findIndex((part, index) => index >= 2 && ["releases", "src", "issues", "pulls", "tags"].includes(part))
            if (view !== -1) parts.splice(view)
            if (parts.length > 2) base += "/" + parts.splice(0, parts.length - 2).join("/")
            path = parts.join("/")
        } else {
            path = path.split("/").slice(0, 2).join("/")
        }
    }
    path = path.replace(/\.git$/i, "")
    const parts = path.split("/")
    if (type === "cnb" ? parts.length < 2 : type !== "gitlab" && parts.length !== 2) return null
    if (parts.some(part => !/^[\w.-]+$/.test(part) || part === "." || part === "..")) return null
    if (type === "github" && url && gitHosts.get(url.host) === "github") base = ""
    return { path, instance: fixed ? undefined : base }
}

export function parseContainerReference(raw: string, registry?: string) {
    const [reference, digest, extra] = raw.trim().replace(/^https?:\/\//i, "").split("@")
    if (extra !== undefined || (digest !== undefined && !/^sha[0-9]+:[a-f0-9]+$/i.test(digest))) return null
    const tagIndex = reference.lastIndexOf(":")
    const tagged = tagIndex > reference.lastIndexOf("/")
    const tag = tagged ? reference.slice(tagIndex + 1) : undefined
    if (tag !== undefined && !/^[\w][\w.-]{0,127}$/.test(tag)) return null
    const parts = (tagged ? reference.slice(0, tagIndex) : reference).split("/")
    const explicit = parts.length > 1 && (/[.:]/.test(parts[0]) || parts[0] === "localhost")
    const host = explicit ? parts.shift()! : registry?.trim().replace(/^https?:\/\//i, "").replace(/\/$/, "") || "docker.io"
    if (!/^(?:[\w.-]+|\[[\da-f:]+\])(?::\d+)?$/i.test(host)) return null
    if (parts.some(part => !/^[\w.-]+$/.test(part) || part === "." || part === "..")) return null
    if (parts.length === 1 && (host === "docker.io" || host === "registry-1.docker.io")) parts.unshift("library")
    return { registry: host, image: parts.join("/"), tag, digest }
}

export function buildSanitizedSourceConfig(source: TrackerFormSource, githubMode: GitHubFetchMode = "rest_first"): TrackerFormSource["source_config"] {
    const { fallback_tags, git_mode, instance, repo, project, fetch_mode } = source.source_config
    const strategy = git_mode ? { git_mode } : { fallback_tags }
    switch (source.source_type) {
        case "github":
            return { ...strategy, repo: trimOrUndefined(repo), instance: trimOrUndefined(instance), fetch_mode: fetch_mode ?? githubMode }
        case "gitlab":
            return { ...strategy, project: trimOrUndefined(project), instance: trimOrUndefined(instance) ?? defaultGitInstance("gitlab") }
        case "gitea":
        case "forgejo":
            return { ...strategy, repo: trimOrUndefined(repo), instance: trimOrUndefined(instance) || defaultGitInstance(source.source_type) }
        case "gitee":
        case "gitcode":
        case "cnb":
            return { ...strategy, repo: trimOrUndefined(repo) }
        case "helm":
            return {
                repo: trimOrUndefined(source.source_config.repo),
                chart: trimOrUndefined(source.source_config.chart),
            }
        case "container":
            return {
                image: trimOrUndefined(source.source_config.image),
                registry: trimOrUndefined(source.source_config.registry),
            }
    }
}

export function getReleaseTypeLabel(
    releaseType: ReleaseChannelInput["type"] | null | undefined,
    t: TFunction,
): string {
    const labelKey = RELEASE_TYPE_OPTIONS.find((option) => option.value === releaseType)?.labelKey
    return labelKey
        ? t(labelKey)
        : t("trackers.aggregate.labels.blankReleaseChannelType")
}

export function getTrackerSourceHeaderLabel(source: TrackerFormSource, t: TFunction): string {
    const { repo, project, chart, image, registry } = source.source_config
    const label = source.source_type === "helm" ? chart
        : source.source_type === "container" ? image && [registry, image].filter(Boolean).join("/")
        : source.source_type === "gitlab" ? project : repo
    return trimOrUndefined(label) ?? trimOrUndefined(source.source_key) ?? t("trackers.aggregate.labels.blankTrackerChannelKey")
}

export function getReleaseChannelHeaderLabel(
    releaseChannel: ReleaseChannelInput,
    t: TFunction,
    sourceType?: TrackerChannelType,
): string {
    const releaseChannelName = trimOrUndefined(releaseChannel.name)
    const localizedChannelName = releaseChannelName
        ? (RELEASE_CHANNEL_NAME_LABELS[releaseChannel.name]?.length
            ? t(RELEASE_CHANNEL_NAME_LABELS[releaseChannel.name])
            : releaseChannelName)
        : t("trackers.aggregate.labels.blankReleaseChannelName")

    if (sourceType && !supportsReleaseTypeFilter(sourceType)) {
        return t("trackers.aggregate.labels.releaseChannelHeaderNoType", {
            name: localizedChannelName,
        })
    }

    return t("trackers.aggregate.labels.releaseChannelHeader", {
        type: getReleaseTypeLabel(releaseChannel.type, t),
        name: localizedChannelName,
    })
}

export function getReleaseChannelIdentity(
    releaseChannel: ReleaseChannelInput,
    ownerSourceKey: string | undefined,
    releaseChannelIndex: number,
): string {
    return `${ownerSourceKey}\u0000${ensureReleaseChannelKey(releaseChannel, ownerSourceKey, releaseChannelIndex)}`
}

// Keep selections stable while keys are blank, partially typed or being swapped.
export function sourceSelectionKey(source: TrackerFormSource) {
    return source.originalKey ?? source.source_key.trim()
}

export function getSupportedChangelogSources(values: Pick<TrackerFormValues, "sources">): TrackerFormSource[] {
    return values.sources.filter(source => source.enabled && REPO_PREFERRED_SOURCE_TYPES.includes(source.source_type))
}

export function getEffectiveCustomChangelogSourceKey(values: Pick<TrackerFormValues, "sources" | "release_notes">): string {
    const selectedKey = values.release_notes.changelog_source_key?.trim()
    const supportedSources = getSupportedChangelogSources(values)
    if (selectedKey && supportedSources.some(source => sourceSelectionKey(source) === selectedKey)) {
        return selectedKey
    }
    return supportedSources.length ? sourceSelectionKey(supportedSources[0]) : ""
}

export function getEffectivePrimarySourceKey(values: TrackerFormValues): string {
    const enabled = values.sources.filter(source => source.enabled)
    const candidates = enabled.length ? enabled : values.sources
    const selected = candidates.find(source => sourceSelectionKey(source) === values.primary_changelog_source_key.trim())
    const primary = selected ?? getSupportedChangelogSources({ sources: candidates })[0] ?? candidates[0]
    return primary ? sourceSelectionKey(primary) : ""
}

export function buildNormalizedTrackerFormValues(values: TrackerFormValues, effectivePrimarySourceKey: string): TrackerFormValues {
    return {
        ...values,
        changelog_policy: "primary_source",
        primary_changelog_source_key: effectivePrimarySourceKey,
        release_notes: {
            ...values.release_notes,
            changelog_source_key: getEffectiveCustomChangelogSourceKey(values),
            path_template: values.release_notes.path_template.trim(),
            ref: values.release_notes.ref.trim(),
            version_heading_template: values.release_notes.version_heading_template.trim(),
            subheading_prefix: values.release_notes.subheading_prefix.trim(),
        },
        sources: values.sources.map((source, index) => ({
            ...source,
            source_key: source.source_key.trim(),
            source_rank: index,
            credential_name: trimOrUndefined(source.credential_name),
            release_channels: (source.release_channels ?? []).map((releaseChannel, releaseChannelIndex) => (
                buildReleaseChannelPayload(releaseChannel, source.source_type, source.source_key, releaseChannelIndex)
            )),
        })),
    }
}

export function buildTrackerPayload(values: TrackerFormValues, effectivePrimarySourceKey: string): CreateTrackerRequest {
    const currentKey = (selection: string) => values.sources.find(source => sourceSelectionKey(source) === selection)?.source_key.trim() ?? selection
    const sources = values.sources.map((source, index) => ({
        id: source.sourceId ?? null,
        source_key: source.source_key.trim(),
        source_type: source.source_type,
        enabled: source.enabled ?? true,
        credential_name: trimOrUndefined(source.credential_name),
        source_rank: index,
        source_config: buildSanitizedSourceConfig(source, values.github_fetch_mode),
        release_channels: (source.release_channels ?? []).map((releaseChannel, releaseChannelIndex) => (
            buildReleaseChannelPayload(releaseChannel, source.source_type, source.source_key, releaseChannelIndex)
        )),
    }))

    return {
        name: values.name.trim(),
        enabled: values.enabled,
        description: trimOrUndefined(values.description),
        changelog_policy: "primary_source",
        primary_changelog_source_key: currentKey(effectivePrimarySourceKey),
        release_notes: values.release_notes.source === "custom_changelog"
            ? {
                source: "custom_changelog",
                changelog_source_key: currentKey(getEffectiveCustomChangelogSourceKey(values)),
                path_template: values.release_notes.path_template.trim(),
                ref_strategy: values.release_notes.ref_strategy,
                ref: trimOrUndefined(values.release_notes.ref),
                extraction_mode: values.release_notes.extraction_mode,
                version_heading_template: trimOrUndefined(values.release_notes.version_heading_template),
                subheading_prefix: trimOrUndefined(values.release_notes.subheading_prefix),
            }
            : createDefaultReleaseNotes(),
        sources,
        channels: sources.flatMap((source) => source.release_channels),
        interval: values.interval,
        version_sort_mode: "semver",
        fetch_limit: values.fetch_limit,
        fetch_timeout: values.fetch_timeout,
        fallback_tags: values.fallback_tags,
        github_fetch_mode: values.github_fetch_mode,
    }
}
