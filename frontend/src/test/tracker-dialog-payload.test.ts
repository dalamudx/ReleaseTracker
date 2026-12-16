import { describe, expect, it } from "vitest"

import {
    boundExecutorLabels,
    buildTrackerPayload,
    createDefaultValues,
    getEffectivePrimarySourceKey,
    parseContainerReference,
    parseGitLocation,
    supportsReleaseTypeFilter,
    detectGitType,
    getCredentialTypeFilter,
    githubOrigin,
    getEffectiveCustomChangelogSourceKey,
    getSupportedChangelogSources,
} from "@/components/trackers/trackerDialogHelpers"
import type { TrackerFormValues } from "@/components/trackers/trackerDialogHelpers"

describe("bound tracker source conflicts", () => {
    it("lists blocking executors only for the structured conflict", () => {
        const data = { executors: [{ id: 7, name: "web" }, { id: 9, name: "chart" }] }
        expect(boundExecutorLabels({ response: { status: 409, data } })).toBe("web (#7), chart (#9)")
        for (const error of [null, { response: { status: 500, data } }, { response: { status: 409, data: { detail: "history in use" } } }]) {
            expect(boundExecutorLabels(error)).toBeNull()
        }
    })
})
describe("tracker dialog payload serialization", () => {
    it("drops the retired registry API credential from container payloads", () => {
        const values = createDefaultValues()
        values.name = "registry-time-test"
        values.sources[0].source_type = "container"
        values.sources[0].credential_name = "pull-secret"
        const legacyConfig = { registry: "quay.io", image: "team/app", metadata_credential_name: "api-secret" }
        values.sources[0].source_config = legacyConfig
        const payload = buildTrackerPayload(values, "source-1")
        expect(payload.sources[0].credential_name).toBe("pull-secret")
        expect(payload.sources[0].source_config).toEqual({ registry: "quay.io", image: "team/app" })
    })
    it("serializes redesign tracker payload fields without legacy aliases", () => {
        const values = createDefaultValues()
        values.name = "payload-tracker"

        const payload = buildTrackerPayload(values, "channel-1")

        expect(payload.primary_changelog_source_key).toBe("channel-1")
        expect(payload.release_notes).toMatchObject({
            source: "release_notes",
        })
        expect("primary_changelog_channel_key" in payload).toBe(false)
        expect("tracker_channels" in payload).toBe(false)
        expect(payload.sources).toHaveLength(1)
        expect(payload.sources[0]).toMatchObject({
            source_key: "source-1",
            source_type: "github",
            source_rank: 0,
        })
        expect("channel_key" in payload.sources[0]).toBe(false)
        expect("channel_type" in payload.sources[0]).toBe(false)
        expect("channel_config" in payload.sources[0]).toBe(false)
        expect("channel_rank" in payload.sources[0]).toBe(false)
        expect(payload.channels).toHaveLength(1)
    })

    it("serializes custom changelog release notes config", () => {
        const values = createDefaultValues()
        values.name = "custom-changelog-tracker"
        values.release_notes = {
            source: "custom_changelog",
            changelog_source_key: "source-1",
            path_template: "CHANGELOG/CHANGELOG-{major}.{minor}.md",
            ref_strategy: "release_tag",
            ref: "",
            extraction_mode: "version_section_from_subheading",
            version_heading_template: "# {tag}",
            subheading_prefix: "Changelog since",
        }

        const payload = buildTrackerPayload(values, "source-1")

        expect(payload.release_notes).toMatchObject({
            source: "custom_changelog",
            changelog_source_key: "source-1",
            path_template: "CHANGELOG/CHANGELOG-{major}.{minor}.md",
            ref_strategy: "release_tag",
            extraction_mode: "version_section_from_subheading",
            version_heading_template: "# {tag}",
            subheading_prefix: "Changelog since",
        })
    })
})

