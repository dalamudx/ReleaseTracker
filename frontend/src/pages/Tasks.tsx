import { ReadinessChecks } from "@/components/executors/ReadinessSummary"
import { QueryErrorState } from "@/components/common/QueryErrorState"
import { DataPagination } from "@/components/common/DataPagination"
import { usePageSize } from "@/hooks/use-page-size"
import { usePagedSearch } from "@/hooks/use-paged-search"
import { taskDetailOptions, taskPageOptions } from "@/hooks/task-queries"
import { ListSkeleton } from "@/components/common/ListSkeleton"
import { memo, useState } from "react"
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { Link, useSearchParams } from "react-router"
import { useTranslation } from "react-i18next"
import { precheckSummary, readinessReason, taskErrorLabel } from "@/lib/task-errors"
import { SourceDiagnostics } from "@/components/UpstreamDiagnostic"
import "@/i18n/version-policy"
import {
    AlertTriangle,
    ArrowDownToLine,
    ChevronDown,
    Clock,
    Copy,
    History,
    Inbox,
    RefreshCw,
    Rocket,
    ShieldAlert,
    Timer,
    ListX,
    Search,
    X,
} from "lucide-react"
import { toast } from "sonner"
import { api } from "@/api/client"
import { isActiveTask, type DeploymentPlan, type QueueTask, type TaskState } from "@/api/task-types"
import { Button } from "@/components/ui/button"
import { Textarea } from "@/components/ui/textarea"
import { queryKeys } from "@/hooks/queries"
import { Badge } from "@/components/ui/badge"
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "@/components/ui/collapsible"
import { Select, SelectTrigger, SelectContent, SelectItem, SelectValue } from "@/components/ui/select"
import { Spinner } from "@/components/ui/spinner"
import {
    AlertDialog,
    AlertDialogTrigger,
    AlertDialogContent,
    AlertDialogHeader,
    AlertDialogTitle,
    AlertDialogDescription,
    AlertDialogFooter,
    AlertDialogCancel,
    AlertDialogAction,
} from "@/components/ui/alert-dialog"
import { cn } from "@/lib/utils"
import { canRecheckReadiness, isRunningOnly } from "@/lib/readiness"
import { buildReleaseIdentityPrefix } from "@/pages/historyHelpers"
import {
    InputGroup,
    InputGroupAddon,
    InputGroupInput,
    InputGroupText,
} from "@/components/ui/input-group"

const categories = ["processing", "completed", "failed", "running", "approval", "unresolved", "attention"] as const

function getKindIcon(kind: QueueTask["kind"]) {
    switch (kind) {
        case "fetch":
            return <ArrowDownToLine className="size-3.5 text-primary shrink-0" />
        case "deploy":
            return <Rocket className="size-3.5 text-primary shrink-0" />
        case "recover":
            return <ShieldAlert className="size-3.5 text-warning shrink-0" />
        default:
            return null
    }
}

function TaskStateBadge({ state, phase, waitingFor, review }: { state: TaskState; phase?: string; waitingFor?: string | null; review?: "blocked" | "pending" }) {
    const { t } = useTranslation()
    if (review) return <Badge variant={review === "blocked" ? "destructive" : "warning"}>{t(review === "blocked" ? "tasks.planBlockedTitle" : "tasks.reviewPending")}</Badge>
    const label =
        state === "running" && phase === "health_checking"
            ? t("readiness.waiting")
            : state === "queued" && waitingFor === "maintenance_window"
              ? t("tasks.errors.maintenance_window")
              : t(`tasks.state.${state}`, { defaultValue: state })

    switch (state) {
        case "running":
            return (
                <Badge variant="info" className="gap-1.5 font-medium">
                    <span className="relative flex h-2 w-2">
                        <span className="absolute inline-flex h-full w-full animate-ping rounded-full bg-info-foreground/45" />
                        <span className="relative inline-flex h-2 w-2 rounded-full bg-info-foreground" />
                    </span>
                    {label}
                </Badge>
            )
        case "succeeded":
        case "no_change":
            return (
                <Badge variant="success" className="font-medium">
                    {label}
                </Badge>
            )
        case "retry_wait":
            return (
                <Badge variant="warning" className="font-medium gap-1">
                    <Timer className="size-3" />
                    {label}
                </Badge>
            )
        case "needs_attention":
        case "failed":
            return (
                <Badge variant="destructive" className="font-medium gap-1">
                    {state === "needs_attention" && <AlertTriangle className="size-3" />}
                    {label}
                </Badge>
            )
        case "queued":
            return (
                <Badge variant="outline" className="border-border/80 bg-muted/30 text-muted-foreground font-medium">
                    {label}
                </Badge>
            )
        default:
            return (
                <Badge variant="secondary" className="font-normal text-muted-foreground">
                    {label}
                </Badge>
            )
    }
}

function approvalErrorMessageKey(error: unknown): string {
    const response = (error as { response?: { status?: number; data?: { detail?: unknown } } })?.response
    const detail = typeof response?.data?.detail === "string" ? response.data.detail : ""
    if (response?.status === 410 || detail.includes("expired")) return "tasks.approvalExpired"
    if (detail === "target_already_owned" || detail.includes("ownership")) return "tasks.approvalConflict"
    if (detail === "deployment_plan_changed" || detail.includes("changed")) return "tasks.approvalChanged"
    if (detail === "approval_stale_or_blocked" || detail === "task_not_awaiting_approval") return "tasks.approvalStale"
    return "tasks.approvalFailed"
}

function formatApprovalReason(t: (key: string, options?: Record<string, unknown>) => string, reason: string | undefined): string | null {
    if (!reason) return null
    if (reason === "version_policy_requires_approval") return t("versionPolicy:approval")
    if (reason === "version_downgrade_requires_approval") return t("versionPolicy:downgrade")
    if (reason === "version_unknown_requires_approval") return t("versionPolicy:unknown")
    if (reason === "selection_rules_changed") return t("versionPolicy:rulesChanged")
    const reasonMap: Record<string, string> = {
        unmanaged: t("tasks.reasonUnmanaged"),
        initial_management: t("tasks.reasonUnmanaged"),
        marker_missing: t("tasks.reasonMarkerMissing", { defaultValue: "缺少纳管标记" }),
        foreign_owner: t("tasks.reasonForeignOwner"),
        target_already_owned: t("tasks.approvalConflict"),
        target_marker_conflict: t("tasks.reasonConflict", { defaultValue: "纳管标记冲突" }),
        schema_unsupported: t("tasks.reasonSchemaUnsupported", { defaultValue: "纳管版本不支持" }),
        manual_update_review: t("tasks.reasonManualUpdate"),
        configuration_drift: t("tasks.reasonConfigurationDrift"),
        baseline_review_required: t("tasks.reasonBaseline"),
        helm_identity_review_required: t("tasks.reasonHelmIdentityReview"),
        target_identity_changed: t("tasks.reasonTargetIdentityChanged"),
        configuration_diff_incomplete: t("tasks.diffIncomplete"),
    }
    return reasonMap[reason] ?? reason
}

