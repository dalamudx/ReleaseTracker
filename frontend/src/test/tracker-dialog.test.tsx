import { QueryClient, QueryClientProvider } from "@tanstack/react-query"
import { fireEvent, render, screen, waitFor } from "@testing-library/react"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"
import { api, apiClient } from "@/api/client"
import { TrackerDialog } from "@/components/trackers/TrackerDialog"
import { createDefaultSource, createDefaultValues, type TrackerFormValues } from "@/components/trackers/trackerDialogHelpers"

vi.mock("@/api/client", () => ({
    apiClient: { post: vi.fn(), get: vi.fn().mockResolvedValue({ data: { items: [] } }) },
    api: { getRepositoryDirectory: vi.fn(), getTrackerConfig: vi.fn(), updateTracker: vi.fn(), getTrackerReleaseHistory: vi.fn() },
}))
vi.mock("react-i18next", () => {
    const t = (key: string) => key
    return { useTranslation: () => ({ t }) }
})

beforeEach(() => {
    Object.defineProperty(HTMLElement.prototype, "scrollIntoView", { configurable: true, value: vi.fn() })
    vi.stubGlobal("ResizeObserver", class { observe = vi.fn(); unobserve = vi.fn(); disconnect = vi.fn() })
    vi.mocked(api.getRepositoryDirectory).mockResolvedValue({ items: [], addresses: [] })
})
afterEach(() => {
    vi.unstubAllGlobals()
    Reflect.deleteProperty(HTMLElement.prototype, "scrollIntoView")
})

async function edit(config: Partial<TrackerFormValues> = {}) {
    const values = createDefaultValues()
    values.sources[0].source_config.repo = "owner/project"
    const sources = (config.sources ?? values.sources).map((source, i) => ({ ...source, id: i + 41 }))
    vi.mocked(api.getTrackerConfig).mockResolvedValue({ ...values, name: "demo", ...config, sources } as unknown as Awaited<ReturnType<typeof api.getTrackerConfig>>)
    render(<QueryClientProvider client={new QueryClient()}>
        <TrackerDialog open trackerName="demo" onOpenChange={vi.fn()} onSuccess={vi.fn()} />
    </QueryClientProvider>)
    await screen.findByDisplayValue("demo")
}

function save() {
    fireEvent.click(screen.getByRole("button", { name: "common.save" }))
}

async function select(label: string, option: string | RegExp) {
    fireEvent.click(screen.getByRole("combobox", { name: label }))
    fireEvent.click(await screen.findByRole("option", { name: option }))
}

