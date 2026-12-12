import { ReadinessSummary } from "@/components/executors/ReadinessSummary"
import { QueryErrorState } from "@/components/common/QueryErrorState"
import { DataPagination } from "@/components/common/DataPagination"
import { usePageSize } from "@/hooks/use-page-size"
import { useEffect, useState } from "react"
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { Link, useSearchParams } from "react-router"
import { useTranslation } from "react-i18next"
import { taskErrorLabel } from "@/lib/task-errors"
import "@/i18n/version-policy"
import {
    AlertTriangle,
    ArrowDownToLine,
    ChevronDown,
    Clock,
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
import type { QueueTask, TaskState } from "@/api/task-types"
import { Button } from "@/components/ui/button"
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
import { canRecheckReadiness } from "@/lib/readiness"
import {
    InputGroup,
    InputGroupAddon,
    InputGroupInput,
    InputGroupText,
} from "@/components/ui/input-group"

const categories = ["processing", "completed", "failed"] as const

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
        unmanaged: t("tasks.reasonUnmanaged", { defaultValue: "初次纳管目标" }),
        marker_missing: t("tasks.reasonMarkerMissing", { defaultValue: "缺少纳管标记" }),
        foreign_owner: t("tasks.reasonForeignOwner", { defaultValue: "已被其他实例纳管" }),
        target_marker_conflict: t("tasks.reasonConflict", { defaultValue: "纳管标记冲突" }),
        schema_unsupported: t("tasks.reasonSchemaUnsupported", { defaultValue: "纳管版本不支持" }),
        manual_update_review: t("tasks.reasonManualUpdate"),
        configuration_drift: t("tasks.reasonConfigurationDrift"),
        baseline_review_required: t("tasks.baseline.reviewHelp"),
        helm_identity_review_required: t("tasks.reasonHelmIdentityReview"),
        target_identity_changed: t("tasks.reasonTargetIdentityChanged"),
        configuration_diff_incomplete: t("tasks.diffIncomplete"),
    }
    return reasonMap[reason] ?? reason
}

