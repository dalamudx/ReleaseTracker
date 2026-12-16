import { describe, it, expect, vi } from "vitest"
import { fireEvent, render, screen, waitFor } from "@testing-library/react"
import { QueryClient, QueryClientProvider } from "@tanstack/react-query"
import { MemoryRouter } from "react-router"
import HistoryPage from "@/pages/History"
import { useReleaseHistory } from "@/hooks/queries"
import { SHARED_PAGE_SIZE_KEY } from "@/hooks/use-page-size"

vi.mock("react-i18next", async (importOriginal) => ({
  ...await importOriginal<typeof import("react-i18next")>(),
  ...await import("./i18n-mock"),
}))

const mockTrackers = [
  {
    name: "nginx_frontend",
    sources: [
      {
        source_key: "gitea_src",
        source_type: "gitea",
        release_channels: [{ name: "stable", release_channel_key: "repo-stable" }, { name: "prerelease", release_channel_key: "repo-pre" }],
      },
      {
        source_key: "mirror",
        source_type: "github",
        release_channels: [{ name: "stable", release_channel_key: "mirror-stable" }],
      },
    ],
  },
  {
    name: "backend_service",
    sources: [
      {
        source_key: "docker_src",
        source_type: "container",
        release_channels: [{ name: "canary", release_channel_key: "image-canary" }],
      },
    ],
  },
]

const mockReleases = [
  {
    tracker_release_history_id: 101,
    tracker_name: "nginx_frontend",
    tag_name: "v3.6.0-dev",
    version: "3.6.0-dev",
    prerelease: true,
    published_at: "2026-09-20T10:00:00Z",
    primary_source: { source_type: "gitea", source_key: "gitea_src", source_release_history_id: 1 },
    body: "## Changelog\n- Bugfix A !42",
    url: "https://gitea.example.test/team/app/releases/tag/v3.6.0-dev",
  },
  {
    tracker_release_history_id: 102,
    tracker_name: "backend_service",
    tag_name: "1.2.0",
    version: "1.2.0",
    prerelease: false,
    published_at: "2026-09-19T08:00:00Z",
    primary_source: { source_type: "container", source_key: "docker_src", source_release_history_id: 2 },
    body: null,
    url: null,
  },
]

vi.mock("@/hooks/queries", () => ({
  useTrackers: () => ({ data: { items: mockTrackers, total: 2 } }),
  useReleaseHistory: vi.fn(() => ({
    data: { items: mockReleases, total: 32 },
    isLoading: false,
    isFetching: false,
  })),
}))

async function choose(label: string, option: string) {
  fireEvent.keyDown(screen.getByRole("combobox", { name: label }), { key: "ArrowDown" })
  fireEvent.click(await screen.findByRole("option", { name: option }))
}