describe("tracker source normalization", () => {
    it("parses Git clone and browser links without query parameters or fragments", () => {
        expect(parseGitLocation("github", "https://github.com/owner/repo.git/?tab=readme#top")?.path).toBe("owner/repo")
        expect(parseGitLocation("github", "git@github.com:owner/repo.git")?.path).toBe("owner/repo")
        expect(parseGitLocation("github", "https://gitlab.com/team/app")).toBeNull()
        expect(parseGitLocation("gitlab", "https://gitlab.com/group/sub/repo/-/releases")).toEqual({ instance: "https://gitlab.com", path: "group/sub/repo" })
        expect(parseGitLocation("gitea", "https://code.example.org/git/team/repo.git")).toEqual({ instance: "https://code.example.org/git", path: "team/repo" })
    })

    it.each([
        ["gitee", "https://gitee.com/team/repo/releases/tag/v1", "team/repo"],
        ["gitcode", "git@gitcode.com:org/name.git", "org/name"],
        ["gitcode", "https://atomgit.com/mindspore/mindspore", "mindspore/mindspore"],
        ["cnb", "https://cnb.cool/org/sub/name/-/releases?x=1", "org/sub/name"],
    ] as const)("recognizes %s and only sends supported Git fields", (type, url, repo) => {
        expect(detectGitType(url, "github")).toBe(type)
        expect(parseGitLocation(type, url)).toEqual({ path: repo, instance: undefined })
        expect(parseGitLocation(type, "https://other.example.org/group/team")).toBeNull()
        const values = createDefaultValues()
        const source = values.sources[0]
        source.source_type = type
        source.source_config = { repo, instance: "https://wrong.test", project: "1", fetch_mode: "graphql_first", git_mode: "tags", fallback_tags: true }
        expect(buildTrackerPayload(values, "source-1").sources[0].source_config).toEqual({ repo, git_mode: "tags" })
        expect(getSupportedChangelogSources(values)).toEqual([source])
        expect(getCredentialTypeFilter(type)).toEqual([type])
        expect(supportsReleaseTypeFilter(type)).toBe(true)
    })

    it("keeps GitHub Server origins distinct from GitHub.com and rejects invalid addresses", () => {
        const instance = "https://enterprise.test:8443"
        expect(parseGitLocation("github", `${instance}/org/repo.git`)).toEqual({ path: "org/repo", instance })
        expect(getCredentialTypeFilter("github", instance)).toEqual(["github_enterprise"])
        expect(getCredentialTypeFilter("github", "https://GITHUB.com:443/")).toEqual(["github"])
        for (const value of ["http://server.test", "https://server.test/api/v3", "https://user@server.test", "https://server.test:0", "https://server.test?x"]) {
            expect(githubOrigin(value)).toBeNull()
            expect(getCredentialTypeFilter("github", value)).toEqual([])
        }
    })

    it.each(["forgejo", "gitea"] as const)("keeps %s subpaths for anonymous HTTP links and ignores release suffixes", type => {
        const instance = "http://git.example.test/base"
        for (const suffix of [".git", "/releases", "/releases/tag/v2"]) {
            expect(parseGitLocation(type, `${instance}/org/repo${suffix}`)).toEqual({ path: "org/repo", instance })
        }
        expect(getCredentialTypeFilter(type)).toEqual(["gitea", "forgejo"])
    })

    it("distinguishes registry ports, image tags, digests and unqualified Docker Hub paths", () => {
        expect(parseContainerReference("nginx:alpine")).toMatchObject({ registry: "docker.io", image: "library/nginx", tag: "alpine" })
        expect(parseContainerReference("registry-1.docker.io/nginx")).toMatchObject({ image: "library/nginx" })
        expect(parseContainerReference("docker.io.example.org/nginx")).toMatchObject({ image: "nginx" })
        expect(parseContainerReference("mirror.docker.io/nginx")).toMatchObject({ image: "nginx" })
        expect(parseContainerReference("nginx:v1\\.2")).toBeNull()
        expect(parseContainerReference("localhost:5000/team/web@sha256:abc123")).toMatchObject({ registry: "localhost:5000", image: "team/web", digest: "sha256:abc123", tag: undefined })
        expect(parseContainerReference("web", "registry.example.org")).toMatchObject({ image: "web", registry: "registry.example.org" })
        expect(parseContainerReference("team/app:bad tag")).toBeNull()
    })

    it("retains explicitly disabled fallback and legacy GitLab prereleases without offering them for new channels", () => {
        const values = createDefaultValues()
        values.fallback_tags = true
        const source = values.sources[0]
        source.source_type = "gitlab"
        source.source_config = { project: "123", fallback_tags: false }
        source.release_channels[0].type = "prerelease"
        const result = buildTrackerPayload(values, source.source_key).sources[0]
        expect(result.source_config).toEqual({ project: "123", instance: "https://gitlab.com", fallback_tags: false })
        expect(result.release_channels[0].type).toBe("prerelease")
        expect(supportsReleaseTypeFilter("gitlab")).toBe(false)
    })

    it("keeps a disabled source as primary only when all are disabled, never for custom notes", () => {
        const values = createDefaultValues()
        values.sources[0].enabled = false
        expect(getEffectivePrimarySourceKey(values)).toBe("source-1")
        expect(getEffectiveCustomChangelogSourceKey(values)).toBe("")
        values.sources.push({ ...values.sources[0], enabled: true, source_type: "helm", source_key: "chart", originalKey: "chart" })
        expect(getEffectivePrimarySourceKey(values)).toBe("chart")
        expect(getEffectiveCustomChangelogSourceKey(values)).toBe("")
    })
})