describe("tracker source editor", () => {
    it("searches groups by instance and previews a pasted CNB repository with the selected mode and notes", async () => {
        await edit({ release_notes: { ...createDefaultValues().release_notes, source: "custom_changelog" } })
        fireEvent.click(screen.getByRole("combobox", { name: "trackers.aggregate.fields.sourceType" }))
        expect(await screen.findByText("trackerConfig.artifacts")).toBeVisible()
        fireEvent.change(screen.getByLabelText("trackerConfig.searchType"), { target: { value: "Codeberg" } })
        await waitFor(() => expect(screen.getAllByRole("option")).toHaveLength(1))
        fireEvent.click(screen.getByRole("option", { name: "trackers.aggregate.detail.channelType.forgejo" }))
        expect(screen.getByLabelText("tracker.fields.instanceUrl")).toHaveValue("https://codeberg.org")
        fireEvent.keyDown(screen.getByLabelText("tracker.fields.instanceUrl"), { key: "ArrowDown" })
        fireEvent.click(await screen.findByRole("option", { name: /^https:\/\/code\.forgejo\.org(?:\s|$)/ }))
        expect(screen.getByLabelText("tracker.fields.instanceUrl")).toHaveValue("https://code.forgejo.org")
        fireEvent.paste(screen.getByLabelText("tracker.fields.repo"), { clipboardData: { getData: () => "https://cnb.cool/group/team/app.git" } })
        expect(screen.queryByLabelText("tracker.fields.instanceUrl")).not.toBeInTheDocument()
        expect(screen.getByLabelText("tracker.fields.repositoryPath")).toHaveValue("group/team/app")
        await select("tracker.fields.gitMode", "tracker.fields.gitModeOptions.tags")
        vi.mocked(apiClient.post).mockResolvedValueOnce({ data: { items: [], selected: "v1" } })
        fireEvent.click(screen.getByRole("button", { name: "sourcePreview.run" }))
        await screen.findByText("sourcePreview.selected")
        expect(apiClient.post).toHaveBeenCalledWith("/api/trackers/source-preview", expect.objectContaining({
            release_notes: expect.objectContaining({ source: "custom_changelog", changelog_source_key: "source-1" }),
            sources: [expect.objectContaining({ source_type: "cnb", source_config: { repo: "group/team/app", git_mode: "tags" } })],
        }))
    })

    it("rejects single-part CNB repositories for preview and save, but accepts two parts", async () => {
        const source = createDefaultSource()
        source.source_type = "cnb"
        source.source_config = { repo: "single" }
        await edit({ sources: [source] })
        fireEvent.click(screen.getByRole("button", { name: "sourcePreview.run" }))
        expect(await screen.findByText("trackerConfig.invalidRepo")).toBeVisible()
        expect(apiClient.post).not.toHaveBeenCalled()
        save()
        await waitFor(() => expect(screen.getByDisplayValue("single")).toHaveFocus())
        expect(api.updateTracker).not.toHaveBeenCalled()
        fireEvent.change(screen.getByDisplayValue("single"), { target: { value: "org/project" } })
        save()
        await waitFor(() => expect(api.updateTracker).toHaveBeenCalledOnce())
    })

    it.each(["forgejo", "gitea"] as const)("accepts HTTP for %s only without credentials", async type => {
        const source = createDefaultSource()
        source.source_type = type
        source.source_config = { instance: "http://example.test/git", repo: "org/project" }
        source.credential_name = "internal"
        vi.mocked(api.getRepositoryDirectory).mockResolvedValue({ items: [{ id: 1, name: "internal", type: "gitea" }], addresses: [] })
        await edit({ sources: [source] })
        save()
        expect(await screen.findByText("trackerConfig.invalidGitInstance")).toBeVisible()
        expect(api.updateTracker).not.toHaveBeenCalled()
        await select("trackers.aggregate.fields.credential", "trackers.aggregate.fields.none")
        save()
        await waitFor(() => expect(api.updateTracker).toHaveBeenCalledOnce())
        expect(vi.mocked(api.updateTracker).mock.calls[0][1].sources[0].source_config).toEqual(source.source_config)
    })

    it("retains a compatible credential on a Forgejo correction and a project change at the same address", async () => {
        const source = createDefaultSource()
        source.source_type = "gitea"
        source.source_config = { repo: "org/project", instance: "https://codeberg.org", git_mode: "release_first" }
        source.credential_name = "internal"
        vi.mocked(api.getRepositoryDirectory).mockResolvedValue({ items: [{ id: 1, name: "internal", type: "gitea" }], addresses: [] })
        await edit({ sources: [source] })
        fireEvent.click(screen.getByRole("button", { name: "trackerConfig.switchToForgejo" }))
        expect(screen.queryByText("trackerConfig.switchToForgejo")).not.toBeInTheDocument()
        save()
        await waitFor(() => expect(api.updateTracker).toHaveBeenCalledOnce())
        expect(vi.mocked(api.updateTracker).mock.calls[0][1].sources[0]).toMatchObject({
            id: 41, source_type: "forgejo", source_config: source.source_config, credential_name: "internal",
        })
        fireEvent.change(screen.getByDisplayValue("org/project"), { target: { value: "org/another" } })
        expect(screen.getByRole("combobox", { name: "trackers.aggregate.fields.credential" })).toHaveTextContent("internal")
    })

    it("clears credentials on an instance switch and filters Enterprise credentials by origin", async () => {
        const source = createDefaultSource()
        source.credential_name = "official"
        source.source_config.repo = "a/b"
        const instance = "https://enterprise.test:8443"
        const common = { token: "", created_at: "" }
        vi.mocked(api.getRepositoryDirectory).mockResolvedValue({ items: [
            { ...common, id: 1, name: "official", type: "github" },
            { ...common, id: 2, name: "matching", type: "github_enterprise", instance },
            { ...common, id: 3, name: "unrelated", type: "github_enterprise", instance: "https://enterprise.test" },
        ], addresses: [] })
        await edit({ sources: [source] })
        fireEvent.paste(screen.getByDisplayValue("a/b"), { clipboardData: { getData: () => `${instance}/a/b.git` } })
        const credential = screen.getByRole("combobox", { name: "trackers.aggregate.fields.credential" })
        expect(credential).toHaveTextContent("trackers.aggregate.fields.none")
        fireEvent.click(credential)
        const matching = await screen.findByRole("option", { name: /matching/ })
        expect(screen.queryByRole("option", { name: /official|unrelated/ })).not.toBeInTheDocument()
        fireEvent.click(matching)
        fireEvent.change(screen.getByDisplayValue(instance), { target: { value: "https://another.test/path" } })
        expect(credential).toHaveTextContent("trackers.aggregate.fields.none")
        save()
        expect(await screen.findByText("trackerConfig.invalidGitHubInstance")).toBeVisible()
        expect(api.updateTracker).not.toHaveBeenCalled()
    })

    it("tests both draft patterns against only this source's historical tags and clears stale results", async () => {
        await edit()
        fireEvent.change(screen.getByDisplayValue("source-1"), { target: { value: "renamed" } })
        fireEvent.click(screen.getByText("trackers.aggregate.labels.releaseChannelHeader"))
        const include = screen.getByLabelText("trackers.aggregate.releaseChannels.fields.includePattern")
        fireEvent.change(include, { target: { value: "^v" } })
        fireEvent.change(screen.getByLabelText("trackers.aggregate.releaseChannels.fields.excludePattern"), { target: { value: "beta" } })
        fireEvent.click(screen.getByText("ruleTemplates.test"))
        const tags = screen.getByLabelText("ruleTemplates.samples")
        fireEvent.change(tags, { target: { value: "other" } })
        const source = { source_key: "source-1", source_type: "github", tag_name: "v1" }
        vi.mocked(api.getTrackerReleaseHistory).mockResolvedValueOnce({ items: [{ source_contributions: [
            source, source, { ...source, tag_name: "v1-beta" }, { ...source, source_key: "second", tag_name: "wrong" },
        ] }] } as unknown as Awaited<ReturnType<typeof api.getTrackerReleaseHistory>>)
        fireEvent.click(screen.getByText("ruleTemplates.history"))
        await waitFor(() => expect(tags).toHaveValue("other\nv1\nv1-beta"))
        vi.mocked(apiClient.post).mockResolvedValueOnce({ data: { results: [
            { tag: "other", matched: false, reason: "not_included" }, { tag: "v1", matched: true, version: "1" },
            { tag: "v1-beta", matched: false, reason: "excluded" },
        ] } })
        fireEvent.click(screen.getByText("ruleTemplates.run"))
        expect(await screen.findByText("ruleTemplates.excluded")).toBeVisible()
        expect(screen.getByText("ruleTemplates.missed")).toBeVisible()
        expect(screen.getByText(/version=1/)).toBeVisible()
        expect(apiClient.post).toHaveBeenCalledWith("/api/rule-templates/test", { include_pattern: "^v", exclude_pattern: "beta", samples: ["other", "v1", "v1-beta"] })
        fireEvent.change(include, { target: { value: "^release" } })
        expect(screen.queryByText("ruleTemplates.excluded")).not.toBeInTheDocument()
        expect(api.updateTracker).not.toHaveBeenCalled()
    })
    it("keeps a renamed non-Git primary and lets users select a different enabled source", async () => {
        const repo = createDefaultSource()
        repo.source_config.repo = "owner/project"
        const image = createDefaultSource(1)
        image.source_type = "container"
        image.source_config = { image: "team/app", registry: "ghcr.io" }
        await edit({ sources: [repo, image], primary_changelog_source_key: image.source_key })
        const key = screen.getByDisplayValue("source-2")
        expect(key).not.toHaveAttribute("readonly")
        fireEvent.change(key, { target: { value: "" } })
        fireEvent.change(key, { target: { value: "image" } })
        const primary = "trackers.aggregate.fields.primarySource"
        expect(screen.getByRole("combobox", { name: primary })).toHaveTextContent("ghcr.io/team/app")
        save()
        await waitFor(() => expect(api.updateTracker).toHaveBeenCalledWith("demo", expect.objectContaining({ primary_changelog_source_key: "image" })))
        expect(vi.mocked(api.updateTracker).mock.calls[0][1].sources[1]).toMatchObject({ id: 42, source_key: "image" })
        expect(apiClient.post).not.toHaveBeenCalled()
        await select(primary, /owner\/project/)
        expect(screen.getByRole("combobox", { name: primary })).toHaveTextContent("owner/project")
        fireEvent.click(screen.getAllByRole("switch", { name: "common.enabled" })[0])
        expect(screen.getByRole("combobox", { name: primary })).toHaveTextContent("ghcr.io/team/app")
        expect(screen.queryByText("trackers.aggregate.releaseNotes.title")).not.toBeInTheDocument()
        fireEvent.click(screen.getAllByRole("button", { name: "trackerConfig.removeSource" })[0])
        fireEvent.click(screen.getByRole("button", { name: "trackers.aggregate.trackerChannels.add" }))
        expect(screen.getByDisplayValue("source-3")).not.toHaveAttribute("readonly")
    })

    it("keeps primary, custom notes and channel identities when swapping source keys", async () => {
        const sources = [createDefaultSource(), createDefaultSource(1)]
        sources[0].source_config.repo = "org/first"
        sources[1].source_config.repo = "org/second"
        await edit({ sources, release_notes: { ...createDefaultValues().release_notes, source: "custom_changelog", changelog_source_key: "source-2" } })
        const first = screen.getByDisplayValue("source-1")
        const second = screen.getByDisplayValue("source-2")
        fireEvent.change(first, { target: { value: "source-2" } })
        save()
        expect(await screen.findByText("trackers.aggregate.validation.sourceKeyUnique")).toBeVisible()
        expect(api.updateTracker).not.toHaveBeenCalled()
        fireEvent.change(second, { target: { value: "source-1" } })
        save()
        await waitFor(() => expect(api.updateTracker).toHaveBeenCalledOnce())
        expect(vi.mocked(api.updateTracker).mock.calls[0][1]).toMatchObject({
            primary_changelog_source_key: "source-2",
            release_notes: { changelog_source_key: "source-1" },
            sources: [
                { id: 41, source_key: "source-2", release_channels: [{ release_channel_key: sources[0].release_channels[0].release_channel_key }] },
                { id: 42, source_key: "source-1", release_channels: [{ release_channel_key: sources[1].release_channels[0].release_channel_key }] },
            ],
        })
    })

    it("moves custom notes to an enabled Git source and resets to release notes when none remain", async () => {
        const first = createDefaultSource()
        first.source_config.repo = "owner/first"
        const second = createDefaultSource(1)
        second.source_config.repo = "owner/second"
        await edit({ sources: [first, second], release_notes: { ...createDefaultValues().release_notes, source: "custom_changelog" } })
        const repository = () => screen.getByRole("combobox", { name: "trackers.aggregate.releaseNotes.fields.repositorySource" })
        expect(repository()).toHaveTextContent("owner/first")
        const switches = screen.getAllByRole("switch", { name: "common.enabled" })
        fireEvent.click(switches[0])
        expect(repository()).toHaveTextContent("owner/second")
        fireEvent.click(switches[2]) // Each source switch is followed by its channel switch.
        expect(screen.queryByText("trackers.aggregate.releaseNotes.title")).not.toBeInTheDocument()
        save()
        await waitFor(() => expect(api.updateTracker).toHaveBeenCalledOnce())
        expect(vi.mocked(api.updateTracker).mock.calls[0][1].release_notes?.source).toBe("release_notes")
    })

    it("inherits GitHub fetch mode and tag fallback, validates credentials and clears incompatible settings", async () => {
        await edit({ github_fetch_mode: "graphql_first", fallback_tags: true })
        expect(screen.getByRole("combobox", { name: "tracker.fields.githubFetchMode" })).toHaveTextContent("tracker.fields.githubFetchModeGraphql")
        expect(screen.getByRole("combobox", { name: "tracker.fields.gitMode" })).toHaveTextContent("tracker.fields.gitModeOptions.release_first")
        save()
        expect(await screen.findByText("trackerConfig.graphqlCredential")).toBeVisible()
        expect(api.updateTracker).not.toHaveBeenCalled()
        await select("trackers.aggregate.fields.sourceType", "trackers.aggregate.detail.channelType.gitlab")
        expect(screen.getByDisplayValue("https://gitlab.com")).toBeVisible()
        fireEvent.paste(screen.getByLabelText("tracker.fields.projectId"), { clipboardData: { getData: () => "https://git.example.org/a/team/app.git" } })
        await select("tracker.fields.gitMode", "tracker.fields.gitModeOptions.releases")
        save()
        await waitFor(() => expect(api.updateTracker).toHaveBeenCalledOnce())
        expect(vi.mocked(api.updateTracker).mock.calls[0][1].sources[0].source_config).toEqual({ project: "a/team/app", instance: "https://git.example.org", git_mode: "releases" })
    })

    it("requires a decision on pasted tags and only applies the selected channel's exact rule", async () => {
        await edit()
        await select("trackers.aggregate.fields.sourceType", "trackers.aggregate.detail.channelType.container")
        expect(screen.queryByText("tracker.fields.gitMode")).not.toBeInTheDocument()
        fireEvent.click(screen.getByText("trackers.aggregate.labels.releaseChannelHeaderNoType"))
        fireEvent.change(screen.getByLabelText("trackers.aggregate.releaseChannels.fields.excludePattern"), { target: { value: "beta" } })
        const image = screen.getByLabelText("tracker.fields.image")
        fireEvent.paste(image, { clipboardData: { getData: () => "registry.example.org:5000/team/app:v1.2" } })
        expect(image).toHaveValue("team/app")
        expect(screen.getByLabelText("tracker.fields.registry")).toHaveValue("registry.example.org:5000")
        save()
        expect(await screen.findByText("trackerConfig.chooseFilter")).toBeVisible()
        expect(api.updateTracker).not.toHaveBeenCalled()
        fireEvent.click(screen.getByText("trackerConfig.exact"))
        vi.mocked(apiClient.post).mockResolvedValueOnce({ data: { results: [] } })
        save()
        await waitFor(() => expect(api.updateTracker).toHaveBeenCalledOnce())
        expect(apiClient.post).toHaveBeenCalledWith("/api/rule-templates/test", { include_pattern: "^v1\\.2$", exclude_pattern: "beta", samples: [] })
        expect(vi.mocked(api.updateTracker).mock.calls[0][1].sources[0].release_channels[0].include_pattern).toBe("^v1\\.2$")
    })

    it("previews all enabled channels together and clears stale results when the source changes", async () => {
        const source = createDefaultSource()
        source.source_config.repo = "owner/project"
        source.release_channels.push({ ...source.release_channels[0], name: "beta", release_channel_key: "second" })
        await edit({ sources: [source] })
        vi.mocked(apiClient.post).mockResolvedValueOnce({ data: { items: [], selected_by_channel: { stable: "v1.0.0" } } })
        fireEvent.click(screen.getByRole("button", { name: "sourcePreview.run" }))
        expect(await screen.findByText("channel.stable · v1.0.0")).toBeVisible()
        expect(screen.getByText("channel.beta · sourcePreview.miss")).toBeVisible()
        expect(apiClient.post).toHaveBeenCalledOnce()
        expect(apiClient.post).toHaveBeenCalledWith("/api/trackers/source-preview", expect.objectContaining({
            sources: [expect.objectContaining({ release_channels: [expect.anything(), expect.anything()] })],
        }))
        fireEvent.change(screen.getByDisplayValue("owner/project"), { target: { value: "owner/other" } })
        expect(screen.queryByText("channel.stable · v1.0.0")).not.toBeInTheDocument()
        expect(api.updateTracker).not.toHaveBeenCalled()
    })

    it.each(["include", "exclude"])("opens the collapsed channel for backend %s errors and accepts server regex syntax", async kind => {
        const source = createDefaultSource()
        source.source_config.repo = "owner/project"
        source.release_channels[0].include_pattern = "(?i)^(?P<version>v[0-9]+)$"
        source.release_channels[0].exclude_pattern = "-rc"
        await edit({ sources: [source] })
        vi.mocked(apiClient.post).mockRejectedValueOnce({ response: { status: 422, data: { code: `invalid_${kind}_pattern` } } })
        save()
        const key = kind === "include" ? "invalidIncludePattern" : "invalidExcludePattern"
        expect(await screen.findByText(`trackers.aggregate.validation.${key}`)).toBeVisible()
        expect(api.updateTracker).not.toHaveBeenCalled()
        expect(screen.getAllByText("ruleTemplates.choose")).toHaveLength(2)
        const input = screen.getByLabelText(`trackers.aggregate.releaseChannels.fields.${kind}Pattern`)
        fireEvent.change(input, { target: { value: "^fixed$" } })
        expect(input).toBeVisible()
        expect(screen.queryByText(`trackers.aggregate.validation.${key}`)).not.toBeInTheDocument()
        vi.mocked(apiClient.post).mockResolvedValueOnce({ data: { results: [] } })
        save()
        await waitFor(() => expect(api.updateTracker).toHaveBeenCalledOnce())
    })
})