describe("HistoryPage Filters and UI Interaction", () => {
  it("passes the primary source to release notes when tracker_type is missing", async () => {
    render(
      <QueryClientProvider client={new QueryClient()}>
        <MemoryRouter><HistoryPage /></MemoryRouter>
      </QueryClientProvider>,
    )
    fireEvent.click(screen.getAllByRole("button", { name: "dashboard.recentReleases.viewNotes" })[0])
    expect(await screen.findByRole("link", { name: "!42" })).toHaveAttribute("href", "https://gitea.example.test/team/app/pulls/42")
  })
  it("renders all enriched filter controls and handles reset", () => {
    const queryClient = new QueryClient()
    render(
      <QueryClientProvider client={queryClient}>
        <MemoryRouter><HistoryPage /></MemoryRouter>
      </QueryClientProvider>
    )

    // 搜索框
    expect(screen.getByPlaceholderText("history.searchPlaceholder")).toBeInTheDocument()
    expect(screen.getByRole("combobox", { name: "history.filters.trackerLabel" })).toBeInTheDocument()
    expect(screen.getByRole("combobox", { name: "history.filters.channelTypeLabel" })).toBeInTheDocument()
    expect(screen.getByRole("combobox", { name: "history.filters.typeLabel" })).toBeInTheDocument()
    expect(screen.getByText("history.filters.totalCount:32")).toBeInTheDocument()
    expect(screen.getByTitle("common.refresh")).toBeInTheDocument()

    // 渲染各版本条目
    expect(screen.getByText("nginx_frontend")).toBeInTheDocument()
    expect(screen.getByText("v3.6.0-dev")).toBeInTheDocument()
    expect(screen.getByText("backend_service")).toBeInTheDocument()
    expect(screen.getByText("1.2.0")).toBeInTheDocument()
    const searchInput = screen.getByPlaceholderText("history.searchPlaceholder")
    fireEvent.change(searchInput, { target: { value: "release" } })
    expect(searchInput).toHaveValue("release")
    fireEvent.click(screen.getByRole("button", { name: "history.filters.reset" }))
    expect(searchInput).toHaveValue("")
  })

  it("requests filtered pages with the canonical channel key and resets offsets", async ({ onTestFinished }) => {
    const scroll = Element.prototype.scrollIntoView
    Element.prototype.scrollIntoView = vi.fn()
    const saved = localStorage.getItem(SHARED_PAGE_SIZE_KEY)
    localStorage.setItem(SHARED_PAGE_SIZE_KEY, "20")
    onTestFinished(() => {
      Element.prototype.scrollIntoView = scroll
      if (saved === null) localStorage.removeItem(SHARED_PAGE_SIZE_KEY)
      else localStorage.setItem(SHARED_PAGE_SIZE_KEY, saved)
    })
    render(<QueryClientProvider client={new QueryClient()}><MemoryRouter><HistoryPage /></MemoryRouter></QueryClientProvider>)
    for (const type of ["forgejo", "gitee", "gitcode", "cnb"]) {
      await choose("history.filters.channelTypeLabel", `trackers.aggregate.detail.channelType.${type}`)
      expect(useReleaseHistory).toHaveBeenLastCalledWith(expect.objectContaining({ source_type: type, skip: 0 }))
    }
    const nextPage = () => fireEvent.click(screen.getByRole("button", { name: "pagination.nextPage" }))
    nextPage()
    expect(useReleaseHistory).toHaveBeenLastCalledWith(expect.objectContaining({ skip: 20 }))
    await choose("history.filters.channelTypeLabel", "trackers.aggregate.detail.channelType.gitea")
    expect(useReleaseHistory).toHaveBeenLastCalledWith(expect.objectContaining({ source_type: "gitea", skip: 0 }))
    expect(screen.getByText("history.filters.totalCount:32")).toBeInTheDocument()
    // The API owns filtering and totals, so the page renders its entire result.
    expect(screen.getByText("1.2.0")).toBeInTheDocument()
    await choose("history.filters.trackerLabel", "nginx_frontend")
    await choose("history.filters.channelLabel", "stable (gitea_src)")
    await choose("history.filters.typeLabel", "history.filters.stableOnly")
    nextPage()
    expect(useReleaseHistory).toHaveBeenLastCalledWith({
      tracker: "nginx_frontend", source_type: "gitea", channel: "repo-stable",
      prerelease: false, search: undefined, skip: 20, limit: 20,
    })
    fireEvent.change(screen.getByPlaceholderText("history.searchPlaceholder"), { target: { value: "v2" } })
    await waitFor(() => expect(useReleaseHistory).toHaveBeenLastCalledWith(expect.objectContaining({ search: "v2", skip: 0 })))
    nextPage()
    await choose("pagination.rowsPerPage", "10")
    expect(useReleaseHistory).toHaveBeenLastCalledWith(expect.objectContaining({ limit: 10, skip: 0 }))
    expect(localStorage.getItem(SHARED_PAGE_SIZE_KEY)).toBe("10")
    await choose("history.filters.trackerLabel", "backend_service")
    expect(useReleaseHistory).toHaveBeenLastCalledWith(expect.objectContaining({ tracker: "backend_service", channel: undefined }))
    fireEvent.click(screen.getByRole("button", { name: "history.filters.reset" }))
    expect(useReleaseHistory).toHaveBeenLastCalledWith({
      tracker: undefined, source_type: undefined, channel: undefined, prerelease: undefined,
      search: undefined, skip: 0, limit: 10,
    })
  })
})
