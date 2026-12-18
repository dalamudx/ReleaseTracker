import { beforeEach, describe, expect, it, vi } from "vitest"
import { fireEvent, render, screen, waitFor } from "@testing-library/react"
import { MemoryRouter } from "react-router"
import { focusManager, QueryClient, QueryClientProvider, QueryObserver } from "@tanstack/react-query"
import { AxiosError } from "axios"
import { taskPageOptions } from "@/hooks/task-queries"
import { api } from "@/api/client"
import i18n from "@/i18n/config"
import TasksPage from "@/pages/Tasks"
import { TaskNotificationPopover } from "@/components/layout/TaskNotificationPopover"
import { SHARED_PAGE_SIZE_KEY } from "@/hooks/use-page-size"
import type { QueueTask } from "@/api/task-types"

vi.mock("@/api/client", async () => {
    const { createTaskApiMock } = await import("./api-mock")
    return { api: createTaskApiMock() }
})

function task(state: QueueTask["state"], kind: QueueTask["kind"] = "fetch"): QueueTask {
    return { id: 17, kind, state, target_label: "nginx-test", attempts: 1, max_retries: 3, due_at: 1789705000, created_at: 1789704900, updated_at: 1789705000, error_code: null, message: null, result: {}, target: {} }
}
function show() {
    const client = new QueryClient({ defaultOptions: { queries: { retry: false, refetchInterval: false } } })
    return render(<QueryClientProvider client={client}><MemoryRouter><TasksPage /></MemoryRouter></QueryClientProvider>)
}
beforeEach(async () => {
    vi.clearAllMocks()
    localStorage.clear()
    // clearAllMocks keeps per-test implementations, so restore the row-only bridge every time.
    vi.mocked(api.getTaskPage).mockImplementation(async params => {
        const items = await api.getTasks(params as Parameters<typeof api.getTasks>[0])
        return { items, total: items.length }
    })
    await i18n.changeLanguage("zh")
})

