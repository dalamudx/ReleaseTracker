import { cleanup, render, screen, within } from "@testing-library/react"
import { assertNoActWarnings } from "./assert-no-act-warnings"
import { afterEach, describe, expect, it } from "vitest"
import i18n from "@/i18n/config"
import { ExecutorList } from "@/components/executors/ExecutorList"
import { ReadinessSummary } from "@/components/executors/ReadinessSummary"
import type { ExecutorListItem } from "@/api/types"

assertNoActWarnings()

const executor = {
    id: 1, name: "probe", enabled: true, deployment_environment_type: "kubernetes",
    deployment_environment_id: 1, tracker_name: "probe", tracker_source_id: 1,
    channel_name: "stable", update_mode: "manual", target_ref: {mode: "kubernetes_workload", namespace: "test", kind: "Deployment", name: "probe"},
    status: {last_result: "health_checking"},
} as ExecutorListItem

afterEach(async () => {
    cleanup()
    await i18n.changeLanguage("en")
})

describe.each([
    ["zh", "等待部署就绪", "镜像拉取暂时失败，正在只读复检（不会再次部署）"],
    ["en", "Waiting for readiness", "Image pull temporarily failed; verifying readiness without redeploying"],
])("real executor translations (%s)", (language, status, reason) => {
    it("distinguishes last execution, target match and runtime health", async () => {
        await i18n.changeLanguage(language)
        const observed: ExecutorListItem = { ...executor, status: { executor_id: 1, last_result: "failed" }, last_target_match_at: 1700000000, runtime_check: { checked_at: 1700000100, outcome: "unhealthy", failures: 3, services: ["server"], reason: "container_unhealthy", stale: true } }
        render(<ExecutorList executors={[observed]} loading={false} onEdit={() => {}} onDelete={() => {}} onRun={() => {}} onViewExecutionHistory={() => {}} onSelect={() => {}} selectedExecutorId={null} />)
        expect(screen.getAllByText(i18n.t("executors.targetMatched"))).toHaveLength(2)
        expect(screen.getAllByText(i18n.t("executors.lastInspection", { result: i18n.t("readiness.outcome.unhealthy") }))).toHaveLength(2)
        expect(document.body.textContent).toContain(i18n.t("executors.inspectionStale"))
        expect(document.body.textContent).toContain([i18n.t("executors.inspectionFailures", { count: 3 }), "server", i18n.t("readiness.messages.container_unhealthy")].join(" · "))
        expect(screen.getByText(i18n.t("executors.results.failed"))).toBeInTheDocument()
    })

    it("falls back to localized labels for future status keys", async () => {
        await i18n.changeLanguage(language)
        render(<ReadinessSummary result={{outcome:"future_outcome", services:[{service:"probe", status:"future_status", method:"future_method", message:"future_reason"}]}} />)
        expect(document.body.textContent).not.toMatch(/future_(outcome|status|method|reason)/)
        expect(document.body.textContent).toContain(i18n.t("readiness.messages.other"))
    })

    it("never shows untranslated status keys or Pod messages", async () => {
        await i18n.changeLanguage(language)
        render(<>
            <ExecutorList executors={[executor]} loading={false} onEdit={() => {}} onDelete={() => {}} onRun={() => {}} onViewExecutionHistory={() => {}} onSelect={() => {}} selectedExecutorId={null} />
            <ReadinessSummary result={{outcome:"pending", message:"image_pull_retrying", service_interruption_risk:true, services:[{service:"probe", status:"pending", method:"kubernetes_rollout", message:"image_pull_retrying"}]}} />
        </>)
        expect(within(screen.getByTestId("executor-row")).getAllByText(status).length).toBeGreaterThan(0)
        expect(document.body.textContent).toContain(reason)
        expect(screen.getByRole("alert")).toHaveTextContent(i18n.t("readiness.messages.recreate_interruption"))
        expect(document.body.textContent).not.toContain("executors.results.health_checking")
        expect(document.body.textContent).not.toContain("readiness.messages.image_pull_retrying")
    })
})
