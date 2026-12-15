import { fireEvent, render, screen, waitFor } from "@testing-library/react"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"
import { api, apiClient } from "@/api/client"
import { TrackerDialog } from "@/components/trackers/TrackerDialog"
import { createDefaultSource, createDefaultValues, type TrackerFormValues } from "@/components/trackers/trackerDialogHelpers"

vi.mock("@/api/client", () => ({
    apiClient: { post: vi.fn() },
    api: { getCredentials: vi.fn(), getTrackerConfig: vi.fn(), updateTracker: vi.fn() },
}))
vi.mock("react-i18next", () => {
    const t = (key: string) => key
    return { useTranslation: () => ({ t }) }
})

beforeEach(() => {
    Object.defineProperty(HTMLElement.prototype, "scrollIntoView", { configurable: true, value: vi.fn() })
    vi.stubGlobal("ResizeObserver", class { observe = vi.fn(); unobserve = vi.fn(); disconnect = vi.fn() })
    vi.mocked(api.getCredentials).mockResolvedValue({ items: [], total: 0 })
})
afterEach(() => {
    vi.unstubAllGlobals()
    Reflect.deleteProperty(HTMLElement.prototype, "scrollIntoView")
})

async function edit(config: Partial<TrackerFormValues> = {}) {
    const values = createDefaultValues()
    values.sources[0].source_config.repo = "owner/project"
    vi.mocked(api.getTrackerConfig).mockResolvedValue({ ...values, name: "demo", ...config } as unknown as Awaited<ReturnType<typeof api.getTrackerConfig>>)
    render(<TrackerDialog open trackerName="demo" onOpenChange={vi.fn()} onSuccess={vi.fn()} />)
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
    it("keeps a saved non-Git primary, protects saved keys and lets users select a different enabled source", async () => {
        const repo = createDefaultSource()
        repo.source_config.repo = "owner/project"
        const image = createDefaultSource(1)
        image.source_type = "container"
        image.source_config = { image: "team/app", registry: "ghcr.io" }
        await edit({ sources: [repo, image], primary_changelog_source_key: image.source_key })
        expect(screen.getByDisplayValue("source-2")).toHaveAttribute("readonly")
        const primary = "trackers.aggregate.fields.primarySource"
        expect(screen.getByRole("combobox", { name: primary })).toHaveTextContent("ghcr.io/team/app")
        save()
        await waitFor(() => expect(api.updateTracker).toHaveBeenCalledWith("demo", expect.objectContaining({ primary_changelog_source_key: "source-2" })))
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
        expect(screen.getByRole("switch", { name: "tracker.fields.fallbackTags" })).toBeChecked()
        save()
        expect(await screen.findByText("trackerConfig.graphqlCredential")).toBeVisible()
        expect(api.updateTracker).not.toHaveBeenCalled()
        await select("trackers.aggregate.fields.sourceType", "trackers.aggregate.detail.channelType.gitlab")
        expect(screen.getByDisplayValue("https://gitlab.com")).toBeVisible()
        fireEvent.paste(screen.getByLabelText("tracker.fields.projectId"), { clipboardData: { getData: () => "https://git.example.org/a/team/app.git" } })
        fireEvent.click(screen.getByRole("switch", { name: "tracker.fields.fallbackTags" }))
        save()
        await waitFor(() => expect(api.updateTracker).toHaveBeenCalledOnce())
        expect(vi.mocked(api.updateTracker).mock.calls[0][1].sources[0].source_config).toEqual({ project: "a/team/app", instance: "https://git.example.org", fallback_tags: false })
    })

    it("requires a decision on pasted tags and only applies the selected channel's exact rule", async () => {
        await edit()
        await select("trackers.aggregate.fields.sourceType", "trackers.aggregate.detail.channelType.container")
        expect(screen.queryByText("tracker.fields.fallbackTags")).not.toBeInTheDocument()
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
        expect(apiClient.post).toHaveBeenCalledWith("/api/rule-templates/test", { include_pattern: "^v1\\.2$", exclude_pattern: "", samples: [] })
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
        expect(screen.getByText("ruleTemplates.choose")).toBeVisible()
        vi.mocked(apiClient.post).mockResolvedValueOnce({ data: { results: [] } })
        save()
        await waitFor(() => expect(api.updateTracker).toHaveBeenCalledOnce())
    })
})