function DeploymentOverview({ task, detail, plan, blocked, time }: {
    task: QueueTask; detail?: QueueTask; plan?: DeploymentPlan; blocked: boolean; time: (seconds: number) => string
}) {
    const { t } = useTranslation()
    const result = detail?.result ?? task.result
    const started = detail?.attempt_history?.[0]?.started_at
    const triggers = new Set(detail?.triggers?.map(({ trigger_mode }) => t(`tasks.trigger.${trigger_mode}`, { defaultValue: trigger_mode })))
    const target = plan?.summary.target_label
    const policy = plan?.summary.version_policy_reason
    const fields = [
        [t("tasks.triggers"), [...triggers].join(" · ")],
        [t("tasks.runNumber"), result?.run_id ? `#${result.run_id}` : null],
        [t("tasks.deploymentTarget"), target !== task.target_label ? target : null],
        [t("tasks.attemptCount"), task.attempts > 1 ? task.attempts : null],
        [t("tasks.startedAt"), started != null ? time(started) : null],
        [t("tasks.createdAt"), task.state === "queued" || task.state === "retry_wait" ? time(task.created_at) : null],
    ].filter(([, value]) => value)
    const checks = result?.health_recheck?.outcome || result?.initial_readiness_failure?.outcome || result?.health_check?.outcome
    const split = fields.length > 0 && Boolean(plan || checks)
    if (!fields.length && !plan && !checks) return null

    return <div className={cn("grid min-w-0 gap-y-3 text-xs [overflow-wrap:anywhere]", split && "@[760px]:grid-cols-[clamp(18rem,36%,25rem)_minmax(0,1fr)]")}>
        {fields.length > 0 && <section className={cn("min-w-0 space-y-1.5", split && "@[760px]:pr-5")}>
            <h3 className="text-sm font-medium">{t("tasks.executionInfo")}</h3>
            <dl className="flex flex-wrap gap-x-5 gap-y-1.5">
                {fields.map(([label, value]) => <div key={label} className="flex min-w-0 gap-2">
                    <dt className="shrink-0 text-muted-foreground">{label}</dt>
                    <dd className="min-w-0 tabular-nums">{value}</dd>
                </div>)}
            </dl>
        </section>}
        {(plan || checks) && <div className={cn("min-w-0 space-y-2", split && "order-first border-b border-border/60 pb-3 @[760px]:order-last @[760px]:border-b-0 @[760px]:border-l @[760px]:pb-0 @[760px]:pl-5 @[1000px]:pl-7")}>
            {plan && <div className="space-y-1.5">
                <h3 className="flex items-start gap-2 text-sm font-medium">
                    <ShieldAlert className="mt-0.5 size-4 shrink-0 text-warning" aria-hidden="true" />
                    {formatApprovalReason(t, plan.reason) ?? t(blocked ? "tasks.planBlockedTitle" : "tasks.approvalRequired")}
                </h3>
                {policy && policy !== plan.reason && <p className="font-medium text-warning">{formatApprovalReason(t, policy)}</p>}
                {!blocked && <p className="flex flex-wrap gap-x-3 text-muted-foreground">
                    {plan.summary.baseline_task_id && <span>{t("tasks.baselineTask", { id: plan.summary.baseline_task_id })}</span>}
                    {plan.expires_at > 0 && <span>{t("tasks.approvalExpires", { time: time(plan.expires_at) })}</span>}
                </p>}
            </div>}
            {checks && <ReadinessChecks checks={result} deployment />}
        </div>}
    </div>
}

function compactVersionChange(from: string, to: string) {
    const colon = from.lastIndexOf(":")
    if (colon > from.lastIndexOf("/") && !from.includes("@") && !to.includes("@") && from.slice(0, colon + 1) === to.slice(0, to.lastIndexOf(":") + 1)) {
        return `${from.slice(colon + 1)} → ${to.slice(colon + 1)}`
    }
    return `${from} → ${to}`.replace(/sha256:([a-f0-9]{12})[a-f0-9]{52}/gi, "$1…")
}

function ImageDigest({ digest }: { digest: string }) {
    return <code title={digest} aria-label={digest}>{buildReleaseIdentityPrefix({ digest, commit_sha: null })}</code>
}

function DigestChange({ current, target }: { current?: string; target: string }) {
    const { t } = useTranslation()
    return <span className="text-muted-foreground">
        {current ? <><ImageDigest digest={current} /> → </> : `${t("tasks.targetDigest")} `}
        <ImageDigest digest={target} />
    </span>
}

function DeploymentError({ message }: { message: string }) {
    const { t } = useTranslation()
    async function copy() {
        try {
            await navigator.clipboard.writeText(message)
            toast.success(t("common.copied"))
        } catch {
            toast.error(t("common.unexpectedError"))
        }
    }
    return <div className="order-first flex items-start gap-2 text-xs @[760px]:order-none @[760px]:border-t @[760px]:border-border/60 @[760px]:pt-2">
        <AlertTriangle className="mt-1.5 size-4 shrink-0 text-destructive" aria-hidden="true" />
        <p className="min-w-0 flex-1 whitespace-pre-wrap pt-1.5 text-destructive [overflow-wrap:anywhere]">{message}</p>
        <Button variant="ghost" size="icon" className="size-7 shrink-0" aria-label={t("tasks.copyError")} onClick={copy}><Copy className="size-3.5" /></Button>
    </div>
}

function ResolveFailure({ task }: { task: QueueTask }) {
    const { t } = useTranslation()
    const cache = useQueryClient()
    const [open, setOpen] = useState(false)
    const [note, setNote] = useState("")
    const resolve = useMutation({
        mutationFn: () => api.resolveFailure(task.id, note.trim()),
        onSuccess: () => {
            setOpen(false)
            toast.success(t("tasks.failure.resolved"))
        },
        onError: (error) => {
            const status = (error as { response?: { status?: number } }).response?.status
            toast.error(t(status === 409 ? "tasks.failure.changed" : "common.unexpectedError"))
        },
        onSettled: () => Promise.all([
            cache.invalidateQueries({ queryKey: ["tasks"] }),
            cache.invalidateQueries({ queryKey: queryKeys.stats }),
        ]),
    })
    return (
        <AlertDialog open={open} onOpenChange={next => {
            if (resolve.isPending) return
            if (next) setNote("")
            setOpen(next)
        }}>
            <AlertDialogTrigger asChild>
                <Button variant="outline" size="sm">{t("tasks.failure.resolve")}</Button>
            </AlertDialogTrigger>
            <AlertDialogContent className="max-h-[90dvh] overflow-y-auto">
                <AlertDialogHeader className="min-w-0">
                    <AlertDialogTitle className="[overflow-wrap:anywhere]">{t("tasks.failure.title", { name: task.target_label, id: task.id })}</AlertDialogTitle>
                    <AlertDialogDescription>{t("tasks.failure.description")}</AlertDialogDescription>
                </AlertDialogHeader>
                <label className="grid gap-2 text-sm font-medium">
                    {t("tasks.failure.note")}
                    <Textarea className="max-h-40 overflow-y-auto font-normal" value={note} onChange={event => setNote(event.target.value)} maxLength={500} disabled={resolve.isPending} />
                </label>
                <AlertDialogFooter>
                    <AlertDialogCancel disabled={resolve.isPending}>{t("common.cancel")}</AlertDialogCancel>
                    <AlertDialogAction disabled={resolve.isPending} onClick={event => {
                        event.preventDefault()
                        resolve.mutate()
                    }}>
                        {resolve.isPending && <Spinner className="size-4" />}
                        {t("tasks.failure.resolve")}
                    </AlertDialogAction>
                </AlertDialogFooter>
            </AlertDialogContent>
        </AlertDialog>
    )
}