describe("getSupportedChangelogSources", () => {
    it("returns empty array when no repository sources exist", () => {
        const values = createDefaultValues()
        values.sources = [
            {
                source_key: "helm-source",
                source_type: "helm",
                enabled: true,
                source_config: { repo: "https://charts.example.com", chart: "my-chart" },
                release_channels: [],
                source_rank: 0,
            },
        ]

        const supported = getSupportedChangelogSources(values)
        expect(supported).toHaveLength(0)
    })

    it("returns only enabled Git sources", () => {
        const values = createDefaultValues()
        values.sources = [
            {
                source_key: "gh-source",
                source_type: "github",
                enabled: true,
                source_config: { repo: "owner/repo" },
                release_channels: [],
                source_rank: 0,
            },
            {
                source_key: "helm-source",
                source_type: "helm",
                enabled: true,
                source_config: { repo: "https://charts.example.com", chart: "my-chart" },
                release_channels: [],
                source_rank: 1,
            },
            {
                source_key: "gl-source",
                source_type: "gitlab",
                enabled: true,
                source_config: { project: "group/project" },
                release_channels: [],
                source_rank: 2,
            },
        ]

        const supported = getSupportedChangelogSources(values)
        expect(supported).toHaveLength(2)
        expect(supported.map((s) => s.source_key)).toEqual(["gh-source", "gl-source"])
    })
})

describe("getEffectiveCustomChangelogSourceKey", () => {
    it("returns empty string when no supported sources exist", () => {
        const values: Pick<TrackerFormValues, "sources" | "release_notes"> = {
            sources: [
                {
                    source_key: "helm-source",
                    source_type: "helm",
                    enabled: true,
                    source_config: { repo: "https://charts.example.com", chart: "my-chart" },
                    release_channels: [],
                    source_rank: 0,
                },
            ],
            release_notes: {
                source: "custom_changelog",
                changelog_source_key: "",
                path_template: "CHANGELOG.md",
                ref_strategy: "default_branch",
                ref: "",
                extraction_mode: "version_section",
                version_heading_template: "",
                subheading_prefix: "",
            },
        }

        expect(getEffectiveCustomChangelogSourceKey(values)).toBe("")
    })

    it("selects the configured source key when it matches a supported source", () => {
        const values: Pick<TrackerFormValues, "sources" | "release_notes"> = {
            sources: [
                {
                    source_key: "gh-source",
                    source_type: "github",
                    enabled: true,
                    source_config: { repo: "owner/repo" },
                    release_channels: [],
                    source_rank: 0,
                },
                {
                    source_key: "gl-source",
                    source_type: "gitlab",
                    enabled: true,
                    source_config: { project: "group/project" },
                    release_channels: [],
                    source_rank: 1,
                },
            ],
            release_notes: {
                source: "custom_changelog",
                changelog_source_key: "gl-source",
                path_template: "CHANGELOG.md",
                ref_strategy: "default_branch",
                ref: "",
                extraction_mode: "version_section",
                version_heading_template: "",
                subheading_prefix: "",
            },
        }

        expect(getEffectiveCustomChangelogSourceKey(values)).toBe("gl-source")
    })

    it("falls back to first supported source when configured key is not in supported sources", () => {
        const values: Pick<TrackerFormValues, "sources" | "release_notes"> = {
            sources: [
                {
                    source_key: "gh-source",
                    source_type: "github",
                    enabled: true,
                    source_config: { repo: "owner/repo" },
                    release_channels: [],
                    source_rank: 0,
                },
            ],
            release_notes: {
                source: "custom_changelog",
                changelog_source_key: "nonexistent-source",
                path_template: "CHANGELOG.md",
                ref_strategy: "default_branch",
                ref: "",
                extraction_mode: "version_section",
                version_heading_template: "",
                subheading_prefix: "",
            },
        }

        expect(getEffectiveCustomChangelogSourceKey(values)).toBe("gh-source")
    })
})
