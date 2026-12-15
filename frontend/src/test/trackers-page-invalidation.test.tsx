import { act, fireEvent, render, screen, waitFor } from "@testing-library/react"
import { QueryClient, QueryClientProvider } from "@tanstack/react-query"
import { MemoryRouter } from "react-router"
import { beforeEach, describe, expect, it, vi } from "vitest"

import type { AggregateTracker } from "@/api/types"
import { buildTrackerFormValues, buildTrackerPayload, createDefaultValues, supportsReleaseTypeFilter } from "@/components/trackers/trackerDialogHelpers"
import { formatChannelSummary, getTrackerLastCheck, getTrackerLastVersion } from "@/components/trackers/trackerListHelpers"

const { deleteTrackerMock, checkTrackerMock, toastErrorMock, toastInfoMock, toastLoadingMock, toastSuccessMock, toastWarningMock } = vi.hoisted(() => ({
  deleteTrackerMock: vi.fn(),
  checkTrackerMock: vi.fn(),
  toastErrorMock: vi.fn(),
  toastInfoMock: vi.fn(),
  toastLoadingMock: vi.fn(() => "tracker-check-toast"),
  toastSuccessMock: vi.fn(),
  toastWarningMock: vi.fn(),
}))

const invalidateQueries = vi.fn().mockResolvedValue(undefined)

vi.mock("sonner", () => ({
  toast: {
    error: toastErrorMock,
    info: toastInfoMock,
    loading: toastLoadingMock,
    success: toastSuccessMock,
    warning: toastWarningMock,
  },
}))

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (key: string, options?: { name?: string; operation?: string; executors?: string }) => key === "tasks.submitted" ? `${key}:${options?.name}:${options?.operation}` : options?.executors ? `${key}:${options.executors}` : key,
  }),
}))

vi.mock("@/components/trackers/TrackerDetail", () => ({
  TrackerDetail: ({ refreshKey }: { refreshKey: number }) => <span data-testid="detail-refresh">{refreshKey}</span>,
}))

vi.mock("@/components/trackers/TrackerList", () => ({
  TrackerList: ({ onCheck, onDelete }: { onCheck: (name: string) => void; onDelete: (name: string) => void }) => (
    <><button type="button" onClick={() => onCheck("qa-tracker")}>check tracker</button>
    <button type="button" onClick={() => onDelete("qa-tracker")}>delete tracker</button></>
  ),
}))

vi.mock("@/api/client", () => ({ api: { checkTracker: checkTrackerMock } }))

vi.mock("@/hooks/queries", async (importOriginal) => ({
  ...await importOriginal<typeof import("@/hooks/queries")>(),
  useTrackers: () => ({
    data: { items: [], total: 0 },
    isLoading: false,
  }),
  useDeleteTracker: () => ({
    mutateAsync: deleteTrackerMock,
  }),
}))

const trackerDialogMock = vi.fn()

vi.mock("@/components/trackers/TrackerDialog", () => ({
  TrackerDialog: (props: { onSuccess: (trackerName: string) => Promise<void> }) => {
    trackerDialogMock(props)
    return null
  },
}))

import TrackersPage from "@/pages/Trackers"