const TaskItem = memo(function TaskItem({ task, initiallyOpen = false }: { task: QueueTask; initiallyOpen?: boolean }) {
    const { t, i18n } = useTranslation()
    const [open, setOpen] = useState(initiallyOpen)
    const [approvalError, setApprovalError] = useState<string | null>(null)
    const [refreshingPlan, setRefreshingPlan] = useState(false)
    const cache = useQueryClient()
    const detail = useQuery({ ...taskDetailOptions(task.id), enabled: open })
    const plan = useQuery({
        queryKey: ["tasks", task.id, "deployment-plan"],
        queryFn: () => api.getDeploymentPlan(task.id),
        enabled: open && task.kind === "deploy" && task.approval_pending === true,
    })
    const approve = useMutation({
        mutationFn: () => {
            if (!plan.data) throw new Error("deployment_plan_unavailable")
            return api.approveDeployment(task.id, { plan_id: plan.data.id, fingerprint: plan.data.fingerprint })
        },
        onSuccess: () => {
            setApprovalError(null)
            toast.success(t("tasks.planApproved"))
            void cache.invalidateQueries({ queryKey: ["tasks"] })
        },
        onError: (error) => {
            const messageKey = approvalErrorMessageKey(error)
            setApprovalError(messageKey)
            void cache.invalidateQueries({ queryKey: ["tasks"] })
            void cache.invalidateQueries({ queryKey: ["tasks", task.id, "deployment-plan"] })
        },
    })
    const action = useMutation({
        mutationFn: (mode: "cancel" | "retry" | "resolve" | "runNow") => {
            switch (mode) {
                case "cancel": return api.cancelTask(task.id)
                case "retry": return api.retryTask(task.id)
                case "resolve": return api.resolveTask(task.id)
                case "runNow": return api.runTaskNow(task.id)
            }
        },
        onSuccess: (_, mode) => {
            if (mode === "runNow") toast.success(t("tasks.runNowQueued"))
        },
        onError: (error, mode) => {
            const status = (error as { response?: { status?: number } }).response?.status
            if (mode === "runNow" && (status === 404 || status === 409)) {
                toast.error(t("tasks.runNowConflict"))
            } else {
                toast.error(t(mode === "resolve" ? "tasks.resolveBlocked" : "common.unexpectedError"))
            }
        },
        onSettled: () => cache.invalidateQueries({ queryKey: ["tasks"] }),
    })

    const recheck = useMutation({
        mutationFn: () => api.recheckTask(task.id),
        onSuccess: () => {
            toast.success(t("readiness.recheckQueued", { name: task.target_label }))
            void cache.invalidateQueries({ queryKey: ["tasks"] })
            void cache.invalidateQueries({ queryKey: ["executors"] })
        },
        onError: () => toast.error(t("readiness.recheckFailed")),
    })

    const baselineRecheck = useMutation({
        mutationFn: () => api.recheckBaseline(task.id),
        onSuccess: () => { void cache.invalidateQueries({ queryKey: ["tasks"] }) },
        onError: () => toast.error(t("readiness.recheckFailed")),
    })
    const result = detail.data?.result ?? task.result
    const changes = (open && detail.data ? detail.data : task).version_changes
    const firstChange = changes?.[0]
    const resolution = task.result?.failure_resolution ?? result?.failure_resolution
    const fetchFailure = task.kind === "fetch" && (task.state === "failed" || task.state === "retry_wait")
        && Boolean(task.error_code || task.message || result?.source_failures?.length)
    const attempts = detail.data?.attempt_history ?? []
    const sourceRuns = Object.entries(detail.data?.result?.source_fetch_run_ids ?? {})
    const canCheckBaseline = task.state === "succeeded" || task.state === "skipped"
    const baseline = result?.baseline_status === "pending" && !canCheckBaseline ? undefined : result?.baseline_status
    // A new check resets the attempt count but retains the previous diagnostics.
    const baselineDetails = baseline === "pending" && !result?.baseline_attempts ? undefined : result
    const baselineReason = (reason: string) => t(`tasks.baseline.reasons.${reason}`, { defaultValue: t("tasks.baseline.reasons.unknown") })
    const baselineStage = baselineDetails?.baseline_stage
    const fulfilledBy = result?.fulfilled_by_task_id
    const baselineNeedsReview = baseline === "review_required" || baseline === "needs_attention"
    const planBlocked = (plan.data?.state ?? task.result?.deployment_plan_state) === "blocked" || (!plan.data && task.error_code === "target_identity_changed")
    const summary = plan.data?.summary
    const diff = summary?.configuration_diff
    const updates = summary?.same_tag_updates
    const detailChanges = task.approval_pending && updates?.length ? changes?.filter(change => !change.same_tag_update) : changes
    const noConfigChanges = diff && !diff.lines.length && !diff.truncated
    const externalVersion = summary?.helm_identity_review?.external_chart_version
    const scope = summary?.recovery_scope
    const planError = approvalError ?? (plan.isError ? "common.unexpectedError" : null)

    const time = (seconds: number) => new Date(seconds * 1000).toLocaleString(i18n.language)


    const waiting = (task.state === "queued" || task.state === "retry_wait") && !task.approval_pending
    const summaryTime = waiting ? task.due_at : task.created_at
    const precheck = precheckSummary(t, task)
    const retryingCheck = precheck && waiting
    const timeLabel = waiting ? t(retryingCheck ? "tasks.nextCheck" : "tasks.due", { time: time(summaryTime) }) : time(summaryTime)
    const showAttempts = task.attempts > 1 || task.state === "retry_wait"
    const explainedByCheck = (readinessReason(t, result?.health_check?.message) && result?.health_check?.message === task.message)
        || (task.kind === "deploy" && task.state === "succeeded" && (
            (task.message === "Deployment ready" && result?.health_check?.outcome === "healthy")
            || (task.message === "Deployment ready after recheck" && result?.health_recheck?.outcome === "healthy")
        ))
    const deploymentError = !explainedByCheck && task.kind === "deploy" && !task.approval_pending && (task.state === "failed" || task.state === "needs_attention")
        ? [...new Set([task.error_code && taskErrorLabel(t, task.error_code), task.message?.trim()].filter(Boolean))].join("\n")
        : ""

    const summaryNote = (() => {
        if (precheck) return { text: precheck, tone: waiting ? "warning" as const : "destructive" as const }
        const asRecord = (value: unknown) => (value && typeof value === "object" ? (value as Record<string, unknown>) : null)
        const healthCheck = asRecord(task.result?.health_check)
        const healthRecheck = asRecord(task.result?.health_recheck)
        const initialFailure = asRecord(task.result?.initial_readiness_failure)
        const outcomeLabel = (value: unknown) => (typeof value === "string" ? t(`readiness.outcome.${value}`, { defaultValue: t("readiness.outcome.unknown") }) : "")
        const serviceNames = (record: Record<string, unknown> | null, onlyUnhealthy = false) => {
            if (!record || !Array.isArray(record.services)) return ""
            return record.services
                .filter((item): item is Record<string, unknown> => !!item && typeof item === "object")
                .filter((item) => !onlyUnhealthy || item.status !== "healthy")
                .map((item) => (item.service === "Application probe" ? t("readiness.messages.application_probe") : typeof item.service === "string" ? item.service : ""))
                .filter(Boolean)
                .join(", ")
        }

        if (healthRecheck?.service_interruption_risk === true || healthCheck?.service_interruption_risk === true) {
            return { text: t("readiness.messages.recreate_interruption"), tone: "destructive" as const, role: "alert" as const }
        }
        if (task.state === "running" && healthCheck?.outcome === "pending") {
            const parts = [
                task.result?.readiness_recheck ? `${t("readiness.latestRecheck")}: ${outcomeLabel("pending")}` : "",
                healthCheck.message === "image_pull_retrying" ? t("readiness.messages.image_pull_retrying") : readinessReason(t, healthCheck.message) ?? (serviceNames(healthCheck, true) || serviceNames(healthCheck)),
                typeof healthCheck.elapsed_seconds === "number" && Number.isFinite(healthCheck.elapsed_seconds)
                    ? t("readiness.elapsed", { count: Math.round(healthCheck.elapsed_seconds) })
                    : "",
            ].filter(Boolean)
            return { text: parts.join(" · ") || outcomeLabel("pending"), role: "status" as const }
        }
        if (task.state === "failed" || task.state === "needs_attention" || task.state === "retry_wait") {
            const failures = task.result?.source_failures ?? []
            if (task.kind === "fetch" && failures.length > 0) {
                const first = failures[0]
                const text = first.upstream?.message || taskErrorLabel(t, first.code)
                return { text: failures.length > 1 && first.source_key ? `${first.source_key}: ${text}` : text }
            }
            const latestHealth = healthRecheck ?? healthCheck
            if (latestHealth && typeof latestHealth.outcome === "string" && latestHealth.outcome !== "healthy" && latestHealth.outcome !== "pending") {
                const diagnostic = readinessReason(t, latestHealth.message)
                if (diagnostic) return { text: diagnostic }
                const headline = task.error_code ? taskErrorLabel(t, task.error_code) : `${t("readiness.summary")}: ${outcomeLabel(latestHealth.outcome)}`
                const affected = serviceNames(latestHealth, true) || serviceNames(latestHealth)
                return { text: affected ? `${headline} · ${affected}` : headline }
            }
            const reason = task.message || (task.error_code && task.error_code !== "maintenance_window" ? taskErrorLabel(t, task.error_code) : "")
            if (reason) return { text: reason }
        }
        const initialCheck = initialFailure ?? healthCheck
        if (healthRecheck && typeof healthRecheck.outcome === "string" && initialCheck && typeof initialCheck.outcome === "string") {
            return { text: t("readiness.recheckedBrief", { initial: outcomeLabel(initialCheck.outcome), latest: isRunningOnly(healthRecheck) ? t("readiness.running") : outcomeLabel(healthRecheck.outcome) }) }
        }
        if (baseline) {
            return {
                text: t(`tasks.baseline.${baseline === "needs_attention" ? "review_required" : baseline}`),
                tone: baselineNeedsReview ? ("warning" as const) : undefined,
            }
        }
        return null
    })()

    return (
        <div
            className={cn(
                "@container min-w-0 transition-colors",
                task.approval_pending
                    ? "border-l-4 border-l-warning bg-warning/[0.03]"
                    : task.state === "needs_attention"
                      ? "border-l-4 border-l-destructive bg-destructive/[0.03]"
                      : "hover:bg-muted/30"
            )}
        >
            <div className="px-4 py-3">
                <Collapsible open={open} onOpenChange={setOpen}>
                    <div
                        data-testid="task-summary"
                        onClick={(event) => {
                            if ((event.target as HTMLElement).closest("a,button")) return
                            setOpen((current) => !current)
                        }}
                        className="grid min-w-0 cursor-pointer grid-cols-[minmax(0,1fr)_auto] items-center gap-x-3 gap-y-2 @[760px]:grid-cols-[minmax(0,1fr)_14rem_13rem_2rem]"
                    >
                        <div className={cn("col-start-1 row-start-1 flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1", !open && firstChange ? "@[960px]:flex-nowrap" : "@[760px]:flex-nowrap")}>
                            <Badge variant="outline" className="shrink-0 gap-1 px-2 py-0.5 text-xs font-medium">
                                {getKindIcon(task.kind)}
                                <span>{t(`tasks.kind.${task.kind}`)}</span>
                            </Badge>
                            <Button asChild variant="link" className="order-1 h-auto min-w-0 basis-full shrink justify-start @[760px]:order-none @[760px]:basis-auto overflow-hidden p-0 text-sm font-semibold text-foreground">
                                <Link className="truncate transition-colors hover:text-primary" title={task.target_label} to={task.kind === "fetch" ? "/trackers" : "/executors"}>
                                    <span className="truncate">{task.target_label}</span>
                                </Link>
                            </Button>
                            <span className="shrink-0 font-mono text-xs text-muted-foreground/80">#{task.id}</span>
                            {!open && firstChange && (
                                <span className="order-2 min-w-0 basis-full truncate text-xs tabular-nums text-muted-foreground @[960px]:max-w-[50%] @[960px]:basis-auto" title={firstChange.same_tag_update ? firstChange.to_version : `${firstChange.from_version} → ${firstChange.to_version}`}>
                                    {firstChange.service && firstChange.service !== task.target_label && `${firstChange.service} · `}
                                    {firstChange.same_tag_update ? t("dashboard.sameTagUpdate") : compactVersionChange(firstChange.from_version, firstChange.to_version)}
                                    {changes.length > 1 && ` +${changes.length - 1}`}
                                </span>
                            )}
                        </div>
                        <div data-testid="task-summary-state" className="col-span-2 col-start-1 row-start-2 flex flex-wrap items-center gap-1.5 @[760px]:col-span-1 @[760px]:col-start-2 @[760px]:row-start-1">
                            {retryingCheck ? (
                                <Badge variant="warning">{t("tasks.precheckRetry")}</Badge>
                            ) : task.state === "queued" && !task.approval_pending && !task.error_code && task.run_now_requested_at != null ? (
                                <Badge variant="info">{t("tasks.runNowPriority")}</Badge>
                            ) : (
                                <TaskStateBadge state={task.state} phase={task.result?.phase} waitingFor={task.error_code} review={task.approval_pending ? (planBlocked ? "blocked" : "pending") : undefined} />
                            )}
                            {task.failure_status === "processing" && <Badge variant="info">{t("tasks.category.processing")}</Badge>}
                            {resolution && <Badge variant="secondary">{t("tasks.failure.resolved")}</Badge>}
                            {showAttempts && (
                                <span data-testid="task-summary-attempts" className="shrink-0 rounded bg-warning/10 px-1.5 py-0.5 text-xs font-medium tabular-nums text-warning">
                                    {t("tasks.attempts", { count: task.attempts, total: task.max_retries + 1 })}
                                </span>
                            )}
                        </div>
                        <div data-testid="task-summary-time" className={cn("col-span-2 col-start-1 row-start-3 flex min-w-0 items-center gap-1 text-xs text-muted-foreground tabular-nums @[760px]:col-span-1 @[760px]:col-start-3 @[760px]:row-start-1", waiting && "font-medium text-warning")} title={timeLabel}>
                            {waiting ? <Timer className="size-3 shrink-0" aria-hidden="true" /> : <Clock className="size-3 shrink-0" aria-hidden="true" />}
                            <time className="truncate" dateTime={new Date(summaryTime * 1000).toISOString()} aria-label={waiting ? timeLabel : undefined}>
                                {retryingCheck ? t("tasks.nextCheck", { time: new Date(summaryTime * 1000).toLocaleTimeString(i18n.language, { hour12: false }) }) : time(summaryTime)}
                            </time>
                        </div>
                        <CollapsibleTrigger asChild>
                            <Button variant="ghost" size="icon" className="col-start-2 row-start-1 size-8 justify-self-end @[760px]:col-start-4" aria-label={t("tasks.details", { id: task.id })}>
                                <ChevronDown className={cn("size-4 transition-transform duration-200", open && "rotate-180")} />
                            </Button>
                        </CollapsibleTrigger>
                    </div>
                    {!open && summaryNote && (
                        <p
                            data-testid="task-summary-note"
                            role={summaryNote.role}
                            title={summaryNote.text}
                            onClick={() => setOpen(true)}
                            className={cn(
                                "mt-1.5 cursor-pointer truncate text-xs",
                                summaryNote.tone === "destructive"
                                    ? "font-medium text-destructive"
                                    : summaryNote.tone === "warning"
                                      ? "text-warning"
                                      : "text-muted-foreground",
                            )}
                        >
                            {summaryNote.text}
                        </p>
                    )}
                    <CollapsibleContent>
                        <div className={cn("mt-3 border-t border-border/60", task.kind === "deploy" ? "flex flex-col gap-3 pt-3" : "space-y-3 pt-4")}>
                            {!!detailChanges?.length && <div className="min-w-0 space-y-1 text-xs [overflow-wrap:anywhere]">
                                {detailChanges.map(({ service, from_version: from, to_version: to, same_tag_update, current_digest, target_digest }, index) => (
                                    <div key={service || index} className="flex flex-wrap items-baseline gap-x-2 gap-y-1">
                                        {service && service !== task.target_label && <span className="font-medium">{service}</span>}
                                        {same_tag_update ? <>
                                            <code>{to}</code>
                                            <span className="text-muted-foreground">{t("dashboard.sameTagUpdate")}</span>
                                            {target_digest && <DigestChange current={current_digest} target={target_digest} />}
                                        </> : <>
                                            <code className="text-muted-foreground">{from}</code>
                                            <span>→ <code className="font-medium">{to}</code></span>
                                        </>}
                                    </div>
                                ))}
                            </div>}
                            {task.kind === "deploy" ? (
                                <DeploymentOverview task={task} detail={detail.data} plan={task.approval_pending ? plan.data : undefined} blocked={planBlocked} time={time} />
                            ) : <ReadinessChecks checks={result} />}
                            {detail.data?.blockers?.map(blocker => (
                                <p key={blocker.task_id} className="break-words text-xs text-warning">
                                    <Link className="underline underline-offset-4" to={`/tasks?task=${blocker.task_id}`}>
                                        {t("tasks.blockedBy", { id: blocker.task_id, name: blocker.target_label, reason: t(`tasks.blocker.${blocker.reason}`) })}
                                    </Link>
                                </p>
                            ))}
                            {task.state === "superseded" && task.error_code === "target_applied" && fulfilledBy && (
                                <p className="break-words text-xs text-muted-foreground">
                                    <Link className="underline underline-offset-4" to={`/tasks?task=${fulfilledBy}`}>{t("tasks.fulfilledBy", { id: fulfilledBy })}</Link>
                                </p>
                            )}
                            {baseline && baseline !== "verified" && baseline !== "superseded" && (
                                <div className="flex flex-col items-start gap-2 text-xs">
                                    <p className={cn("font-medium", baselineNeedsReview ? "text-warning" : "text-foreground")}>
                                        {t(`tasks.baseline.${baseline === "needs_attention" ? "review_required" : baseline}`)}
                                    </p>
                                    {baselineDetails?.baseline_reason && <p className="break-words text-muted-foreground">{baselineReason(baselineDetails.baseline_reason)}</p>}
                                    {baselineDetails?.baseline_reason === "evidence_exhausted" && baselineDetails.baseline_last_reason && (
                                        <p className="break-words text-muted-foreground">{t("tasks.baseline.lastCause", { reason: baselineReason(baselineDetails.baseline_last_reason) })}</p>
                                    )}
                                    {baselineStage && ["target", "inspection", "verification"].includes(baselineStage) && (
                                        <p className="text-muted-foreground">{t("tasks.baseline.stage", { stage: t(`tasks.baseline.stages.${baselineStage}`) })}</p>
                                    )}
                                    {baseline === "pending" && !!baselineDetails?.baseline_next_attempt && <p>{t("tasks.nextCheck", { time: time(baselineDetails.baseline_next_attempt) })}</p>}
                                    {canCheckBaseline && baselineDetails && (
                                        <Button variant="outline" size="sm" disabled={baselineRecheck.isPending} onClick={() => baselineRecheck.mutate()}>
                                            {baselineRecheck.isPending ? <Spinner /> : <RefreshCw aria-hidden="true" />}
                                            {t("tasks.baseline.recheck")}
                                        </Button>
                                    )}
                                </div>
                            )}
                            {waiting && task.kind !== "deploy" && <div className="flex items-center gap-1 text-xs text-muted-foreground"><Clock className="size-3" aria-hidden="true" /><time dateTime={new Date(task.created_at * 1000).toISOString()}>{time(task.created_at)}</time></div>}
                            {precheck ? (
                                <p className={cn("break-words text-xs font-medium", waiting ? "text-warning" : "text-destructive")}>{precheck}</p>
                            ) : deploymentError ? <DeploymentError message={deploymentError} /> : task.state !== "cancelled" && !explainedByCheck && task.error_code && !task.approval_pending && !fetchFailure && (
                                <p className={cn("break-words text-xs font-medium", task.state === "failed" || task.state === "needs_attention" ? "text-destructive" : "text-muted-foreground")}>
                                    {task.error_code === "target_applied" ? t("tasks.targetApplied") : taskErrorLabel(t, task.error_code)}
                                    {waiting && ` · ${t("tasks.due", { time: time(task.due_at) })}`}
                                </p>
                            )}
                            {fetchFailure && (result?.source_failures?.length ? (
                                <SourceDiagnostics result={result} />
                            ) : (
                                <p className="whitespace-pre-wrap text-sm [overflow-wrap:anywhere]">{task.message || taskErrorLabel(t, task.error_code || "fetch_failed")}</p>
                            ))}
                            {task.state !== "cancelled" && !explainedByCheck && !deploymentError && !fetchFailure && task.message && task.error_code !== "target_applied" && <p className="whitespace-pre-wrap text-xs text-muted-foreground [overflow-wrap:anywhere]">{task.message}</p>}
                            {task.state === "needs_attention" && !precheck && (
                                <div className="flex items-start gap-2 rounded-lg border border-destructive/30 bg-destructive/10 p-3 text-xs text-destructive">
                                    <AlertTriangle className="mt-0.5 size-4 shrink-0" aria-hidden="true" />
                                    <p className="leading-relaxed">{t("tasks.attention")}</p>
                                </div>
                            )}
                            {detail.isLoading && (
                                <div className="flex items-center gap-2 py-2 text-xs text-muted-foreground">
                                    <Spinner className="size-4" />
                                    <span>{t("common.loading", { defaultValue: "Loading..." })}</span>
                                </div>
                            )}

                            {detail.isError && <p role="alert" className="text-xs text-destructive">{t("common.unexpectedError")}</p>}

                            {task.approval_pending && task.kind === "deploy" && (
                                <div className="space-y-3 text-sm">
                                    {plan.isLoading && <p className="text-muted-foreground">{t("common.loading")}</p>}
                                    {plan.data && summary && (
                                        <>
                                            {externalVersion && <p role="alert" className="font-medium text-warning">{t("tasks.helmExternalChartVersion", externalVersion)}</p>}
                                            {diff?.pins_observed_addresses && <p role="alert" className="font-medium text-warning">{t("tasks.pinsObservedAddresses")}</p>}
                                            {(diff || !!updates?.length) && <h3 className="text-sm font-medium">{t("tasks.planChanges")}</h3>}
                                            {updates?.length ? (
                                                <div className="space-y-1.5">
                                                    <p>{t("dashboard.sameTagUpdate")}{noConfigChanges && ` · ${t("tasks.keepConfiguration")}`}</p>
                                                    {updates.map(update => (
                                                        <p key={update.service ?? update.tag} className="flex flex-wrap items-baseline gap-x-2 text-xs [overflow-wrap:anywhere]">
                                                            {update.service && update.service !== task.target_label && <span>{update.service}</span>}
                                                            <code>{update.tag}</code>
                                                            <DigestChange current={update.current_digest} target={update.target_digest} />
                                                        </p>
                                                    ))}
                                                </div>
                                            ) : noConfigChanges && <p>{t("tasks.diffNoChanges")}</p>}
                                            {diff && diff.lines.length > 0 && (
                                                <ol aria-label={t("tasks.diffTitle")} className="max-h-80 overflow-y-auto rounded-md border border-border font-mono motion-safe:animate-in motion-safe:fade-in motion-safe:duration-150" data-testid="deployment-configuration-diff">
                                                    {diff.lines.map((line, index) => (
                                                        <li key={`${line.path}:${line.operation}:${index}`} className={cn("flex gap-2 px-3 py-1.5", line.operation === "-" ? "bg-destructive/10 text-destructive" : "bg-success/10 text-success")}>
                                                            <span className="shrink-0" aria-label={t(line.operation === "-" ? "executors.rollback.dialog.removed" : "executors.rollback.dialog.added")}>{line.operation}</span>
                                                            <span className="min-w-0 whitespace-pre-wrap [overflow-wrap:anywhere]">{line.path}: {line.redacted ? t("executors.rollback.dialog.hiddenValue") : line.value}</span>
                                                        </li>
                                                    ))}
                                                </ol>
                                            )}
                                            {diff?.truncated && plan.data.reason !== "configuration_diff_incomplete" && <p role="alert" className="text-destructive">{t("tasks.diffIncomplete")}</p>}
                                            {planBlocked && <p role="alert" className="text-destructive">{t("tasks.planBlockedHelp")}</p>}
                                            <p className="flex flex-wrap gap-x-1 text-muted-foreground">
                                                {scope && <span>{t("tasks.planRecovery", { scope: t(`tasks.recoveryScopes.${scope}`, { defaultValue: scope }) })}</span>}
                                                <span>{t("tasks.planNoData")}</span>
                                            </p>
                                        </>
                                    )}
                                    {planError && <p role="alert" className="text-destructive">{t(planError)}</p>}
                                    <div className="flex flex-wrap items-center justify-end gap-2">
                                        {plan.data && summary && (
                                            <details className="mr-auto min-w-0 text-muted-foreground @max-[410px]:basis-full open:basis-full">
                                                <summary className="w-fit cursor-pointer py-1 font-medium text-foreground">{t("tasks.planDetails")}</summary>
                                                <div className="mt-1 space-y-1 [overflow-wrap:anywhere]">
                                                    {summary.identity_key && <p>{t("tasks.planIdentity", { identity: summary.identity_key })}</p>}
                                                    {plan.data.fingerprint && <p>{t("tasks.planFingerprint", { fingerprint: plan.data.fingerprint })}</p>}
                                                    {diff && <p>{t(`executors.rollback.dialog.scopes.${diff.scope}`, { defaultValue: t("tasks.diffScopeLimited") })}</p>}
                                                    {!!diff?.lines.length && <p>{t("tasks.diffLegend")}</p>}
                                                    {diff && <p>{t("tasks.diffPolicy")}</p>}
                                                </div>
                                            </details>
                                        )}
                                        <Button
                                            size="sm"
                                            variant="outline"
                                            disabled={approve.isPending || plan.isFetching || refreshingPlan}
                                            onClick={async () => {
                                                setRefreshingPlan(true)
                                                try {
                                                    const updated = await api.getDeploymentPlan(task.id, true)
                                                    cache.setQueryData(["tasks", task.id, "deployment-plan"], updated)
                                                    setApprovalError(null)
                                                    toast.info(t("tasks.planRefreshed"))
                                                } catch {
                                                    setApprovalError("tasks.planRefreshFailed")
                                                } finally {
                                                    setRefreshingPlan(false)
                                                }
                                            }}
                                        >
                                            <RefreshCw className={cn("size-3.5", (plan.isFetching || refreshingPlan) && "animate-spin")} aria-hidden="true" />
                                            {t("tasks.refreshPlan")}
                                        </Button>
                                        {plan.data?.state !== "blocked" && (
                                            <Button size="sm" disabled={!plan.data || approve.isPending || refreshingPlan || plan.isFetching || plan.isError || plan.data.state !== "pending" || diff?.truncated === true} onClick={() => approve.mutate()}>
                                                {approve.isPending && <Spinner className="size-3.5" />}
                                                {t("tasks.approvePlan")}
                                            </Button>
                                        )}
                                    </div>
                                </div>
                            )}

                            {resolution && (
                                <div className="min-w-0 space-y-1 text-xs [overflow-wrap:anywhere]">
                                    <p className="text-muted-foreground">{t("tasks.failure.audit", { actor: resolution.actor, time: time(resolution.at) })}</p>
                                    {resolution.note && <p className="whitespace-pre-wrap text-sm">{resolution.note}</p>}
                                </div>
                            )}
                            {task.run_now_requested_at != null && (
                                <p className="break-words text-xs text-muted-foreground">
                                    {t("tasks.runNowAudit", { actor: task.run_now_requested_by, time: time(task.run_now_requested_at) })}
                                </p>
                            )}
                            {task.kind !== "deploy" && detail.data?.triggers && detail.data.triggers.length > 0 && (
                                <div className="flex flex-wrap items-center gap-1.5 text-xs">
                                    <span className="text-muted-foreground">{t("tasks.triggers")}:</span>
                                    {[...new Set(detail.data.triggers.map((trigger) => t(`tasks.trigger.${trigger.trigger_mode}`, { defaultValue: trigger.trigger_mode })))].map((mode) => (
                                        <Badge key={mode} variant="secondary" className="text-[11px] font-normal">
                                            {mode}
                                        </Badge>
                                    ))}
                                </div>
                            )}

                            <div className="flex min-w-0 flex-wrap items-center justify-end gap-2 empty:hidden">
                                {(attempts.length > 0 || sourceRuns.length > 0) && (
                                    <details open={task.kind === "recover"} className={cn("group/history min-w-0 space-y-2 text-xs", task.kind === "deploy" ? "mr-auto open:basis-full" : "basis-full")}>
                                        <summary className="flex w-fit cursor-pointer items-center gap-1.5 font-medium text-muted-foreground hover:text-foreground">
                                            <History className="size-3.5" />
                                            {t("tasks.timeline")}
                                            {task.kind === "deploy" && attempts.length > 1 && <span className="tabular-nums">({attempts.length})</span>}
                                            <ChevronDown className="size-3.5 group-open/history:rotate-180" />
                                        </summary>
                                        {attempts.length > 0 && <ol className="space-y-2 border-l pl-3">
                                            {attempts.map((attempt, index) => {
                                                const failures = task.kind === "fetch" && attempt.result?.source_failures?.length
                                                const current = fetchFailure && index === attempts.length - 1 && attempt.error_code === task.error_code
                                                    && (!failures || result?.source_failures?.length)
                                                return <li key={attempt.id} className="flex flex-wrap items-center gap-x-3 gap-y-1">
                                                    <span className="font-mono font-medium">#{attempt.attempt}</span>
                                                    <span>{t(`tasks.state.${attempt.state}`, { defaultValue: attempt.state })}</span>
                                                    <time className="text-muted-foreground">{time(attempt.started_at)}</time>
                                                    {!current && (failures ? (
                                                        <SourceDiagnostics result={attempt.result} mode="history" />
                                                    ) : attempt.error_code && (
                                                        <span className="text-destructive [overflow-wrap:anywhere]">{taskErrorLabel(t, attempt.error_code)}</span>
                                                    ))}
                                                </li>
                                            })}
                                        </ol>}
                                        {fetchFailure && <SourceDiagnostics result={result} mode="metadata" />}
                                        {sourceRuns.length > 0 && <div className="flex flex-wrap gap-x-3 gap-y-1 text-muted-foreground">
                                            {sourceRuns.map(([source, run]) => <span key={source}>{t("tasks.sourceRun", { source, run })}</span>)}
                                        </div>}
                                    </details>
                                )}

                                {task.kind !== "deploy" && detail.data?.result?.run_id && (
                                    <p className="basis-full font-mono text-xs text-muted-foreground">
                                        {t("tasks.deployRun", { run: detail.data.result.run_id })}
                                    </p>
                                )}

                                {canRecheckReadiness(task) && (
                                    <div className="flex min-w-0 flex-wrap items-center justify-end gap-2">
                                        <Button variant="outline" size="sm" disabled={recheck.isPending || action.isPending} onClick={() => recheck.mutate()}>
                                            {recheck.isPending ? <Spinner className="size-3.5" /> : <RefreshCw className="size-3.5" aria-hidden="true" />}
                                            {t("readiness.recheck")}
                                        </Button>
                                        <p className="text-xs text-muted-foreground">{t("readiness.recheckHelp")}</p>
                                    </div>
                                )}
                                {task.failure_status && !resolution && <ResolveFailure task={task} />}
                                {task.state === "needs_attention" && task.kind !== "fetch" && (
                                    <AlertDialog>
                                        <AlertDialogTrigger asChild>
                                            <Button variant="outline" size="sm" className="border-destructive/40 text-destructive hover:bg-destructive/10" disabled={action.isPending}>
                                                {t(precheck ? "tasks.closePrecheck" : "tasks.resolve")}
                                            </Button>
                                        </AlertDialogTrigger>
                                        <AlertDialogContent>
                                            <AlertDialogHeader>
                                                <AlertDialogTitle>{t(precheck ? "tasks.closePrecheck" : "tasks.resolve")}</AlertDialogTitle>
                                                <AlertDialogDescription>{t(precheck ? "tasks.closePrecheckDescription" : "tasks.resolveDescription")}</AlertDialogDescription>
                                            </AlertDialogHeader>
                                            <AlertDialogFooter>
                                                <AlertDialogCancel>{t("common.cancel")}</AlertDialogCancel>
                                                <AlertDialogAction onClick={() => action.mutate("resolve")}>
                                                    {t(precheck ? "tasks.closePrecheck" : "tasks.resolveConfirm")}
                                                </AlertDialogAction>
                                            </AlertDialogFooter>
                                        </AlertDialogContent>
                                    </AlertDialog>
                                )}
                                {task.can_run_now && (
                                    <AlertDialog>
                                        <AlertDialogTrigger asChild>
                                            <Button size="sm" disabled={action.isPending}>{t("tasks.runNow")}</Button>
                                        </AlertDialogTrigger>
                                        <AlertDialogContent>
                                            <AlertDialogHeader>
                                                <AlertDialogTitle className="break-words">{t("tasks.runNowTitle", { name: task.target_label, id: task.id })}</AlertDialogTitle>
                                                <AlertDialogDescription>{t("tasks.runNowDescription")}</AlertDialogDescription>
                                            </AlertDialogHeader>
                                            <AlertDialogFooter>
                                                <AlertDialogCancel>{t("common.cancel")}</AlertDialogCancel>
                                                <AlertDialogAction disabled={action.isPending} onClick={() => action.mutate("runNow")}>
                                                    {t("tasks.runNowConfirm")}
                                                </AlertDialogAction>
                                            </AlertDialogFooter>
                                        </AlertDialogContent>
                                    </AlertDialog>
                                )}
                                {["queued", "retry_wait", "awaiting_approval"].includes(task.state) && (
                                    <Button
                                        variant="outline"
                                        size="sm"
                                        disabled={action.isPending}
                                        onClick={() => action.mutate("cancel")}
                                    >
                                        {t("common.cancel")}
                                    </Button>
                                )}
                                {task.kind === "fetch" && task.state === "failed" && (
                                    <Button
                                        variant="outline"
                                        size="sm"
                                        className="text-primary hover:bg-primary/10 border-primary/40"
                                        disabled={action.isPending}
                                        onClick={() => action.mutate("retry")}
                                    >
                                        <RefreshCw className="size-3.5" />
                                        {t("tasks.retry")}
                                    </Button>
                                )}
                            </div>
                        </div>
                    </CollapsibleContent>
                </Collapsible>
            </div>
        </div>
    )
})

