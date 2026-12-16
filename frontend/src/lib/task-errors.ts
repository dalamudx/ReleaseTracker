import type { TFunction } from "i18next"
import type { QueueTask } from "@/api/task-types"

const readinessReasons = new Map([
    ["Helm deployment evidence incomplete", "helm_evidence_missing"],
    ["Submitted helm revision evidence unavailable", "helm_evidence_missing"],
    ["Helm deployment target changed", "helm_target_changed"],
    ["Helm workload evidence incomplete", "helm_workload_missing"],
    ["Helm workload identity or image changed", "helm_workload_changed"],
    ["helm_release_identity_unverified", "helm_identity_unverified"],
    ["Submitted workload evidence unavailable", "workload_evidence_missing"],
    ["Portainer submission evidence incomplete", "portainer_evidence_missing"],
])

export function readinessReason(t: TFunction, message: unknown) {
    const key = typeof message === "string" && readinessReasons.get(message)
    return key ? t(`readiness.messages.${key}`) : undefined
}

const inspectionErrors = new Set([
    "admission_evidence_unavailable", "admission_evidence_stalled", "kube_manifest_unverified",
    "deployment_artifact_evidence_unavailable", "kube_never_pull_blocked", "kube_image_repository_mismatch",
])

export function precheckSummary(t: TFunction, task: QueueTask) {
    const count = task.result?.admission_evidence_failures
    const code = task.error_code
    if (task.kind !== "deploy" || task.attempts || task.approval_pending || !count || !code) return null
    if (task.state !== "queued" && task.state !== "needs_attention") return null
    if (code !== task.result?.admission_reason && !inspectionErrors.has(code)) return null
    return t("tasks.precheck", { count, reason: taskErrorLabel(t, task.result?.admission_reason || code) })
}

/** Localized task reason; unknown future codes never surface as raw keys. */
export function taskErrorLabel(t: TFunction, code: string): string {
    if (/^upstream_http_30[12378]$/.test(code)) return `HTTP ${code.slice(-3)} · ${t("tasks.errors.source_redirect_rejected")}`
    const fallback = /^upstream_http_5\d\d$/.test(code) ? "upstream_http_5xx"
        : /^upstream_http_\d{3}$/.test(code) ? "upstream_http_error" : "other"
    return t(`tasks.errors.${code}`, { defaultValue: t(`tasks.errors.${fallback}`) })
}