describe("TrackersPage tracker invalidation", () => {
  it("identifies every blocking executor instead of reporting a deletion", async () => {
    const warn = vi.spyOn(console, "error").mockImplementation(() => {})
    try {
      deleteTrackerMock.mockRejectedValueOnce({ response: { status: 409, data: { executors: [{ id: 2, name: "chart" }, { id: 4, name: "web" }] } } })
      render(<QueryClientProvider client={new QueryClient()}><MemoryRouter><TrackersPage /></MemoryRouter></QueryClientProvider>)
      fireEvent.click(screen.getByRole("button", { name: "delete tracker" }))
      fireEvent.click(screen.getByRole("button", { name: "common.confirm" }))
      await waitFor(() => expect(toastErrorMock).toHaveBeenCalledWith("tracker.errors.boundSources:chart (#2), web (#4)"))
      expect(toastSuccessMock).not.toHaveBeenCalled()
    } finally { warn.mockRestore() }
  })
  it("identifies the tracker and fetch operation in queued feedback", async () => {
    checkTrackerMock.mockResolvedValue({task_id: 7, status: "queued"})
    const client = new QueryClient()
    const invalidate = vi.spyOn(client, "invalidateQueries")
    render(<QueryClientProvider client={client}><MemoryRouter><TrackersPage /></MemoryRouter></QueryClientProvider>)
    fireEvent.click(screen.getByRole("button", {name: "check tracker"}))
    await waitFor(() => expect(toastInfoMock).toHaveBeenCalledWith("tasks.submitted:qa-tracker:tasks.kind.fetch", {id: "tracker-check-toast"}))
    expect(invalidate.mock.calls.map(([filters]) => filters?.queryKey)).toEqual([["tasks", "page"], ["trackers"]])
    expect(screen.getByTestId("detail-refresh")).toHaveTextContent("0")
    expect(toastSuccessMock).not.toHaveBeenCalled()
  })
  beforeEach(() => {
    invalidateQueries.mockClear()
    trackerDialogMock.mockClear()
    checkTrackerMock.mockReset()
    toastErrorMock.mockReset()
    toastInfoMock.mockReset()
    toastLoadingMock.mockClear()
    toastSuccessMock.mockReset()
    toastWarningMock.mockReset()
    localStorage.clear()
  })

  it("restores and manually resizes the tracker master-detail panes", () => {
    localStorage.setItem("settings.trackers.listWidthPercent", "44")
    const queryClient = new QueryClient()

    render(
      <QueryClientProvider client={queryClient}>
        <MemoryRouter><TrackersPage /></MemoryRouter>
      </QueryClientProvider>,
    )

    const separator = screen.getByRole("separator", { name: "trackers.resizePanels" })
    expect(separator).toHaveAttribute("aria-valuenow", "44")

    const splitPane = separator.parentElement as HTMLDivElement
    vi.spyOn(splitPane, "getBoundingClientRect").mockReturnValue({
      bottom: 600,
      height: 600,
      left: 0,
      right: 1000,
      top: 0,
      width: 1000,
      x: 0,
      y: 0,
      toJSON: () => ({}),
    })
    let pointerCaptured = false
    Object.defineProperties(separator, {
      setPointerCapture: { value: () => { pointerCaptured = true } },
      hasPointerCapture: { value: () => pointerCaptured },
      releasePointerCapture: { value: () => { pointerCaptured = false } },
    })

    fireEvent.pointerDown(separator, { pointerId: 1, clientX: 440 })
    fireEvent.pointerMove(separator, { pointerId: 1, clientX: 500 })
    expect(separator).toHaveAttribute("aria-valuenow", "50")
    fireEvent.pointerUp(separator, { pointerId: 1, clientX: 500 })
    expect(localStorage.getItem("settings.trackers.listWidthPercent")).toBe("50")

    fireEvent.keyDown(separator, { key: "ArrowRight" })
    expect(separator).toHaveAttribute("aria-valuenow", "52")
    expect(localStorage.getItem("settings.trackers.listWidthPercent")).toBe("52")

    fireEvent.doubleClick(separator)
    expect(separator).toHaveAttribute("aria-valuenow", "38")
  })

  it("invalidates the full trackers query family after dialog success", async () => {
    const queryClient = new QueryClient()
    vi.spyOn(queryClient, "invalidateQueries").mockImplementation(invalidateQueries)

    render(
      <QueryClientProvider client={queryClient}>
        <MemoryRouter><TrackersPage /></MemoryRouter>
      </QueryClientProvider>,
    )

    const [{ onSuccess }] = trackerDialogMock.mock.calls.map(([props]) => props)
    await act(async () => {
      await onSuccess("qa-tracker")
    })

    expect(invalidateQueries).toHaveBeenCalledWith({ queryKey: ["trackers"] })
    expect(invalidateQueries).toHaveBeenCalledTimes(1)
    expect(screen.getByTestId("detail-refresh")).toHaveTextContent("0")
  })

  it("invalidates each query family only once for a synchronous check", async () => {
    checkTrackerMock.mockResolvedValue({ manual_check_outcome: "success" })
    const client = new QueryClient()
    const invalidate = vi.spyOn(client, "invalidateQueries")
    render(<QueryClientProvider client={client}><MemoryRouter><TrackersPage /></MemoryRouter></QueryClientProvider>)
    fireEvent.click(screen.getByRole("button", { name: "check tracker" }))
    await waitFor(() => expect(toastSuccessMock).toHaveBeenCalled())
    expect(invalidate.mock.calls.map(([filters]) => filters?.queryKey)).toEqual([
      ["trackers"], ["releases", "history"], ["releases", "latest-current"], ["stats"],
    ])
    expect(screen.getByTestId("detail-refresh")).toHaveTextContent("0")
  })
  it("updates tracker check toast for cooldown skips without showing queued", async () => {
    checkTrackerMock.mockResolvedValue({
      manual_check_outcome: "skipped",
      manual_check_reason: "cooldown",
      error: "Recently checked; skipping duplicate request",
    })
    const queryClient = new QueryClient()

    render(
      <QueryClientProvider client={queryClient}>
        <MemoryRouter><TrackersPage /></MemoryRouter>
      </QueryClientProvider>,
    )

    fireEvent.click(screen.getByRole("button", { name: "check tracker" }))

    expect(toastLoadingMock).toHaveBeenCalledWith("common.checkSubmitting")
    await waitFor(() => {
      expect(toastInfoMock).toHaveBeenCalledWith("common.checkSkippedCooldown", { id: "tracker-check-toast" })
    })
    expect(toastSuccessMock).not.toHaveBeenCalledWith("common.checkQueued")
    expect(toastErrorMock).not.toHaveBeenCalledWith(expect.stringContaining("common.checkFailed"), expect.anything())
  })

  it("builds tracker edit state from redesign sources only", () => {
    const values = buildTrackerFormValues({
      name: "qa-tracker",
      enabled: true,
      description: null,
      changelog_policy: "primary_source",
      primary_changelog_source_key: "repo-source",
      primary_changelog_channel_key: null,
      sources: [
        {
          source_key: "repo-source",
          source_type: "github",
          enabled: true,
          credential_name: null,
          source_config: { repo: "owner/repo", fetch_mode: "graphql_first" },
          release_channels: [
            { release_channel_key: "repo-source-0-stable", name: "stable", type: "release", enabled: true },
          ],
          source_rank: 0,
        },
      ],
      tracker_channels: [],
      interval: 360,
      version_sort_mode: "published_at",
      fetch_limit: 10,
      fetch_timeout: 15,
      fallback_tags: false,
      github_fetch_mode: "rest_first",
      channels: [],
      status: {
        last_check: null,
        last_version: null,
        error: null,
        source_count: 1,
        enabled_source_count: 1,
        source_types: ["github"],
        tracker_channel_count: 0,
        enabled_tracker_channel_count: 0,
        tracker_channel_types: [],
      },
    } as unknown as AggregateTracker)

    expect(values.primary_changelog_source_key).toBe("repo-source")
    expect(values.changelog_policy).toBe("primary_source")
    expect(values.sources).toHaveLength(1)
    expect(values.sources[0]).toMatchObject({
      source_key: "repo-source",
      source_type: "github",
      source_config: { repo: "owner/repo", fetch_mode: "graphql_first" },
      source_rank: 0,
    })
    expect("tracker_channels" in values).toBe(false)
  })

  it("serializes tracker dialog submits as redesign-only source payloads", () => {
    const values = createDefaultValues()
    values.name = "payload-tracker"
    values.sources[0].source_key = "repo-source"
    values.sources[0].source_config.fetch_mode = "graphql_first"

    const payload = buildTrackerPayload(values, "repo-source")

    expect(payload.changelog_policy).toBe("primary_source")
    expect(payload.primary_changelog_source_key).toBe("repo-source")
    expect("primary_changelog_channel_key" in payload).toBe(false)
    expect("tracker_channels" in payload).toBe(false)
    expect(payload.sources).toHaveLength(1)
    expect(payload.sources[0]).toMatchObject({
      source_key: "repo-source",
      source_type: "github",
      source_rank: 0,
      source_config: {
        fetch_mode: "graphql_first",
      },
    })
    expect("channel_key" in payload.sources[0]).toBe(false)
    expect("channel_type" in payload.sources[0]).toBe(false)
    expect("channel_config" in payload.sources[0]).toBe(false)
    expect("channel_rank" in payload.sources[0]).toBe(false)
  })

  it("omits release type filters for container and helm sources", () => {
    const values = createDefaultValues()
    values.name = "non-git-tracker"
    values.sources = [
      {
        source_key: "image",
        source_type: "container",
        enabled: true,
        credential_name: "",
        source_config: { image: "library/sample-web", registry: "" },
        source_rank: 0,
        release_channels: [
          { release_channel_key: "image-0-stable", name: "stable", type: "prerelease", enabled: true },
        ],
      },
      {
        source_key: "chart",
        source_type: "helm",
        enabled: true,
        credential_name: "",
        source_config: { repo: "https://charts.example.com", chart: "app" },
        source_rank: 1,
        release_channels: [
          { release_channel_key: "chart-0-stable", name: "stable", type: "release", enabled: true },
        ],
      },
      {
        source_key: "repo",
        source_type: "github",
        enabled: true,
        credential_name: "",
        source_config: { repo: "owner/repo", fetch_mode: "rest_first" },
        source_rank: 2,
        release_channels: [
          { release_channel_key: "repo-0-canary", name: "canary", type: "prerelease", enabled: true },
        ],
      },
    ]

    const payload = buildTrackerPayload(values, "repo")

    expect(supportsReleaseTypeFilter("container")).toBe(false)
    expect(supportsReleaseTypeFilter("helm")).toBe(false)
    expect(supportsReleaseTypeFilter("github")).toBe(true)
    expect(payload.sources[0].release_channels[0].type).toBeNull()
    expect(payload.sources[1].release_channels[0].type).toBeNull()
    expect(payload.sources[2].release_channels[0].type).toBe("prerelease")
  })

  it("formats tracker source badges from redesign status and source fields without legacy arrays", () => {
    expect(formatChannelSummary({
      name: "qa-tracker",
      enabled: true,
      description: null,
      changelog_policy: "primary_source",
      primary_changelog_source_key: "repo-source",
      primary_changelog_channel_key: null,
      sources: [
        {
          source_key: "repo-source",
          source_type: "github",
          enabled: true,
          credential_name: null,
          source_config: { repo: "owner/repo" },
          release_channels: [],
          source_rank: 0,
        },
      ],
      tracker_channels: undefined as never,
      interval: 360,
      version_sort_mode: "published_at",
      fetch_limit: 10,
      fetch_timeout: 15,
      fallback_tags: false,
      github_fetch_mode: "rest_first",
      channels: [],
      status: {
        last_check: null,
        last_version: null,
        error: null,
        source_count: 1,
        enabled_source_count: 1,
        source_types: ["github"],
        tracker_channel_count: undefined as never,
        enabled_tracker_channel_count: undefined as never,
        tracker_channel_types: undefined as never,
      },
    } as unknown as AggregateTracker)).toEqual(["github"])
  })

  it("reads latest version and last check from redesign status fields", () => {
    const tracker = {
      name: "qa-tracker",
      enabled: true,
      description: null,
      changelog_policy: "primary_source",
      primary_changelog_source_key: "repo-source",
      sources: [],
      interval: 360,
      version_sort_mode: "published_at",
      fetch_limit: 10,
      fetch_timeout: 15,
      fallback_tags: false,
      github_fetch_mode: "rest_first",
      channels: [],
      status: {
        last_check: "2026-04-22T12:00:00Z",
        last_version: "1.2.3",
        error: null,
        source_count: 0,
        enabled_source_count: 0,
        source_types: [],
      },
      last_check: null,
      last_version: null,
      error: null,
    } as unknown as AggregateTracker

    expect(getTrackerLastVersion(tracker)).toBe("1.2.3")
    expect(getTrackerLastCheck(tracker)).toBe("2026-04-22T12:00:00Z")
  })
})
