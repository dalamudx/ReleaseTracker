import { render, screen } from "@testing-library/react"
import { beforeEach, describe, expect, it } from "vitest"
import i18n from "@/i18n/config"
import { ReadinessSummary } from "@/components/executors/ReadinessSummary"

beforeEach(async () => { await i18n.changeLanguage("en") })

describe("readiness diagnostic compatibility", () => {
  it.each(["en", "zh"])("explains incomplete Helm evidence without service rows (%s)", async language => {
    await i18n.changeLanguage(language)
    render(<ReadinessSummary result={{ outcome: "unsupported", message: "Helm deployment evidence incomplete", services: [] }} />)
    expect(screen.getByText(i18n.t("readiness.messages.helm_evidence_missing"))).toBeVisible()
    expect(document.body.textContent).not.toContain("Helm deployment evidence incomplete")
  })
  it.each([undefined, null, false, "healthy", {}, { services: [] }])("does not invent readiness for legacy or missing data: %j", result => {
    const { container } = render(<ReadinessSummary result={result} />)
    expect(container).toBeEmptyDOMElement()
  })

  it("distinguishes running containers from a passing application probe", () => {
    const services = ["bao-unseal", "openbao"].map(service => ({ service, status: "healthy", method: "runtime_state" }))
    const { rerender } = render(<ReadinessSummary deployment result={{ outcome: "healthy", services }} />)
    expect(screen.getByText("Readiness: Running")).toBeVisible()
    expect(screen.getByText("2 running")).toBeVisible()
    expect(document.body.textContent).not.toContain("2/2 ready")
    rerender(<ReadinessSummary deployment result={{ outcome: "healthy", services: [...services, { service: "Application probe", status: "healthy", method: "manual_http" }] }} />)
    expect(screen.getByText("Readiness: Healthy")).toBeVisible()
    expect(screen.getByText("2 running")).toBeVisible()
    expect(document.body.textContent).not.toContain("1 ready")
  })

  it("shows pending rollout progress without declaring success", () => {
    render(<ReadinessSummary deployment result={{ outcome: "pending", elapsed_seconds: 23, timeout_seconds: 600, services: [
      { service: "Deployment/server", status: "pending", method: "kubernetes_rollout", replicas: 3, ready_replicas: 1, updated_replicas: 2, message: "Waiting for controller rollout" },
    ] }} />)
    expect(screen.getByText("Elapsed 23 / 600s")).toBeVisible()
    expect(screen.getByText("2/3 updated, 1/3 ready")).toBeVisible()
    expect(screen.getByText("Waiting for rollout")).toBeVisible()
  })
  it("keeps per-service runtime evidence separate from aggregate health", () => {
    render(<ReadinessSummary result={{ outcome: "healthy", elapsed_seconds: 12.4, services: [
      { service: "service-a", status: "healthy", method: "runtime_state", message: "running_no_healthcheck" },
      { service: "service-b", status: "healthy", method: "runtime_native", message: "Native healthcheck passed" },
    ] }} />)
    expect(screen.getAllByRole("listitem")).toHaveLength(2)
    const [first, second] = screen.getAllByRole("listitem")
    expect(first).toHaveTextContent(i18n.t("readiness.running"))
    expect(first).not.toHaveTextContent(i18n.t("readiness.method.runtime_state"))
    expect(first).toHaveTextContent(i18n.t("readiness.messages.running_no_healthcheck"))
    expect(second).toHaveTextContent("Native healthcheck passed")
    expect(document.body.textContent).not.toMatch(/runtime_state|runtime_native|running_no_healthcheck/)
    expect(screen.queryByRole("status")).not.toBeInTheDocument()
  })

  it.each(["running_no_healthcheck", "Running; no healthcheck configured"])("keeps runtime-only evidence concise in Chinese: %s", async message => {
    await i18n.changeLanguage("zh")
    render(<ReadinessSummary label="latestRecheck" result={{ outcome: "healthy", services: [{ service: "jenkins-agent", status: "healthy", method: "runtime_state", message }] }} />)
    const row = screen.getByRole("listitem")
    expect(row).toHaveTextContent("jenkins-agent")
    expect(row).toHaveTextContent("运行中")
    expect(row).toHaveTextContent("未配置健康检查")
    expect(row).not.toHaveTextContent(/已就绪|运行状态|Running|healthcheck/)
    expect(document.body).not.toHaveTextContent(/重新部署/)
  })
  it.each([
    ["healthy", "text-success"], ["unhealthy", "text-destructive"], ["timeout", "text-destructive"],
    ["pending", "text-info"], ["degraded", "text-warning"], ["unknown", "text-warning"],
    ["superseded", "text-warning"], ["unsupported", "text-muted-foreground"], ["not_checked", "text-muted-foreground"],
  ])("pairs the deployment readiness label with its status icon: %s", (outcome, tone) => {
    render(<ReadinessSummary deployment result={{ outcome }} />)
    const label = screen.getByText(`Readiness: ${i18n.t(`readiness.outcome.${outcome}`)}`)
    const icon = label.querySelector("svg")
    expect(icon).toHaveClass(tone)
    expect(icon).toHaveAttribute("aria-hidden", "true")
  })
  it("announces pending without a success claim and tolerates incomplete observations", () => {
    render(<ReadinessSummary result={{ outcome: "pending", elapsed_seconds: Infinity, services: [null, false, "bad", {}] }} />)
    expect(screen.getByRole("status")).toHaveTextContent(i18n.t("readiness.outcome.pending"))
    expect(screen.getByRole("status")).not.toHaveTextContent(/Infinity/)
    expect(screen.getAllByRole("listitem")).toHaveLength(1)
  })

  it("localizes unknown outcomes and codes instead of showing raw keys", () => {
    render(<ReadinessSummary result={{ outcome: "future_outcome", services: [{ service: "service-a", status: "unknown", message: "Runtime observation unavailable" }] }} />)
    expect(document.body.textContent).not.toContain("future_outcome")
    expect(document.body.textContent).toContain(i18n.t("readiness.outcome.unknown"))
    expect(screen.getByRole("listitem")).toHaveTextContent("Runtime observation unavailable")
  })

  it("shows localized application probe reasons with HTTP status", () => {
    render(<ReadinessSummary result={{ outcome: "pending", services: [{ service: "Application probe", status: "pending", method: "manual_http", message: "probe_status_mismatch", status_code: 503 }] }} />)
    const item = screen.getByRole("listitem")
    expect(item).toHaveTextContent(i18n.t("readiness.messages.application_probe"))
    expect(item).toHaveTextContent(i18n.t("readiness.messages.probe_status_mismatch"))
    expect(item).toHaveTextContent("HTTP 503")
  })
})