describe("persistent task queue", () => {
    it.each(["zh", "en"])("separates precheck retries from deployment attempts (%s)", async language => {
        await i18n.changeLanguage(language)
        const queued = { ...task("queued", "deploy"), attempts: 0, error_code: "admission_evidence_unavailable", result: { admission_evidence_failures: 9, admission_reason: "ssh_authentication_or_connection_failed" } }
        vi.mocked(api.getTasks).mockResolvedValue([queued])
        vi.mocked(api.getTask).mockResolvedValue(queued)
        show()
        const reason = i18n.t("tasks.errors.ssh_authentication_or_connection_failed")
        const summary = i18n.t("tasks.precheck", { count: 9, reason })
        expect(await screen.findByText(summary)).toBeVisible()
        expect(screen.getByTestId("task-summary-time")).toHaveTextContent(language === "zh" ? "下次检查" : "Next check")
        expect(screen.queryByTestId("task-summary-attempts")).toBeNull()
        fireEvent.click(screen.getByRole("button", { name: /#17/ }))
        expect(await screen.findByText(summary)).toBeVisible()
        expect(screen.queryByText(i18n.t("tasks.errors.admission_evidence_unavailable"))).toBeNull()
    })

    it("does not ask to verify a remote write after a blocked precheck", async () => {
        const blocked = { ...task("needs_attention", "deploy"), attempts: 0, error_code: "ssh_host_key_unverified", result: { admission_evidence_failures: 1, admission_reason: "ssh_host_key_unverified" } }
        vi.mocked(api.getTasks).mockResolvedValue([blocked])
        vi.mocked(api.getTask).mockResolvedValue(blocked)
        show()
        fireEvent.click(await screen.findByRole("button", { name: "任务 #17 详情" }))
        expect(await screen.findByText(/SSH 主机密钥/)).toBeVisible()
        expect(screen.queryByText(i18n.t("tasks.attention"))).toBeNull()
        fireEvent.click(screen.getByRole("button", { name: "结束任务" }))
        expect(screen.getByText(/部署未开始/)).toBeVisible()
    })

    it("hides a cancelled task's previous precheck error even in old responses", async () => {
        const cancelled = { ...task("cancelled", "deploy"), attempts: 0, error_code: "admission_evidence_unavailable", result: { admission_evidence_failures: 9 } }
        vi.mocked(api.getTasks).mockResolvedValue([cancelled])
        vi.mocked(api.getTask).mockResolvedValue(cancelled)
        show()
        fireEvent.click(await screen.findByRole("button", { name: "任务 #17 详情" }))
        expect(screen.queryByText(/预检失败|部署前无法检查目标|下次检查/)).toBeNull()
    })
    it.each(["zh", "en"])("explains a rejected deployment redirect without a raw error code (%s)", async language => {
        await i18n.changeLanguage(language)
        vi.mocked(api.getTasks).mockResolvedValue([{ ...task("failed", "deploy"), error_code: "upstream_http_302" }])
        show()
        expect(await screen.findByText(`HTTP 302 · ${i18n.t("tasks.errors.source_redirect_rejected")}`)).toBeVisible()
        expect(screen.queryByText("upstream_http_302")).not.toBeInTheDocument()
    })

    it("confirms an alert independently of unblocking and keeps the original failure and note", async () => {
        const failed: QueueTask = { ...task("failed", "deploy"), failure_status: "processing", message: "nginx timeout" }
        const resolved = { ...failed, failure_status: undefined, result: { failure_resolution: { actor: "operator", at: failed.updated_at, note: "Verified nginx" } } }
        vi.mocked(api.getTasks).mockResolvedValueOnce([failed]).mockResolvedValue([resolved])
        vi.mocked(api.getTask).mockResolvedValueOnce(failed).mockResolvedValue(resolved)
        vi.mocked(api.resolveFailure).mockResolvedValue({ status: "resolved" })
        show()
        expect(await screen.findByText("处理中")).toBeVisible()
        fireEvent.click(screen.getByRole("button", { name: "任务 #17 详情" }))
        const open = await screen.findByRole("button", { name: "标记为已解决" })
        fireEvent.click(open)
        fireEvent.click(screen.getByRole("button", { name: "取消" }))
        expect(api.resolveFailure).not.toHaveBeenCalled()
        fireEvent.click(open)
        fireEvent.change(screen.getByRole("textbox", { name: /处理备注/ }), { target: { value: " Verified nginx " } })
        fireEvent.click(screen.getByRole("button", { name: "标记为已解决" }))
        await waitFor(() => expect(api.resolveFailure).toHaveBeenCalledWith(17, "Verified nginx"))
        expect(api.resolveTask).not.toHaveBeenCalled()
        expect(await screen.findByText("Verified nginx")).toBeVisible()
        expect(screen.getByText(/operator .*将告警标记为已解决/)).toBeVisible()
        expect(screen.getByText("nginx timeout")).toBeVisible()
        expect(screen.queryByRole("button", { name: "标记为已解决" })).not.toBeInTheDocument()
    })
    it("shares one poll, slows down when idle, pauses when hidden and stops on permission denial", async () => {
        vi.useFakeTimers()
        const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
        vi.mocked(api.getTasks).mockResolvedValueOnce([]).mockResolvedValueOnce([task("running")])
            .mockRejectedValueOnce(Object.assign(new AxiosError(), { response: { status: 403 } }))
        const unsubscribers = [1, 2].map(() => new QueryObserver(client, taskPageOptions()).subscribe(() => {}))
        try {
            await vi.advanceTimersByTimeAsync(29_999)
            expect(api.getTaskPage).toHaveBeenCalledTimes(1)
            await vi.advanceTimersByTimeAsync(1)
            expect(api.getTaskPage).toHaveBeenCalledTimes(2)
            focusManager.setFocused(false)
            await vi.advanceTimersByTimeAsync(10_000)
            expect(api.getTaskPage).toHaveBeenCalledTimes(2)
            focusManager.setFocused(true)
            await vi.advanceTimersByTimeAsync(5_000)
            expect(api.getTaskPage).toHaveBeenCalledTimes(3)
            await vi.advanceTimersByTimeAsync(60_000)
            expect(api.getTaskPage).toHaveBeenCalledTimes(3)
        } finally {
            unsubscribers.forEach(unsubscribe => unsubscribe())
            client.clear()
            focusManager.setFocused(undefined)
            vi.useRealTimers()
        }
    })
    it.each([[50, 1], [10, 2]])("shares notification data only with the matching first page (limit %i)", async (limit, calls) => {
        localStorage.setItem(SHARED_PAGE_SIZE_KEY, String(limit))
        vi.mocked(api.getTasks).mockResolvedValue([task("succeeded")])
        const cache = new QueryClient()
        const view = (showQueue: boolean) => (
            <QueryClientProvider client={cache}>
                <MemoryRouter><TaskNotificationPopover />{showQueue && <TasksPage />}</MemoryRouter>
            </QueryClientProvider>
        )
        const { rerender } = render(view(false))
        await waitFor(() => expect(cache.isFetching()).toBe(0))
        rerender(view(true))
        expect(await screen.findByText("nginx-test")).toBeVisible()
        expect(api.getTaskPage).toHaveBeenCalledTimes(calls)
    })
    it.each(["zh", "en"])("confirms the original deployment, refreshes priority and records the requester (%s)", async language => {
        await i18n.changeLanguage(language)
        const queued = { ...task("queued", "deploy"), attempts: 0, can_run_now: true, error_code: "maintenance_window" }
        const accepted = { ...queued, can_run_now: false, error_code: null, run_now_requested_at: queued.updated_at, run_now_requested_by: "operator" }
        vi.mocked(api.getTasks).mockResolvedValueOnce([queued]).mockResolvedValue([accepted])
        vi.mocked(api.getTask).mockResolvedValue(accepted)
        vi.mocked(api.runTaskNow).mockResolvedValue({ task_id: queued.id, status: "queued" })
        show()
        fireEvent.click(await screen.findByRole("button", { name: i18n.t("tasks.details", { id: queued.id }) }))
        const run = screen.getByRole("button", { name: i18n.t("tasks.runNow") })
        fireEvent.click(run)
        expect(screen.getByRole("alertdialog")).toHaveTextContent(queued.target_label)
        expect(api.runTaskNow).not.toHaveBeenCalled()
        fireEvent.click(screen.getByRole("button", { name: i18n.t("tasks.runNowConfirm") }))
        expect(await screen.findByText(i18n.t("tasks.runNowPriority"))).toBeVisible()
        expect(api.runTaskNow).toHaveBeenCalledExactlyOnceWith(17)
        expect(screen.getByText(/operator/)).toBeVisible()
        expect(screen.queryByRole("button", { name: i18n.t("tasks.runNow") })).not.toBeInTheDocument()
    })
    it("pages through the server total without clearing or changing queue entries", async () => {
        // A small page keeps the render cheap; the paging logic is the same at any size.
        localStorage.setItem(SHARED_PAGE_SIZE_KEY, "10")
        const tasks = Array.from({ length: 25 }, (_, i) => ({ ...task("succeeded"), id: 25 - i, target_label: `page-${25 - i}` }))
        vi.mocked(api.getTaskPage).mockImplementation(async params => ({ items: tasks.slice(params.offset, params.offset + params.limit), total: tasks.length }))
        show()
        await screen.findByText("page-25")
        expect(screen.getByText(i18n.t("pagination.totalItems", { count: 25 }))).toBeInTheDocument()
        expect(screen.getByLabelText(i18n.t("pagination.pageOf", { page: 1, total: 3 }))).toBeInTheDocument()
        fireEvent.click(screen.getByRole("button", { name: i18n.t("pagination.lastPage") }))
        await screen.findByText("page-5")
        expect(screen.getByRole("button", { name: i18n.t("pagination.nextPage") })).toBeDisabled()
        fireEvent.click(screen.getByRole("button", { name: i18n.t("pagination.previousPage") }))
        expect(await screen.findByText("page-15")).toBeInTheDocument()
        expect(api.getTaskPage).toHaveBeenLastCalledWith(expect.objectContaining({ category: undefined, kind: undefined, offset: 10, limit: 10 }), expect.any(AbortSignal))
        expect(api.clearFinishedTasks).not.toHaveBeenCalled()
    })

    it("separates baseline drift from proposed image changes and omits unknown running digests", async () => {
        const pending = { ...task("queued", "deploy"), approval_pending: true, attempts: 0 }
        vi.mocked(api.getTasks).mockResolvedValue([pending])
        vi.mocked(api.getTask).mockResolvedValue(pending)
        vi.mocked(api.getDeploymentPlan).mockResolvedValue({
            id: 9, task_id: 17, fingerprint: "review", state: "pending", reason: "configuration_drift", expires_at: 1789706800,
            summary: {
                baseline_task_id: 12,
                configuration_diff: { scope: "workload_spec", lines: [], truncated: false },
                same_tag_updates: [
                    { service: "web", tag: "1.2.6", current_digest: `sha256:${"a".repeat(64)}`, target_digest: `sha256:${"b".repeat(64)}` },
                    { service: "api", tag: "stable", target_digest: `sha256:${"c".repeat(64)}` },
                ],
            },
        })
        show()
        fireEvent.click(await screen.findByRole("button", { name: i18n.t("tasks.details", { id: 17 }) }))
        expect(await screen.findByText(i18n.t("tasks.reasonConfigurationDrift"))).toBeVisible()
        expect(screen.getByText(i18n.t("tasks.baselineTask", { id: 12 }))).toBeVisible()
        expect(screen.getByText("web").parentElement).toHaveTextContent("aaaaaaaaaaaa → bbbbbbbbbbbb")
        expect(screen.getByText("api").parentElement).toHaveTextContent(`${i18n.t("tasks.targetDigest")} cccccccccccc`)
        expect(screen.queryByText(i18n.t("tasks.diffNoChanges"))).not.toBeInTheDocument()
    })

    it("shows changed-only update diff and refreshes live review without a popup", async () => {
        const pending = { ...task("queued", "deploy"), approval_pending: true }
        vi.mocked(api.getTasks).mockResolvedValue([pending])
        vi.mocked(api.getTask).mockResolvedValue(pending)
        const plan = { id:9, task_id:17, fingerprint:"full-config-review", state:"pending", reason:"manual_update_review", expires_at:1789706800, summary:{configuration_diff:{scope:"container_configuration",truncated:false,pins_observed_addresses:true,lines:[{operation:"-" as const,path:"/create_config/image",value:'"nginx:old"',redacted:false},{operation:"+" as const,path:"/create_config/image",value:'"nginx:stable@sha256:123"',redacted:false}]}} }
        vi.mocked(api.getDeploymentPlan).mockResolvedValue(plan)
        show()
        await screen.findByText("nginx-test")
        fireEvent.click(screen.getByRole("button",{name:i18n.t("tasks.details",{id:17})}))
        expect(await screen.findByTestId("deployment-configuration-diff")).toHaveTextContent("nginx:stable@sha256:123")
        expect(screen.getByRole("heading", { name: i18n.t("tasks.reasonManualUpdate") })).toBeVisible()
        expect(screen.queryByRole("dialog")).not.toBeInTheDocument()
        expect(screen.getByText(i18n.t("tasks.diffLegend"))).not.toBeVisible()
        expect(screen.getByText(i18n.t("tasks.pinsObservedAddresses"))).toBeVisible()
        expect(screen.getByText(i18n.t("tasks.planNoData"))).toBeVisible()
        fireEvent.click(screen.getByText(i18n.t("tasks.planDetails")))
        expect(screen.getByText(i18n.t("tasks.diffLegend"))).toBeVisible()
        expect(screen.getByText(/full-config-review/)).toBeVisible()
        vi.mocked(api.getDeploymentPlan).mockResolvedValue({...plan,summary:{configuration_diff:{...plan.summary.configuration_diff,lines:[]}}})
        fireEvent.click(screen.getByRole("button",{name:i18n.t("tasks.refreshPlan")}))
        await waitFor(()=>expect(api.getDeploymentPlan).toHaveBeenCalledWith(17,true))
        expect(await screen.findByText(i18n.t("tasks.diffNoChanges"))).toBeVisible()
        expect(screen.queryByText(i18n.t("tasks.diffLegend"))).not.toBeInTheDocument()
        vi.mocked(api.getDeploymentPlan).mockResolvedValue({...plan,summary:{configuration_diff:{...plan.summary.configuration_diff,truncated:true}}})
        fireEvent.click(screen.getByRole("button",{name:i18n.t("tasks.refreshPlan")}))
        expect(await screen.findByText(i18n.t("tasks.diffIncomplete"))).toBeVisible()
        expect(screen.getByRole("button",{name:i18n.t("tasks.approvePlan")})).toBeDisabled()
    })

    it("shows a retryable load failure instead of an empty queue", async () => {
        vi.mocked(api.getTasks)
            .mockRejectedValueOnce(new Error("temporarily unavailable"))
            .mockResolvedValueOnce([])
        show()

        expect(await screen.findByRole("alert")).toHaveTextContent(i18n.t("common.loadFailedTitle"))
        fireEvent.click(screen.getByRole("button", { name: i18n.t("common.retry") }))
        await waitFor(() => expect(api.getTasks).toHaveBeenCalledTimes(2))
        expect(await screen.findByText(i18n.t("tasks.empty"))).toBeVisible()
    })

    it("loads and enables the deployment plan for an unmanaged task", async () => {
        const pending = { ...task("queued", "deploy"), approval_pending: true }
        vi.mocked(api.getTasks).mockResolvedValue([pending])
        vi.mocked(api.getTask).mockResolvedValue(pending)
        vi.mocked(api.getDeploymentPlan).mockResolvedValue({ id: 9, task_id: 17, fingerprint: "plan-fingerprint", state: "pending", reason: "unmanaged", expires_at: 1789706800, summary: {} })
        vi.mocked(api.approveDeployment).mockResolvedValue({ task_id: 17, status: "queued" })
        show()
        await screen.findByText("nginx-test")
        fireEvent.click(screen.getByRole("button", { name: i18n.t("tasks.details", { id: 17 }) }))
        expect(await screen.findByRole("heading", { name: i18n.t("tasks.reasonUnmanaged") })).toBeVisible()
        const refresh = screen.getByRole("button", { name: i18n.t("tasks.refreshPlan") })
        const approve = screen.getByRole("button", { name: i18n.t("tasks.approvePlan") })
        await waitFor(() => {
            expect(refresh).toBeEnabled()
            expect(approve).toBeEnabled()
            expect(screen.getByText(/plan-fingerprint/)).not.toBeVisible()
        })
        expect(api.getDeploymentPlan).toHaveBeenCalledWith(17)
    })

    it("explains version-limited deployment approval", async () => {
        const pending = { ...task("queued", "deploy"), approval_pending: true }
        vi.mocked(api.getTasks).mockResolvedValue([pending])
        vi.mocked(api.getTask).mockResolvedValue(pending)
        vi.mocked(api.getDeploymentPlan).mockResolvedValue({id:9, task_id:17, fingerprint:"policy-plan", state:"pending", reason:"version_policy_requires_approval", expires_at:1789706800, summary:{}})
        show()
        await screen.findByText("nginx-test")
        fireEvent.click(screen.getByRole("button", {name:i18n.t("tasks.details", {id:17})}))
        expect(await screen.findByText(i18n.t("versionPolicy:approval"))).toBeVisible()
    })

    it("keeps downgrade warnings visible during initial onboarding", async () => {
        const pending = { ...task("awaiting_approval", "deploy"), approval_pending: true, error_code: "version_downgrade_requires_approval" }
        vi.mocked(api.getTasks).mockResolvedValue([pending])
        vi.mocked(api.getTask).mockResolvedValue(pending)
        vi.mocked(api.getDeploymentPlan).mockResolvedValue({ id: 9, task_id: 17, fingerprint: "downgrade", state: "pending", reason: "initial_management", expires_at: 1789706800, summary: { version_policy_reason: "version_downgrade_requires_approval" } })
        show()
        await screen.findByText("nginx-test")
        fireEvent.click(screen.getByRole("button", { name: i18n.t("tasks.details", { id: 17 }) }))
        expect(await screen.findByText(i18n.t("versionPolicy:downgrade"))).toBeVisible()
        expect(screen.queryByText(i18n.t("tasks.errors.other"))).not.toBeInTheDocument()
    })

    it("shows a maintenance-window wait as scheduled rather than as an error", async () => {
        const waiting = { ...task("queued", "deploy"), error_code: "maintenance_window" }
        vi.mocked(api.getTasks).mockResolvedValue([waiting])
        vi.mocked(api.getTask).mockResolvedValue(waiting)
        show()
        await screen.findByText("nginx-test")
        expect(screen.getByTestId("task-summary-state")).toHaveTextContent(i18n.t("tasks.errors.maintenance_window"))
        fireEvent.click(screen.getByRole("button", { name: i18n.t("tasks.details", { id: 17 }) }))
        const reason = await screen.findByText(new RegExp(i18n.t("tasks.errors.maintenance_window") + " · "))
        expect(reason).not.toHaveClass("text-destructive")
    })

    it("explains a blocked plan instead of offering an approval that cannot succeed", async () => {
        const pending = { ...task("awaiting_approval", "deploy"), approval_pending: true }
        vi.mocked(api.getTasks).mockResolvedValue([pending])
        vi.mocked(api.getTask).mockResolvedValue(pending)
        vi.mocked(api.getDeploymentPlan).mockResolvedValue({ id: 9, task_id: 17, fingerprint: "blocked", state: "blocked", reason: "target_already_owned", expires_at: 1789706800, summary: {} })
        show()
        await screen.findByText("nginx-test")
        fireEvent.click(screen.getByRole("button", { name: i18n.t("tasks.details", { id: 17 }) }))
        expect(await screen.findByRole("alert")).toHaveTextContent(i18n.t("tasks.planBlockedHelp"))
        expect(screen.getByRole("heading", { name: i18n.t("tasks.approvalConflict") })).toBeVisible()
        expect(screen.queryByText(/target_already_owned/)).not.toBeInTheDocument()
        expect(screen.queryByRole("button", { name: i18n.t("tasks.approvePlan") })).not.toBeInTheDocument()
        vi.mocked(api.cancelTask).mockResolvedValue({ cancelled: true } as never)
        const cancel = screen.getByRole("button", { name: i18n.t("common.cancel") })
        expect(cancel).toBeEnabled()
        fireEvent.click(cancel)
        await waitFor(() => expect(api.cancelTask).toHaveBeenCalledWith(17))
    })
    it.each(["zh", "en"])("explains a missing image only once without upstream text (%s)", async (language) => {
        await i18n.changeLanguage(language)
        const code = "registry_repository_not_found"
        const failed = { ...task("failed"), error_code: code }
        vi.mocked(api.getTasks).mockResolvedValue([failed])
        vi.mocked(api.getTask).mockResolvedValue({ ...failed, attempt_history: [{ id: 1, attempt: 1, state: "failed", error_code: code, started_at: failed.created_at, finished_at: failed.updated_at }] })
        show()
        await screen.findByText("nginx-test")
        fireEvent.click(screen.getByRole("button", { name: i18n.t("tasks.details", { id: 17 }) }))
        fireEvent.click(await screen.findByText(i18n.t("tasks.timeline")))
        expect(screen.getAllByText(i18n.t(`tasks.errors.${code}`))).toHaveLength(1)
        expect(screen.queryByText(code)).not.toBeInTheDocument()
        expect(screen.queryByText(i18n.t("tasks.errors.security_validation_failed"))).not.toBeInTheDocument()
    })

    it("shows readiness wait while task remains running", async () => {
        const active = task("running", "deploy")
        active.result = { phase: "health_checking", health_check: { outcome: "pending", elapsed_seconds: 25, services: [{ service: "service-a", status: "pending", method: "native" }] } }
        vi.mocked(api.getTasks).mockResolvedValue([active])
        show()
        await screen.findByText("nginx-test")
        expect(screen.getByTestId("task-summary-state")).toHaveTextContent("等待就绪")
        expect(screen.getByRole("status")).toHaveTextContent("service-a")
    })
    it("shows only the relevant upstream message for each fetch attempt", async () => {
        const code = "github_repository_not_found"
        const result = (message: string) => ({ source_failures: [{ source_id: 1, source_key: "github", code, upstream: { status: 200, code: "NOT_FOUND", message } }] })
        const failed = { ...task("failed"), attempts: 2, error_code: code, result: result("Missing cli/cli1") }
        vi.mocked(api.getTasks).mockResolvedValue([failed])
        vi.mocked(api.getTask).mockResolvedValue({ ...failed, attempt_history: [1, 2].map(attempt => ({
            id: attempt, attempt, state: "failed", error_code: code, started_at: failed.created_at, finished_at: failed.updated_at,
            result: attempt === 1 ? result("Previous failure") : failed.result,
        })) })
        show()
        await screen.findByText("nginx-test")
        expect(screen.getByTestId("task-summary-note")).toHaveTextContent("Missing cli/cli1")
        fireEvent.click(screen.getByRole("button", { name: i18n.t("tasks.details", { id: 17 }) }))
        const history = await screen.findByText(i18n.t("tasks.timeline"))
        expect(screen.queryByTestId("task-summary-note")).not.toBeInTheDocument()
        expect(screen.getByText("Missing cli/cli1")).toBeVisible()
        expect(screen.getByText("Previous failure")).not.toBeVisible()
        expect(screen.queryByText(i18n.t(`tasks.errors.${code}`))).not.toBeInTheDocument()
        expect(screen.queryByText("github")).not.toBeInTheDocument()
        fireEvent.click(history)
        expect(screen.getByText("Previous failure")).toBeVisible()
        expect(screen.getAllByText("Missing cli/cli1")).toHaveLength(1)
    })

    it("identifies each failed source and uses the local reason only when upstream text is missing", async () => {
        const code = "github_repository_not_found"
        const failed = { ...task("failed"), error_code: code, result: { source_failures: [
            { source_id: 1, source_key: "primary", code, upstream: { message: "Missing cli/cli1" } },
            { source_id: 2, source_key: "mirror", code: "upstream_timeout" },
        ] } }
        vi.mocked(api.getTasks).mockResolvedValue([failed])
        vi.mocked(api.getTask).mockResolvedValue(failed)
        show()
        fireEvent.click(await screen.findByRole("button", { name: i18n.t("tasks.details", { id: 17 }) }))
        expect(await screen.findByText("primary")).toBeVisible()
        expect(screen.getByText("Missing cli/cli1")).toBeVisible()
        expect(screen.getByText("mirror")).toBeVisible()
        expect(screen.getByText(i18n.t("tasks.errors.upstream_timeout"))).toBeVisible()
        expect(screen.queryByText(i18n.t(`tasks.errors.${code}`))).not.toBeInTheDocument()
    })

    it("does not present a previous response as a current error after recovery", async () => {
        const result = { source_failures: [{ source_id: 1, code: "upstream_http_503", upstream: { status: 503, message: "Temporarily unavailable" } }] }
        const done = { ...task("succeeded"), result }
        vi.mocked(api.getTasks).mockResolvedValue([done])
        vi.mocked(api.getTask).mockResolvedValue({ ...done, attempt_history: [{
            id: 1, attempt: 1, state: "retry_wait", error_code: "upstream_http_503", started_at: done.created_at, finished_at: done.updated_at, result,
        }] })
        show()
        await screen.findByText("nginx-test")
        fireEvent.click(screen.getByRole("button", { name: i18n.t("tasks.details", { id: 17 }) }))
        fireEvent.click(await screen.findByText(i18n.t("tasks.timeline")))
        const message = screen.getByText("Temporarily unavailable")
        expect(message).toBeVisible()
        expect(message.closest("li")).toHaveTextContent("HTTP 503")
        expect(screen.queryByText(i18n.t("tasks.errors.upstream_http_5xx"))).not.toBeInTheDocument()
    })

    it("prioritizes failed services, expands the rest and copies the visible deployment error once", async () => {
        const message = i18n.t("tasks.errors.readiness_timeout")
        const services = Array.from({ length: 6 }, (_, i) => ({ service: `web-${i}`, status: "healthy" }))
        services.push({ service: "backend", status: "timeout" })
        const failed: QueueTask = { ...task("failed", "deploy"), error_code: "readiness_timeout", message,
            result: { health_check: { outcome: "timeout", services } } }
        vi.mocked(api.getTasks).mockResolvedValue([failed])
        vi.mocked(api.getTask).mockResolvedValue(failed)
        show()
        fireEvent.click(await screen.findByRole("button", { name: i18n.t("tasks.details", { id: 17 }) }))
        expect(await screen.findByText(i18n.t("tasks.servicesReady", { ready: 6, total: 7 }))).toBeVisible()
        expect(screen.getByText("backend").closest("li")).toBe(screen.getByText("web-0").closest("ul")?.firstElementChild)
        expect(screen.queryByText("web-5")).not.toBeInTheDocument()
        fireEvent.click(screen.getByRole("button", { name: i18n.t("tasks.moreServices", { count: 2 }) }))
        expect(screen.getByText("web-5")).toBeVisible()
        fireEvent.click(screen.getByRole("button", { name: i18n.t("tasks.fewerServices") }))
        expect(screen.queryByText("web-5")).not.toBeInTheDocument()
        expect(screen.getAllByText(message)).toHaveLength(1)
        const writeText = vi.fn().mockResolvedValue(undefined)
        vi.stubGlobal("navigator", { clipboard: { writeText } })
        try {
            fireEvent.click(screen.getByRole("button", { name: i18n.t("tasks.copyError") }))
            expect(writeText).toHaveBeenCalledWith(message)
        } finally {
            vi.unstubAllGlobals()
        }
    })
    it("hides routine 1/1 attempts and healthy readiness details until expanded", async () => {
        const done = {
            ...task("succeeded", "deploy"),
            attempts: 1,
            max_retries: 0,
            result: {
                phase: "completed",
                health_check: {
                    outcome: "healthy" as const,
                    elapsed_seconds: 6,
                    services: [{ service: "jenkins-agent", status: "healthy", method: "runtime_state", message: "Running; no healthcheck configured" }],
                },
            },
        }
        vi.mocked(api.getTasks).mockResolvedValue([done])
        vi.mocked(api.getTask).mockResolvedValue(done)
        show()
        await screen.findByText("nginx-test")
        expect(screen.queryByTestId("task-summary-attempts")).not.toBeInTheDocument()
        expect(screen.queryByTestId("task-summary-note")).not.toBeInTheDocument()
        expect(screen.queryByText("jenkins-agent")).not.toBeInTheDocument()
        fireEvent.click(screen.getByRole("button", { name: i18n.t("tasks.details", { id: 17 }) }))
        expect(await screen.findByText("jenkins-agent")).toBeVisible()
    })

    it("keeps diagnostics in details without fetching every collapsed task", async () => {
        const failed = {...task("failed"), error_code: "upstream_timeout", message: "registry request timed out"}
        vi.mocked(api.getTasks).mockResolvedValue([failed])
        vi.mocked(api.getTask).mockResolvedValue(failed)
        show()
        await screen.findByText("nginx-test")
        expect(screen.getByTestId("task-summary")).toHaveTextContent("失败")
        expect(screen.getByTestId("task-summary-note")).toHaveTextContent(failed.message)
        expect(api.getTask).not.toHaveBeenCalled()
        fireEvent.click(screen.getByRole("button", {name: i18n.t("tasks.details", {id: 17})}))
        expect(await screen.findByText(failed.message)).toBeVisible()
        expect(screen.queryByText(i18n.t("tasks.errors.upstream_timeout"))).not.toBeInTheDocument()
    })

    it("confirms before clearing and refreshes task lists while preserving active tasks", async () => {
        const done = task("succeeded")
        const active = {...task("running"), id: 18, target_label: "active-job"}
        vi.mocked(api.getTasks).mockResolvedValue([done, active])
        vi.mocked(api.clearFinishedTasks).mockImplementation(async () => {
            vi.mocked(api.getTasks).mockResolvedValue([active])
            return {cleared: 1}
        })
        show()
        await screen.findByText("nginx-test")
        fireEvent.click(screen.getByRole("button", {name: i18n.t("tasks.clearFinished")}))
        expect(screen.getByRole("alertdialog")).toBeVisible()
        expect(screen.getByText(i18n.t("tasks.clearDescription"))).toBeVisible()
        expect(api.clearFinishedTasks).not.toHaveBeenCalled()
        fireEvent.click(screen.getByRole("button", {name: i18n.t("common.cancel")}))
        expect(api.clearFinishedTasks).not.toHaveBeenCalled()
        fireEvent.click(screen.getByRole("button", {name: i18n.t("tasks.clearFinished")}))
        fireEvent.click(screen.getByRole("button", {name: i18n.t("tasks.clearConfirm")}))
        await waitFor(() => expect(screen.queryByText("nginx-test")).not.toBeInTheDocument())
        expect(screen.getByText("active-job")).toBeVisible()
        expect(api.clearFinishedTasks).toHaveBeenCalledTimes(1)
    })
    it("keeps the confirmation open and task data intact when clearing fails", async () => {
        vi.mocked(api.getTasks).mockResolvedValue([task("failed")])
        vi.mocked(api.clearFinishedTasks).mockRejectedValue(new Error("unavailable"))
        show()
        await screen.findByText("nginx-test")
        fireEvent.click(screen.getByRole("button", {name: i18n.t("tasks.clearFinished")}))
        fireEvent.click(screen.getByRole("button", {name: i18n.t("tasks.clearConfirm")}))
        await waitFor(() => expect(api.clearFinishedTasks).toHaveBeenCalledTimes(1))
        await waitFor(() => expect(screen.getByRole("button", {name: i18n.t("tasks.clearConfirm")})).toBeEnabled())
        expect(screen.getByRole("alertdialog")).toBeVisible()
        expect(screen.getByText("nginx-test")).toBeVisible()
    })
    it("shows retry attempt, due time and linked source runs without claiming completion", async () => {
        const queued = task("retry_wait")
        vi.mocked(api.getTasks).mockResolvedValue([queued])
        vi.mocked(api.getTask).mockResolvedValue({ ...queued, result: { source_fetch_run_ids: { "2": 88 } }, attempt_history: [{ id: 1, attempt: 1, state: "retry_wait", started_at: 1789704900, finished_at: 1789705000, error_code: "upstream_timeout" }], triggers: [] })
        show()
        expect(await screen.findByText("nginx-test")).toBeVisible()
        expect(screen.getByText("等待重试")).toBeVisible()
        fireEvent.click(screen.getByRole("button", { name: i18n.t("tasks.details", { id: 17 }) }))
        fireEvent.click(await screen.findByText(i18n.t("tasks.timeline")))
        expect(screen.getByText(i18n.t("tasks.sourceRun", { source: "2", run: 88 }))).toBeVisible()
        expect(screen.getByRole("button", { name: i18n.t("common.cancel") })).toBeEnabled()
        expect(screen.queryByRole("button", { name: i18n.t("tasks.retry") })).not.toBeInTheDocument()
    })
    it("does not offer unsafe deployment retries or running cancellation", async () => {
        const deployment = task("needs_attention", "deploy")
        vi.mocked(api.getTasks).mockResolvedValue([deployment])
        vi.mocked(api.getTask).mockResolvedValue(deployment)
        show()
        await screen.findByText("nginx-test")
        fireEvent.click(screen.getByRole("button", { name: i18n.t("tasks.details", { id: 17 }) }))
        expect(screen.getByText(i18n.t("tasks.attention"))).toBeVisible()
        expect(screen.queryByRole("button", { name: i18n.t("common.cancel") })).not.toBeInTheDocument()
        expect(screen.queryByRole("button", { name: i18n.t("tasks.retry") })).not.toBeInTheDocument()
    })
    it("requires explicit human attestation before releasing an interrupted deployment", async () => {
        const deployment = task("needs_attention", "deploy")
        vi.mocked(api.getTasks).mockResolvedValue([deployment])
        vi.mocked(api.getTask).mockResolvedValue(deployment)
        vi.mocked(api.resolveTask).mockResolvedValue({ status: "failed" })
        show()
        await screen.findByText("nginx-test")
        fireEvent.click(screen.getByRole("button", { name: i18n.t("tasks.details", { id: 17 }) }))
        fireEvent.click(screen.getByRole("button", { name: i18n.t("tasks.resolve") }))
        expect(screen.getByRole("alertdialog")).toBeVisible()
        expect(api.resolveTask).not.toHaveBeenCalled()
        fireEvent.click(screen.getByRole("button", { name: i18n.t("tasks.resolveConfirm") }))
        await waitFor(() => expect(api.resolveTask).toHaveBeenCalledWith(17))
    })
    it("lets an administrator explicitly retry a terminal failed fetch", async () => {
        const failed = task("failed")
        vi.mocked(api.getTasks).mockResolvedValue([failed])
        vi.mocked(api.getTask).mockResolvedValue(failed)
        vi.mocked(api.retryTask).mockResolvedValue({ task_id: 18, status: "queued" })
        show()
        await screen.findByText("nginx-test")
        fireEvent.click(screen.getByRole("button", { name: i18n.t("tasks.details", { id: 17 }) }))
        fireEvent.click(screen.getByRole("button", { name: i18n.t("tasks.retry") }))
        await waitFor(() => expect(api.retryTask).toHaveBeenCalledWith(17))
    })
    it("searches tasks on the server and resets to the first page", async () => {
        const task1 = { ...task("succeeded"), id: 101, target_label: "frontend-app" }
        const task2 = { ...task("succeeded"), id: 102, target_label: "backend-api" }
        vi.mocked(api.getTaskPage).mockImplementation(async params => {
            const items = [task1, task2].filter(item => !params.search || item.target_label.includes(params.search))
            return { items, total: items.length }
        })
        show()
        await screen.findByText("frontend-app")
        expect(screen.getByText("backend-api")).toBeInTheDocument()

        const searchInput = screen.getByPlaceholderText(i18n.t("tasks.searchPlaceholder"))
        fireEvent.change(searchInput, { target: { value: " frontend " } })

        await waitFor(() => expect(screen.queryByText("backend-api")).not.toBeInTheDocument())
        expect(screen.getByText("frontend-app")).toBeInTheDocument()
        expect(api.getTaskPage).toHaveBeenLastCalledWith(expect.objectContaining({ search: "frontend", offset: 0 }), expect.any(AbortSignal))

        fireEvent.change(searchInput, { target: { value: "nonexistent" } })
        expect(await screen.findByText(i18n.t("tasks.noMatching"))).toBeInTheDocument()
    })
    it("respects page size when rendering tasks", async () => {
        const tasks = Array.from({ length: 50 }, (_, i) => ({ ...task("succeeded"), id: 50 - i, target_label: `task-${50 - i}` }))
        vi.mocked(api.getTasks).mockImplementation(async params => tasks.slice(0, params?.limit ?? 50))
        show()
        await screen.findByText("task-50")
        expect(screen.getAllByTestId("task-summary")).toHaveLength(50)
    })
    it("summarizes changed tags and expands the original and target images per service", async () => {
        const changes = [
            { service: "web", from_version: "registry.test:5000/team/web:1.2", to_version: "registry.test:5000/team/web:1.3" },
            { service: "worker", from_version: "worker:latest", to_version: "worker:latest", same_tag_update: true, current_digest: `sha256:${"a".repeat(64)}`, target_digest: `sha256:${"b".repeat(64)}` },
        ]
        const saved = { ...task("succeeded", "deploy"), version_changes: changes }
        vi.mocked(api.getTasks).mockResolvedValue([saved])
        vi.mocked(api.getTask).mockResolvedValue(saved)
        show()
        expect(await screen.findByText("web · 1.2 → 1.3 +1")).toBeVisible()
        fireEvent.click(screen.getByRole("button", { name: i18n.t("tasks.details", { id: 17 }) }))
        expect(await screen.findByText(changes[0].from_version)).toBeVisible()
        expect(screen.getByText(changes[0].to_version)).toBeVisible()
        expect(screen.getAllByText("worker:latest")).toHaveLength(1)
        expect(screen.getByText("a".repeat(12))).toBeVisible()
        expect(screen.getByText("b".repeat(12))).toBeVisible()
    })
    it("keeps deployment success visible and rechecks only the baseline", async () => {
        const saved = { ...task("succeeded", "deploy"), result: { baseline_status: "review_required" as const, baseline_reason: "legacy_plan_missing_proof" } }
        vi.mocked(api.getTasks).mockResolvedValue([saved])
        vi.mocked(api.getTask).mockResolvedValue(saved)
        vi.mocked(api.recheckBaseline).mockResolvedValue({ status: "pending" })
        show()
        expect(await screen.findByText(i18n.t("tasks.baseline.review_required"))).toBeVisible()
        fireEvent.click(screen.getByRole("button", { name: i18n.t("tasks.details", { id: 17 }) }))
        expect(await screen.findByText(i18n.t("tasks.baseline.reasons.legacy_plan_missing_proof"))).toBeVisible()
        fireEvent.click(screen.getByRole("button", { name: i18n.t("tasks.baseline.recheck") }))
        await waitFor(() => expect(api.recheckBaseline).toHaveBeenCalledWith(17))
        expect(api.recheckTask).not.toHaveBeenCalled()
        expect(api.resolveTask).not.toHaveBeenCalled()
    })
    it.each(["succeeded", "failed"] as const)("only shows scheduled baseline checks for eligible %s tasks", async state => {
        const next = 1789705060
        const saved: QueueTask = { ...task(state, "deploy"), result: { baseline_status: "pending", baseline_attempts: 1, baseline_reason: "evidence_unavailable", baseline_next_attempt: next } }
        vi.mocked(api.getTasks).mockResolvedValue([saved])
        vi.mocked(api.getTask).mockResolvedValue(saved)
        show()
        fireEvent.click(await screen.findByRole("button", { name: i18n.t("tasks.details", { id: 17 }) }))
        const count = state === "succeeded" ? 1 : 0
        expect(screen.queryAllByText(i18n.t("tasks.baseline.pending"))).toHaveLength(count)
        expect(screen.queryAllByText(i18n.t("tasks.baseline.reasons.evidence_unavailable"))).toHaveLength(count)
        expect(screen.queryAllByText(i18n.t("tasks.nextCheck", { time: new Date(next * 1000).toLocaleString(i18n.language) }))).toHaveLength(count)
    })
    it.each(["zh", "en"])("shows exhausted evidence causes and stages safely in %s", async language => {
        await i18n.changeLanguage(language)
        const causes = ["chart_version_unavailable", "chart_version_mismatch", "chart_receipt_unavailable", "chart_digest_mismatch", "artifact_unverified", "inspection_timeout", "inspection_failed"] as const
        const stages = ["target", "inspection", "verification"] as const
        const saved: QueueTask[] = causes.map((cause, index) => ({
            ...task("succeeded", "deploy"), id: index + 1,
            result: { baseline_status: "needs_attention", baseline_reason: "evidence_exhausted", baseline_last_reason: cause, baseline_stage: stages[index % stages.length] },
        }))
        vi.mocked(api.getTasks).mockResolvedValue(saved)
        vi.mocked(api.getTask).mockImplementation(async id => saved.find(item => item.id === id)!)
        show()
        await screen.findAllByText("nginx-test")
        for (const item of saved) fireEvent.click(screen.getByRole("button", { name: i18n.t("tasks.details", { id: item.id }) }))
        for (const cause of causes) {
            expect(await screen.findByText(i18n.t("tasks.baseline.lastCause", { reason: i18n.t(`tasks.baseline.reasons.${cause}`) }))).toBeVisible()
        }
        for (const stage of stages) expect(screen.getAllByText(i18n.t("tasks.baseline.stage", { stage: i18n.t(`tasks.baseline.stages.${stage}`) }))[0]).toBeVisible()
        expect(screen.getAllByText(i18n.t("tasks.state.succeeded"))).toHaveLength(causes.length)
        expect(api.recheckBaseline).not.toHaveBeenCalled()
    })
    it("falls back for unknown diagnostics without showing raw exceptions", async () => {
        const saved = { ...task("succeeded", "deploy"), result: { baseline_status: "review_required", baseline_reason: "evidence_exhausted", baseline_last_reason: "Error: private registry token=secret", baseline_stage: "Error: private host" } } as unknown as QueueTask
        vi.mocked(api.getTasks).mockResolvedValue([saved])
        vi.mocked(api.getTask).mockResolvedValue(saved)
        show()
        await screen.findByText("nginx-test")
        fireEvent.click(screen.getByRole("button", { name: i18n.t("tasks.details", { id: 17 }) }))
        expect(await screen.findByText(i18n.t("tasks.baseline.lastCause", { reason: i18n.t("tasks.baseline.reasons.unknown") }))).toBeVisible()
        expect(screen.queryByText(/private|token=secret/)).not.toBeInTheDocument()
    })
    it("links a superseded target to its fulfilling task outside the current page", async () => {
        const saved: QueueTask = { ...task("superseded", "deploy"), error_code: "target_applied", message: "Target fulfilled by a later completed deployment", result: { fulfilled_by_task_id: 1929 } }
        const fulfilled = { ...task("succeeded", "deploy"), id: 1929, target_label: "fulfilled-target" }
        vi.mocked(api.getTasks).mockResolvedValue([saved])
        vi.mocked(api.getTask).mockImplementation(async id => id === 1929 ? fulfilled : saved)
        show()
        await screen.findByText("nginx-test")
        fireEvent.click(screen.getByRole("button", { name: i18n.t("tasks.details", { id: 17 }) }))
        const link = await screen.findByRole("link", { name: i18n.t("tasks.fulfilledBy", { id: 1929 }) })
        expect(link).toHaveAttribute("href", "/tasks?task=1929")
        expect(screen.getByText(i18n.t("tasks.targetApplied"))).toBeVisible()
        expect(screen.queryByText(saved.message!)).not.toBeInTheDocument()
        fireEvent.click(link)
        expect(await screen.findByText("fulfilled-target")).toBeVisible()
        expect(screen.getByRole("button", { name: i18n.t("tasks.details", { id: 1929 }) })).toHaveAttribute("data-state", "open")
        expect(api.getTask).toHaveBeenCalledWith(1929)
        expect(api.retryTask).not.toHaveBeenCalled()
        expect(api.resolveTask).not.toHaveBeenCalled()
    })
    it("does not add review for a clean manual forward task", async () => {
        const saved = { ...task("queued", "deploy"), triggers: [{ trigger_mode: "manual", created_at: 1789704900 }] }
        vi.mocked(api.getTasks).mockResolvedValue([saved])
        vi.mocked(api.getTask).mockResolvedValue(saved)
        show()
        await screen.findByText("nginx-test")
        fireEvent.click(screen.getByRole("button", { name: i18n.t("tasks.details", { id: 17 }) }))
        expect(screen.queryByRole("button", { name: i18n.t("tasks.approvePlan") })).not.toBeInTheDocument()
        expect(api.getDeploymentPlan).not.toHaveBeenCalled()
    })
    it("identifies the actual blocking task separately from the old queue reason", async () => {
        const saved = { ...task("queued", "deploy"), error_code: "maintenance_window", blockers: [{ task_id: 1928, target_label: "OpenBao", reason: "readiness" as const }] }
        vi.mocked(api.getTasks).mockResolvedValue([saved])
        vi.mocked(api.getTask).mockResolvedValue(saved)
        show()
        await screen.findByText("nginx-test")
        fireEvent.click(screen.getByRole("button", { name: i18n.t("tasks.details", { id: 17 }) }))
        expect(await screen.findByRole("link", { name: /OpenBao.*#1928/ })).toHaveAttribute("href", "/tasks?task=1928")
    })
    it("distinguishes identity protection from ordinary approval and queue waiting", async () => {
        const saved = { ...task("queued", "deploy"), approval_pending: true, error_code: "target_identity_changed" }
        vi.mocked(api.getTasks).mockResolvedValue([saved])
        vi.mocked(api.getTask).mockResolvedValue(saved)
        vi.mocked(api.getDeploymentPlan).mockResolvedValue({ id: 111, task_id: 17, fingerprint: "blocked", state: "blocked", reason: "target_identity_changed", expires_at: 1789706800, summary: {} })
        show()
        expect((await screen.findAllByText(i18n.t("tasks.planBlockedTitle")))[0]).toBeVisible()
        fireEvent.click(screen.getByRole("button", { name: i18n.t("tasks.details", { id: 17 }) }))
        expect(await screen.findByText(i18n.t("tasks.reasonTargetIdentityChanged"), { exact: false })).toBeVisible()
        expect(screen.getByText(i18n.t("tasks.planBlockedHelp"))).toBeVisible()
        expect(screen.queryByText(i18n.t("tasks.approvalRequired"))).not.toBeInTheDocument()
        expect(screen.queryByRole("button", { name: i18n.t("tasks.approvePlan") })).not.toBeInTheDocument()
    })
    it("warns when a legacy Helm release was upgraded outside ReleaseTracker", async () => {
        const saved = { ...task("queued", "deploy"), approval_pending: true, error_code: "helm_identity_review_required" }
        vi.mocked(api.getTasks).mockResolvedValue([saved])
        vi.mocked(api.getTask).mockResolvedValue(saved)
        vi.mocked(api.getDeploymentPlan).mockResolvedValue({ id: 118, task_id: 17, fingerprint: "review", state: "pending", reason: "helm_identity_review_required", expires_at: 1789706800, summary: { helm_identity_review: { external_chart_version: { approved: "2026.8.4", current: "2026.8.5" } } } })
        show()
        fireEvent.click(await screen.findByRole("button", { name: i18n.t("tasks.details", { id: 17 }) }))
        expect(await screen.findByText(i18n.t("tasks.helmExternalChartVersion", { approved: "2026.8.4", current: "2026.8.5" }))).toBeVisible()
    })
    it("toggles task details when clicking the summary row outside interactive links", async () => {
        const saved = task("succeeded", "deploy")
        vi.mocked(api.getTasks).mockResolvedValue([saved])
        vi.mocked(api.getTask).mockResolvedValue(saved)
        show()
        await screen.findByText("nginx-test")
        const trigger = screen.getByRole("button", { name: i18n.t("tasks.details", { id: 17 }) })
        expect(trigger).toHaveAttribute("data-state", "closed")

        fireEvent.click(screen.getByTestId("task-summary-state"))
        expect(trigger).toHaveAttribute("data-state", "open")

        fireEvent.click(screen.getByTestId("task-summary-time"))
        expect(trigger).toHaveAttribute("data-state", "closed")
    })
})