export default function TasksPage() {
    const { t } = useTranslation()
    const [params, setParams] = useSearchParams()
    const taskParam = params.get("task") ?? ""
    const linkedTaskId = /^[1-9]\d*$/.test(taskParam) && Number.isSafeInteger(Number(taskParam)) ? Number(taskParam) : null
    const linkedTask = useQuery(taskDetailOptions(linkedTaskId))
    const state = categories.find(value => value === params.get("category")) ?? "all"
    const [kind, setKind] = useState("all")
    const { page, setPage, search, setSearch, debouncedSearch, searchPending } = usePagedSearch()
    const [pageSize, setPageSize] = usePageSize(undefined, 50)
    const [clearOpen, setClearOpen] = useState(false)
    const cache = useQueryClient()

    const clearTasks = useMutation({
        mutationFn: () => api.clearFinishedTasks(),
        onSuccess: async ({ cleared }) => {
            setClearOpen(false)
            setPage(1)
            toast.success(t("tasks.cleared", { count: cleared }))
            await cache.invalidateQueries({ queryKey: ["tasks"] })
        },
        onError: () => toast.error(t("tasks.clearFailed")),
    })
    const skip = (page - 1) * pageSize
    const tasks = useQuery({
        ...taskPageOptions({ state, kind, skip, limit: pageSize, search: debouncedSearch }),
        // Keep the current rows while the next page loads instead of flashing a spinner.
        placeholderData: (previous, query) => {
            const filters = query?.queryKey[2] as { state?: string; kind?: string } | undefined
            return filters?.state === state && filters.kind === kind ? previous : undefined
        },
    })

    const pageTasks = tasks.data?.items ?? []
    const total = tasks.data?.total ?? 0
    const activeCount = pageTasks.filter(task => isActiveTask(task.state)).length

    const handlePageSizeChange = (newSize: number) => {
        setPageSize(newSize)
        setPage(1)
    }

    return (
        <div className="flex h-full min-h-0 flex-col gap-4">

            {/* Toolbar — 搜索 + 状态筛选与操作 */}
            <div className="flex flex-none flex-col gap-2.5 rounded-lg border border-border/60 bg-card/60 p-3 shadow-xs sm:flex-row sm:flex-wrap sm:items-center sm:justify-between">
                <div className="grid flex-1 grid-cols-2 items-center gap-2 sm:flex sm:flex-wrap">
                    {/* 搜索框 */}
                    <div className="col-span-2 w-full sm:w-80">
                        <InputGroup>
                            <InputGroupAddon align="inline-start">
                                <InputGroupText>
                                    <Search className="size-4" />
                                </InputGroupText>
                            </InputGroupAddon>
                            <InputGroupInput
                                placeholder={t("tasks.searchPlaceholder")}
                                value={search}
                                onChange={(e) => setSearch(e.target.value)}
                            />
                            {search ? (
                                <InputGroupAddon align="inline-end">
                                    <Button
                                        variant="ghost"
                                        size="icon"
                                        className="size-6"
                                        onClick={() => setSearch("")}
                                        aria-label={t("common.clear")}
                                        title={t("common.clear")}
                                    >
                                        <X className="size-3.5" />
                                    </Button>
                                </InputGroupAddon>
                            ) : null}
                        </InputGroup>
                    </div>

                    <Select value={kind} onValueChange={(value) => { setKind(value); setPage(1) }}>
                        <SelectTrigger className="h-9 min-w-0 w-full sm:w-40 sm:flex-none" aria-label={t("tasks.filterKind")}>
                            <SelectValue />
                        </SelectTrigger>
                        <SelectContent>
                            <SelectItem value="all">{t("tasks.allKinds")}</SelectItem>
                            <SelectItem value="fetch">{t("tasks.kind.fetch")}</SelectItem>
                            <SelectItem value="deploy">{t("tasks.versionUpdate")}</SelectItem>
                        </SelectContent>
                    </Select>
                    <Select
                        value={state}
                        onValueChange={(value) => {
                            setParams(prev => {
                                if (value === "all") prev.delete("category")
                                else prev.set("category", value)
                                return prev
                            }, { replace: true })
                            setPage(1)
                        }}
                    >
                        <SelectTrigger className="h-9 min-w-0 w-full sm:w-40 sm:flex-none" aria-label={t("tasks.filter")}>
                            <SelectValue />
                        </SelectTrigger>
                        <SelectContent>
                            <SelectItem value="all">{t("tasks.all")}</SelectItem>
                            {categories.map((value) => (
                                <SelectItem key={value} value={value}>
                                    {t(`tasks.category.${value}`)}
                                </SelectItem>
                            ))}
                        </SelectContent>
                    </Select>
                </div>

                <div className="flex max-w-full flex-wrap items-center justify-end gap-1 self-end sm:gap-2 sm:self-center">
                    {activeCount > 0 && (
                        <Badge variant="info" className="text-xs gap-1">
                            <span className="relative flex h-1.5 w-1.5">
                                <span className="relative inline-flex h-1.5 w-1.5 rounded-full bg-info-foreground" />
                            </span>
                            {t("tasks.activeTasks", { count: activeCount })}
                        </Badge>
                    )}
                    <span className="hidden text-xs text-muted-foreground sm:inline-block">
                        {t("tasks.totalTasks", { count: total })}
                    </span>
                    {state !== "unresolved" && <AlertDialog open={clearOpen} onOpenChange={open => { if (!clearTasks.isPending) setClearOpen(open) }}>
                        <AlertDialogTrigger asChild>
                            <Button variant="outline" size="sm" className="h-9 max-sm:has-[>svg]:px-2" disabled={clearTasks.isPending}>
                                <ListX className="mr-1 hidden size-3.5 sm:block" aria-hidden="true" />
                                {t("tasks.clearFinished")}
                            </Button>
                        </AlertDialogTrigger>
                        <AlertDialogContent>
                            <AlertDialogHeader>
                                <AlertDialogTitle>{t("tasks.clearTitle")}</AlertDialogTitle>
                                <AlertDialogDescription>{t("tasks.clearDescription")}</AlertDialogDescription>
                            </AlertDialogHeader>
                            <AlertDialogFooter>
                                <AlertDialogCancel disabled={clearTasks.isPending}>{t("common.cancel")}</AlertDialogCancel>
                                <AlertDialogAction disabled={clearTasks.isPending} onClick={event => {
                                    event.preventDefault()
                                    clearTasks.mutate()
                                }}>
                                    {clearTasks.isPending && <Spinner className="size-4" />}
                                    {t("tasks.clearConfirm")}
                                </AlertDialogAction>
                            </AlertDialogFooter>
                        </AlertDialogContent>
                    </AlertDialog>}

                    <Button
                        variant="outline"
                        size="icon"
                        className="h-9 w-9"
                        disabled={tasks.isFetching}
                        onClick={() => void tasks.refetch()}
                        aria-label={t("tasks.refresh")}
                    >
                        <RefreshCw className={cn("size-4", tasks.isFetching && "motion-safe:animate-spin")} />
                    </Button>
                </div>
            </div>

            <div className="flex min-h-52 flex-1 flex-col gap-3" inert={searchPending || tasks.isPlaceholderData} aria-busy={tasks.isFetching}>
                <div className="glass-card flex min-h-0 flex-1 flex-col rounded-xl overflow-hidden">
                    <div className="min-h-0 flex-1 divide-y divide-border/60 overflow-y-auto">
                        {linkedTaskId !== null && (
                            <div>
                                <Button asChild variant="link" size="sm"><Link to="/tasks">{t("common.close")}</Link></Button>
                                {linkedTask.isLoading && <Spinner />}
                                {linkedTask.isError && <QueryErrorState onRetry={() => void linkedTask.refetch()} />}
                                {linkedTask.data && <TaskItem key={linkedTaskId} task={linkedTask.data} initiallyOpen />}
                            </div>
                        )}
                        {tasks.isLoading && <ListSkeleton />}
                        {tasks.isError && <QueryErrorState onRetry={() => void tasks.refetch()} />}
                        {!tasks.isLoading && !tasks.isError && pageTasks.length === 0 && (
                            <div className="flex flex-col items-center justify-center gap-3 p-12 text-center">
                                <Inbox className="size-6 text-muted-foreground" aria-hidden="true" />
                                <p className="text-sm text-muted-foreground">{t(debouncedSearch || kind !== "all" ? "tasks.noMatching" : state === "unresolved" ? "tasks.failure.empty" : "tasks.empty")}</p>
                            </div>
                        )}
                        {pageTasks.filter(task => task.id !== linkedTaskId).map((task) => <TaskItem key={task.id} task={task} />)}
                    </div>
                </div>

                <DataPagination
                    page={page}
                    pageSize={pageSize}
                    total={total}
                    onPageChange={setPage}
                    onPageSizeChange={handlePageSizeChange}
                />
            </div>
        </div>
    )
}
