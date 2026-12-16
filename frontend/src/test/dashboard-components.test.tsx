import { describe, expect, it } from "vitest"
import { render, screen } from "@testing-library/react"
import { MemoryRouter } from "react-router"
import { I18nextProvider } from "react-i18next"
import i18n from "@/i18n/config"
import { DashboardHeaderCards } from "@/components/dashboard/DashboardHeaderCards"
import type { ReleaseStats } from "@/api/types"

const stats: ReleaseStats = {
    total_trackers: 12, enabled_trackers: 7, failed_trackers: 0,
    total_executors: 37, enabled_executors: 25, recent_executions: [],
    pending_approvals: 0, needs_attention: 0, failed_executions: 0, processing_failures: 0, running_tasks: 0,
    total_releases: 158, recent_releases: 3, unknown_published: 24,
    latest_update: "2026-09-17T18:00:00Z", daily_stats: [], channel_stats: {}, release_type_stats: {},
}

function renderCards(data?: ReleaseStats) {
    return render(<I18nextProvider i18n={i18n}><MemoryRouter><DashboardHeaderCards stats={data} /></MemoryRouter></I18nextProvider>)
}

describe("DashboardHeaderCards", () => {
    it("renders four linked totals, not the first executor page or empty alerts", () => {
        renderCards(stats)
        expect(screen.getAllByRole("link")).toHaveLength(4)
        expect(screen.getByTestId("kpi-total-trackers")).toHaveTextContent("12")
        expect(screen.getByTestId("kpi-total-releases")).toHaveTextContent("158")
        expect(screen.getByTestId("kpi-recent-releases").closest("a")).toHaveAttribute("href", "/history?recent=true")
        expect(screen.getByTestId("executors-total-count")).toHaveTextContent("37")
        expect(screen.getByTestId("executors-total-count").closest("a")).toHaveTextContent("25")
    })
    it("links only non-empty alerts to their corresponding filters", () => {
        renderCards({ ...stats, failed_trackers: 2, pending_approvals: 1, needs_attention: 3 })
        expect(screen.getAllByRole("link").slice(4).map(link => link.getAttribute("href"))).toEqual([
            "/trackers?failed=true", "/tasks?category=approval", "/tasks?category=attention",
        ])
    })
    it("keeps failures in progress in the unresolved total", () => {
        renderCards({ ...stats, failed_executions: 3, processing_failures: 2 })
        const link = screen.getByRole("link", { name: /未解决的失败|Unresolved failures/ })
        expect(link).toHaveAttribute("href", "/tasks?category=unresolved")
        expect(link).toHaveTextContent(/3.*2/)
    })
    it("renders loading skeletons without reporting empty counts", () => {
        expect(renderCards().container.querySelectorAll(".animate-pulse")).toHaveLength(4)
    })
})