function TaskItem({ task, initiallyOpen = false }: { task: QueueTask; initiallyOpen?: boolean }) {
    const { t, i18n } = useTranslation()
    const [open, setOpen] = useState(initiallyOpen)
    const [approvalError, setApprovalError] = useState<string | null>(null)
    const [refreshingPlan, setRefreshingPlan] = useState(false)
    const cache = useQueryClient()
    const detail = useQuery({
        queryKey: ["tasks", task.id],
        queryFn: () => api.getTask(task.id),
        enabled: open,
        refetchInterval: open ? 5000 : false,
    })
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
            toast.error(t(messageKey))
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
    const baseline = result?.baseline_status
    const baselineReason = (reason: string) => t(`tasks.baseline.reasons.${reason}`, { defaultValue: t("tasks.baseline.reasons.unknown") })
    const baselineStage = result?.baseline_stage
    const fulfilledBy = result?.fulfilled_by_task_id
    const baselineNeedsReview = baseline === "review_required" || baseline === "needs_attention"
    const planBlocked = (plan.data?.state ?? task.result?.deployment_plan_state) === "blocked" || (!plan.data && task.error_code === "target_identity_changed")

    const time = (seconds: number) => new Date(seconds * 1000).toLocaleString(i18n.language)


    const waiting = (task.state === "queued" || task.state === "retry_wait") && !task.approval_pending
    const summaryTime = waiting ? task.due_at : task.created_at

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
                        className="grid min-w-0 cursor-pointer grid-cols-[minmax(0,1fr)_auto] items-center gap-x-3 gap-y-2 @[760px]:grid-cols-[minmax(0,1fr)_9rem_7rem_13rem_2rem]"
                    >
                        <div className="col-start-1 row-start-1 flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1 @[760px]:flex-nowrap">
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
                        </div>
                        <div data-testid="task-summary-state" className="col-start-1 row-start-2 flex items-center @[760px]:col-start-2 @[760px]:row-start-1">
                            {task.state === "queued" && !task.approval_pending && !task.error_code && task.run_now_requested_at != null ? (
                                <Badge variant="info">{t("tasks.runNowPriority")}</Badge>
                            ) : (
                                <TaskStateBadge state={task.state} phase={task.result?.phase} waitingFor={task.error_code} review={task.approval_pending ? (planBlocked ? "blocked" : "pending") : undefined} />
                            )}
                        </div>
                        <div className="contents text-xs text-muted-foreground">
                            <span data-testid="task-summary-attempts" className={cn(
                                "col-start-2 row-start-2 rounded px-1.5 py-0.5 text-center font-medium tabular-nums @[760px]:col-start-3 @[760px]:row-start-1",
                                task.attempts > 1 ? "bg-warning/10 text-warning" : "bg-muted text-muted-foreground",
                            )}>
                                {t("tasks.attempts", { count: task.attempts, total: task.max_retries + 1 })}
                            </span>
                            <div data-testid="task-summary-time" className={cn("col-span-2 col-start-1 row-start-3 flex min-w-0 items-center gap-1 tabular-nums @[760px]:col-span-1 @[760px]:col-start-4 @[760px]:row-start-1", waiting && "font-medium text-warning")} title={waiting ? t("tasks.due", { time: time(summaryTime) }) : time(summaryTime)}>
                                {waiting ? <Timer className="size-3 shrink-0" aria-hidden="true" /> : <Clock className="size-3 shrink-0" aria-hidden="true" />}
                                <time className="truncate" dateTime={new Date(summaryTime * 1000).toISOString()} aria-label={waiting ? t("tasks.due", { time: time(summaryTime) }) : undefined}>{time(summaryTime)}</time>
                            </div>
                        </div>
                        <CollapsibleTrigger asChild>
                            <Button variant="ghost" size="icon" className="col-start-2 row-start-1 size-8 justify-self-end @[760px]:col-start-5" aria-label={t("tasks.details", { id: task.id })}>
                                <ChevronDown className={cn("size-4 transition-transform duration-200", open && "rotate-180")} />
                            </Button>
                        </CollapsibleTrigger>
                    </div>
                    {(task.result?.health_check || task.result?.health_recheck) && (
                        <div className="mt-2 space-y-1">
                            <ReadinessSummary result={task.result?.health_check} recheck={task.result?.readiness_recheck} />
                            <ReadinessSummary result={task.result?.health_recheck} recheck />
                        </div>
                    )}
                    {baseline && (
                        <p className={cn("mt-2 text-xs", baselineNeedsReview ? "text-warning" : "text-muted-foreground")}>
                            {t(`tasks.baseline.${baseline === "needs_attention" ? "review_required" : baseline}`)}
                        </p>
                    )}
                    <CollapsibleContent>
                        <div className="mt-3 space-y-3 border-t border-border/60 pt-4">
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
                                    <p className="text-muted-foreground">{t(baselineNeedsReview ? "tasks.baseline.reviewHelp" : "tasks.baseline.pendingHelp")}</p>
                                    {result?.baseline_reason && <p className="break-words text-muted-foreground">{baselineReason(result.baseline_reason)}</p>}
                                    {result?.baseline_reason === "evidence_exhausted" && result.baseline_last_reason && (
                                        <p className="break-words text-muted-foreground">{t("tasks.baseline.lastCause", { reason: baselineReason(result.baseline_last_reason) })}</p>
                                    )}
                                    {baselineStage && ["target", "inspection", "verification"].includes(baselineStage) && (
                                        <p className="text-muted-foreground">{t("tasks.baseline.stage", { stage: t(`tasks.baseline.stages.${baselineStage}`) })}</p>
                                    )}
                                    {task.result?.baseline_next_attempt && <p>{t("tasks.due", { time: time(task.result.baseline_next_attempt) })}</p>}
                                    {["succeeded", "skipped"].includes(task.state) && (
                                        <Button variant="outline" size="sm" disabled={baselineRecheck.isPending} onClick={() => baselineRecheck.mutate()}>
                                            {baselineRecheck.isPending ? <Spinner /> : <RefreshCw aria-hidden="true" />}
                                            {t("tasks.baseline.recheck")}
                                        </Button>
                                    )}
                                </div>
                            )}
                            {waiting && <div className="flex items-center gap-1 text-xs text-muted-foreground"><Clock className="size-3" aria-hidden="true" /><time dateTime={new Date(task.created_at * 1000).toISOString()}>{time(task.created_at)}</time></div>}
                            {task.error_code && !task.approval_pending && (
                                <p className={cn("break-words text-xs font-medium", task.state === "failed" || task.state === "needs_attention" ? "text-destructive" : "text-muted-foreground")}>
                                    {task.error_code === "target_applied" ? t("tasks.targetApplied") : taskErrorLabel(t, task.error_code)}
                                    {waiting && ` · ${t("tasks.due", { time: time(task.due_at) })}`}
                                </p>
                            )}
                            {task.message && task.error_code !== "target_applied" && <p className="whitespace-pre-wrap break-words text-xs text-muted-foreground">{task.message}</p>}
                            {task.state === "needs_attention" && (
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
                                <div className="space-y-3 rounded-lg border border-warning/35 bg-warning/[0.06] p-3">
                                    <div className="flex items-start gap-2">
                                        <ShieldAlert className="mt-0.5 size-4 shrink-0 text-warning" aria-hidden="true" />
                                        <div className="min-w-0 space-y-1">
                                            <p className="text-sm font-semibold text-foreground">{t(planBlocked ? "tasks.planBlockedTitle" : "tasks.approvalRequired")}</p>
                                            {planBlocked ? (
                                                <p role="alert" className="text-xs text-destructive">{t("tasks.planBlockedHelp")}</p>
                                            ) : (
                                                <p className="text-xs text-muted-foreground">{t("tasks.planReviewRequired")}</p>
                                            )}
                                        </div>
                                    </div>
                                    {plan.isLoading && <p className="text-xs text-muted-foreground">{t("common.loading", { defaultValue: "Loading..." })}</p>}
                                    {plan.data && (
                                        <div className="grid gap-1.5 rounded-md border border-border/60 bg-background/50 p-2.5 text-xs">
                                            {plan.data.reason === "version_policy_requires_approval" ? (
                                                <p className="font-medium text-warning">{t("versionPolicy:approval")}</p>
                                            ) : plan.data.reason ? (
                                                <p className="font-medium text-warning">
                                                    {t("tasks.approvalReason", { reason: formatApprovalReason(t, plan.data.reason) })}
                                                </p>
                                            ) : null}
                                            {typeof plan.data.summary.version_policy_reason === "string" && plan.data.summary.version_policy_reason !== plan.data.reason && (
                                                <p className="font-medium text-warning">
                                                    {formatApprovalReason(t, plan.data.summary.version_policy_reason)}
                                                </p>
                                            )}
                                            {plan.data.summary.helm_identity_review?.external_chart_version && (
                                                <p role="alert" className="font-medium text-warning">
                                                    {t("tasks.helmExternalChartVersion", plan.data.summary.helm_identity_review.external_chart_version)}
                                                </p>
                                            )}
                                            <p>{t("tasks.planTarget", { target: plan.data.summary.target_label ?? task.target_label })}</p>
                                            <p className="break-all">{t("tasks.planIdentity", { identity: plan.data.summary.identity_key ?? "—" })}</p>
                                            {plan.data.fingerprint && (
                                                <p className="break-all font-mono text-[11px] text-muted-foreground">
                                                    <span className="font-sans text-xs font-medium text-foreground">{t("tasks.planFingerprint", { fingerprint: "" }).replace(/[:：]/g, "")}：</span>
                                                    {plan.data.fingerprint}
                                                </p>
                                            )}
                                            <p>{t("tasks.planRecovery", { scope: plan.data.summary.recovery_scope ?? "—" })}</p>
                                            {plan.data.expires_at && (
                                                <p className="text-muted-foreground">{t("tasks.approvalExpires", { time: time(plan.data.expires_at) })}</p>
                                            )}
                                            <p className="text-muted-foreground">{t("tasks.planNoData")}</p>
                                        </div>
                                    )}
                                    {plan.data?.summary.configuration_diff && (
                                        <section aria-label={t("tasks.diffTitle")} className="flex min-w-0 flex-col gap-2">
                                            <h3 className="text-sm font-medium">{t("tasks.diffTitle")}</h3>
                                            {plan.data.summary.configuration_diff.lines.length > 0 && (
                                                <p className="text-xs text-muted-foreground">{t("tasks.diffLegend")}</p>
                                            )}
                                            <p className="text-xs">{t(`executors.rollback.dialog.scopes.${plan.data.summary.configuration_diff.scope}`, { defaultValue: t("tasks.diffScopeLimited") })}</p>
                                            {plan.data.summary.configuration_diff.lines.length ? (
                                                <ol className="max-h-80 overflow-y-auto rounded-md border border-border text-xs font-mono" data-testid="deployment-configuration-diff">
                                                    {plan.data.summary.configuration_diff.lines.map((line, index) => (
                                                        <li key={`${line.path}:${line.operation}:${index}`} className={cn("flex gap-2 px-3 py-1.5", line.operation === "-" ? "bg-destructive/10 text-destructive" : "bg-success/10 text-success")}>
                                                            <span className="shrink-0" aria-label={t(line.operation === "-" ? "executors.rollback.dialog.removed" : "executors.rollback.dialog.added")}>{line.operation}</span>
                                                            <span className="min-w-0 whitespace-pre-wrap break-all">{line.path}: {line.redacted ? t("executors.rollback.dialog.hiddenValue") : line.value}</span>
                                                        </li>
                                                    ))}
                                                </ol>
                                            ) : <p className="text-xs">{t("tasks.diffNoChanges")}</p>}
                                            <p className="text-xs text-muted-foreground">{t("tasks.diffPolicy")}</p>
                                            {plan.data.summary.configuration_diff.truncated && <p role="alert" className="text-xs text-destructive">{t("tasks.diffIncomplete")}</p>}
                                        </section>
                                    )}
                                    {plan.isError && <p role="alert" className="text-xs text-destructive">{t("common.unexpectedError")}</p>}
                                    {approvalError && <p role="alert" className="text-xs text-destructive">{t(approvalError)}</p>}
                                    <div className="flex flex-wrap justify-end gap-2 pt-1">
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
                                                    toast.error(t("tasks.planRefreshFailed"))
                                                } finally {
                                                    setRefreshingPlan(false)
                                                }
                                            }}
                                        >
                                            <RefreshCw className={cn("size-3.5", (plan.isFetching || refreshingPlan) && "animate-spin")} aria-hidden="true" />
                                            {t("tasks.refreshPlan")}
                                        </Button>
                                        {plan.data?.state !== "blocked" && (
                                        <Button size="sm" disabled={!plan.data || approve.isPending || refreshingPlan || plan.isFetching || plan.isError || plan.data.state !== "pending" || plan.data.summary.configuration_diff?.truncated === true} onClick={() => approve.mutate()}>
                                            {approve.isPending && <Spinner className="size-3.5" />}
                                            {t("tasks.approvePlan")}
                                        </Button>
                                        )}
                                    </div>
                                </div>
                            )}

                            {task.run_now_requested_at != null && (
                                <p className="break-words text-xs text-muted-foreground">
                                    {t("tasks.runNowAudit", { actor: task.run_now_requested_by, time: time(task.run_now_requested_at) })}
                                </p>
                            )}
                            {detail.data?.triggers && detail.data.triggers.length > 0 && (
                                <div className="flex flex-wrap items-center gap-1.5 text-xs">
                                    <span className="text-muted-foreground">{t("tasks.triggers")}:</span>
                                    {[...new Set(detail.data.triggers.map((trigger) => t(`tasks.trigger.${trigger.trigger_mode}`, { defaultValue: trigger.trigger_mode })))].map((mode) => (
                                        <Badge key={mode} variant="secondary" className="text-[11px] font-normal">
                                            {mode}
                                        </Badge>
                                    ))}
                                </div>
                            )}

                            {detail.data?.attempt_history && detail.data.attempt_history.length > 0 && (
                                <div className="space-y-2">
                                    <div className="flex items-center gap-1.5 text-xs font-semibold text-foreground">
                                        <History className="size-3.5 text-primary" />
                                        <span>{t("tasks.timeline")}</span>
                                    </div>
                                    <ol className="space-y-1.5 rounded-lg border border-border/50 bg-muted/20 p-2.5 text-xs">
                                        {detail.data.attempt_history.map((attempt) => (
                                            <li key={attempt.id} className="flex flex-wrap items-center gap-x-3 gap-y-1">
                                                <span className="font-mono font-medium">#{attempt.attempt}</span>
                                                <span className="text-muted-foreground">·</span>
                                                <span className="font-medium text-foreground">
                                                    {t(`tasks.state.${attempt.state}`, { defaultValue: attempt.state })}
                                                </span>
                                                <time className="text-muted-foreground/80">{time(attempt.started_at)}</time>
                                                {attempt.error_code && (
                                                    <span className="rounded bg-destructive/10 px-1 py-0.5 text-[11px] text-destructive break-all">
                                                        {taskErrorLabel(t, attempt.error_code)}
                                                    </span>
                                                )}
                                            </li>
                                        ))}
                                    </ol>
                                </div>
                            )}

                            {detail.data?.result?.source_fetch_run_ids && Object.keys(detail.data.result.source_fetch_run_ids).length > 0 && (
                                <div className="flex flex-wrap items-center gap-2">
                                    {Object.entries(detail.data.result.source_fetch_run_ids).map(([source, run]) => (
                                        <Badge key={source} variant="outline" className="text-xs font-normal text-muted-foreground">
                                            {t("tasks.sourceRun", { source, run })}
                                        </Badge>
                                    ))}
                                </div>
                            )}

                            {detail.data?.result?.run_id && (
                                <p className="text-xs text-muted-foreground font-mono">
                                    {t("tasks.deployRun", { run: detail.data.result.run_id })}
                                </p>
                            )}

                            <div className="flex flex-wrap justify-end gap-2 pt-1">
                                {canRecheckReadiness(task) && (
                                    <div className="flex min-w-0 flex-col items-end gap-1">
                                        <Button variant="outline" size="sm" disabled={recheck.isPending || action.isPending} onClick={() => recheck.mutate()}>
                                            {recheck.isPending ? <Spinner className="size-3.5" /> : <RefreshCw className="size-3.5" aria-hidden="true" />}
                                            {t("readiness.recheck")}
                                        </Button>
                                        <p className="text-xs text-muted-foreground">{t("readiness.recheckHelp")}</p>
                                    </div>
                                )}
                                {task.state === "needs_attention" && task.kind !== "fetch" && (
                                    <AlertDialog>
                                        <AlertDialogTrigger asChild>
                                            <Button variant="outline" size="sm" className="border-destructive/40 text-destructive hover:bg-destructive/10" disabled={action.isPending}>
                                                {t("tasks.resolve")}
                                            </Button>
                                        </AlertDialogTrigger>
                                        <AlertDialogContent>
                                            <AlertDialogHeader>
                                                <AlertDialogTitle>{t("tasks.resolve")}</AlertDialogTitle>
                                                <AlertDialogDescription>{t("tasks.resolveDescription")}</AlertDialogDescription>
                                            </AlertDialogHeader>
                                            <AlertDialogFooter>
                                                <AlertDialogCancel>{t("common.cancel")}</AlertDialogCancel>
                                                <AlertDialogAction onClick={() => action.mutate("resolve")}>
                                                    {t("tasks.resolveConfirm")}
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
}

export default function TasksPage() {
    const { t } = useTranslation()
    const [params] = useSearchParams()
    const taskParam = params.get("task") ?? ""
    const linkedTaskId = /^[1-9]\d*$/.test(taskParam) && Number.isSafeInteger(Number(taskParam)) ? Number(taskParam) : null
    const linkedTask = useQuery({
        queryKey: ["tasks", linkedTaskId],
        queryFn: () => api.getTask(linkedTaskId!),
        enabled: linkedTaskId !== null,
        refetchInterval: 5000,
    })
    const [state, setState] = useState("all")
    const [kind, setKind] = useState("all")
    const [search, setSearch] = useState("")
    const [debouncedSearch, setDebouncedSearch] = useState("")
    const [page, setPage] = useState(1)
    const [pageSize, setPageSize] = usePageSize(undefined, 50)
    const [clearOpen, setClearOpen] = useState(false)
    const cache = useQueryClient()

    useEffect(() => {
        const timer = setTimeout(() => setDebouncedSearch(search.trim()), 300)
        return () => clearTimeout(timer)
    }, [search])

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
        queryKey: ["tasks", "page", { state, kind, skip, limit: pageSize, search: debouncedSearch }],
        queryFn: () => api.getTaskPage({
            category: state === "all" ? undefined : state,
            kind: kind === "all" ? undefined : kind,
            offset: skip,
            limit: pageSize,
            search: debouncedSearch || undefined,
        }),
        refetchInterval: 5000,
        // Keep the current rows while the next page loads instead of flashing a spinner.
        placeholderData: (previous, query) => {
            const filters = query?.queryKey[2] as { state?: string; kind?: string } | undefined
            return filters?.state === state && filters.kind === kind ? previous : undefined
        },
    })

    const pageTasks = tasks.data?.items ?? []
    const total = tasks.data?.total ?? 0
    const activeCount = pageTasks.filter((t) => ["queued", "running", "retry_wait"].includes(t.state)).length

    const handlePageSizeChange = (newSize: number) => {
        setPageSize(newSize)
        setPage(1)
    }

    return (
        <div className="flex h-full min-h-0 flex-col gap-4">

            {/* Toolbar — 搜索 + 状态筛选与操作 */}
            <div className="flex flex-none flex-col gap-2.5 rounded-lg border border-border/60 bg-card/60 p-3 shadow-xs sm:flex-row sm:flex-wrap sm:items-center sm:justify-between">
                <div className="flex flex-1 flex-wrap items-center gap-2">
                    {/* 搜索框 */}
                    <div className="w-full min-w-[14rem] sm:w-64">
                        <InputGroup>
                            <InputGroupAddon align="inline-start">
                                <InputGroupText>
                                    <Search className="size-4" />
                                </InputGroupText>
                            </InputGroupAddon>
                            <InputGroupInput
                                placeholder={t("tasks.searchPlaceholder")}
                                value={search}
                                onChange={(e) => {
                                    setSearch(e.target.value)
                                    setPage(1)
                                }}
                            />
                            {search ? (
                                <InputGroupAddon align="inline-end">
                                    <Button
                                        variant="ghost"
                                        size="icon"
                                        className="size-6"
                                        onClick={() => {
                                            setSearch("")
                                            setPage(1)
                                        }}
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
                            setState(value)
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

                <div className="flex items-center gap-2 self-end sm:self-center">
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
                    <AlertDialog open={clearOpen} onOpenChange={open => { if (!clearTasks.isPending) setClearOpen(open) }}>
                        <AlertDialogTrigger asChild>
                            <Button variant="outline" size="sm" className="h-9" disabled={clearTasks.isPending}>
                                <ListX className="size-3.5 mr-1" aria-hidden="true" />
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
                    </AlertDialog>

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

            <div className="flex min-h-0 flex-1 flex-col gap-3">
                <div className="glass-card flex min-h-0 flex-1 flex-col rounded-xl overflow-hidden">
                    <div className="min-h-0 flex-1 divide-y divide-border/60 overflow-y-auto overscroll-contain" aria-busy={tasks.isFetching}>
                        {linkedTaskId !== null && (
                            <div>
                                <Button asChild variant="link" size="sm"><Link to="/tasks">{t("common.close")}</Link></Button>
                                {linkedTask.isLoading && <Spinner />}
                                {linkedTask.isError && <QueryErrorState onRetry={() => void linkedTask.refetch()} />}
                                {linkedTask.data && <TaskItem key={linkedTaskId} task={linkedTask.data} initiallyOpen />}
                            </div>
                        )}
                        {tasks.isLoading && (
                            <div className="flex flex-col items-center justify-center gap-2 py-12 text-muted-foreground">
                                <Spinner className="size-6" />
                                <span className="text-sm">{t("common.loading")}</span>
                            </div>
                        )}
                        {tasks.isError && <QueryErrorState onRetry={() => void tasks.refetch()} />}
                        {!tasks.isLoading && !tasks.isError && pageTasks.length === 0 && (
                            <div className="flex flex-col items-center justify-center gap-3 p-12 text-center">
                                <Inbox className="size-6 text-muted-foreground" aria-hidden="true" />
                                <p className="text-sm text-muted-foreground">{t(debouncedSearch ? "tasks.noMatching" : "tasks.empty")}</p>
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
