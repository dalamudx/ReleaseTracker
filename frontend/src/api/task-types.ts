import type { ReadinessResult } from "@/lib/readiness"
import type { UpstreamError } from "./types"

export type TaskState = "queued" | "awaiting_approval" | "running" | "retry_wait" | "succeeded" | "no_change" | "skipped" | "failed" | "cancelled" | "superseded" | "needs_attention"
export type BaselineReason = "legacy_plan_missing_proof" | "configuration_changed" | "target_identity_changed" | "artifact_unverified" | "evidence_unavailable" | "evidence_exhausted" | "legacy_baseline_unverified" | "deployment_marker_changed" | "chart_version_unavailable" | "chart_version_mismatch" | "chart_receipt_unavailable" | "chart_digest_mismatch" | "inspection_timeout" | "inspection_failed"
export interface TaskReceipt { task_id: number; status: TaskState }
export interface DeploymentPlan {
    id: number
    task_id: number
    fingerprint: string
    state: string
    reason: string
    expires_at: number
    summary: {
        baseline_task_id?: number
        same_tag_updates?: { service?: string; tag: string; current_digest?: string; target_digest: string }[]
        version_policy_reason?: string | null
        helm_identity_review?: { external_chart_version?: { approved: string; current: string } }
        target_label?: string
        identity_key?: string
        configuration_fingerprint?: string
        recovery_scope?: string
        includes_application_data?: boolean
        automatic_rollback?: boolean
        source_count?: number
        configuration_diff?: { scope: string; lines: { operation: "-" | "+"; path: string; value: string; redacted: boolean }[]; truncated: boolean; pins_observed_addresses?: boolean }
    }
}
export interface SourceFailure {
    source_id: number
    source_key?: string
    code: string
    upstream?: UpstreamError | null
}

export interface QueueTask {
    id: number
    kind: "fetch" | "deploy" | "recover"
    target_label: string
    version_changes?: { service?: string; from_version: string; to_version: string; same_tag_update?: boolean; current_digest?: string; target_digest?: string }[]
    state: TaskState
    approval_pending?: boolean
    can_run_now?: boolean
    run_now_requested_at?: number
    run_now_requested_by?: string
    failure_status?: "open" | "processing"
    attempts: number
    max_retries: number
    due_at: number
    created_at: number
    updated_at: number
    error_code: string | null
    message: string | null
    result: { phase?: string; admission_evidence_failures?: number; admission_reason?: string; failure_resolution?: { actor: string; at: number; note: string }; deployment_plan_state?: "blocked" | "pending" | "approved"; baseline_status?: "pending" | "verified" | "review_required" | "needs_attention" | "superseded"; baseline_attempts?: number; baseline_reason?: string; baseline_last_reason?: BaselineReason | null; baseline_stage?: "target" | "inspection" | "verification" | null; fulfilled_by_task_id?: number | null; baseline_next_attempt?: number | null; readiness_recheck?: boolean; initial_readiness_failure?: ReadinessResult; health_check?: ReadinessResult; health_recheck?: ReadinessResult; health_rechecks?: ReadinessResult[]; run_id?: number; source_fetch_run_ids?: Record<string, number>; source_failures?: SourceFailure[] } | null
    blockers?: Array<{ task_id: number; target_label: string; reason: "readiness" | "mutation" }>
    target: { tracker_name?: string; executor_id?: number }
    attempt_history?: Array<{ id: number; attempt: number; state: string; error_code: string | null; started_at: number; finished_at: number | null; result?: QueueTask["result"] }>
    triggers?: Array<{ trigger_mode: string; created_at: number }>
}
export const isActiveTask = (state: string) => ["queued", "running", "retry_wait"].includes(state)
