import { useState } from "react"
import { CircleAlert, CircleCheck, CircleHelp, CircleMinus, CircleX, Clock, TimerOff, TriangleAlert } from "lucide-react"
import { useTranslation } from "react-i18next"
import { Button } from "@/components/ui/button"
import { cn } from "@/lib/utils"
import { readinessReason } from "@/lib/task-errors"
import { isRunningOnly, isRuntimeOnly } from "@/lib/readiness"

const serviceLimit = 5

function readinessIcon(outcome: string): [typeof CircleCheck, string] {
    switch (outcome) {
        case "healthy": return [CircleCheck, "text-success"]
        case "unhealthy": return [CircleX, "text-destructive"]
        case "timeout": return [TimerOff, "text-destructive"]
        case "pending": return [Clock, "text-info"]
        case "degraded": return [TriangleAlert, "text-warning"]
        case "superseded": return [CircleAlert, "text-warning"]
        case "unsupported":
        case "not_checked": return [CircleMinus, "text-muted-foreground"]
        default: return [CircleHelp, "text-warning"]
    }
}

interface Checks {
    health_check?: unknown
    initial_readiness_failure?: unknown
    health_recheck?: unknown
    readiness_recheck?: boolean
}

export function ReadinessChecks({ checks, deployment = false }: { checks?: Checks | null; deployment?: boolean }) {
    if (!checks) return null
    // A successful recheck can replace health_check on the original task.
    const initial = checks.initial_readiness_failure ?? checks.health_check
    if (checks.health_recheck) {
        return <div className="space-y-1.5">
            <ReadinessSummary deployment={deployment} result={checks.health_recheck} label="latestRecheck" />
            <ReadinessSummary deployment={deployment} result={initial} label="initialCheck" muted />
        </div>
    }
    const label = checks.readiness_recheck ? "latestRecheck" : "summary"
    return <ReadinessSummary deployment={deployment} result={initial} label={label} />
}
/** Accept legacy diagnostics without inventing a health result for missing data. */
export function ReadinessSummary({ result, label = "summary", muted = false, deployment = false }: { result?: unknown; label?: "summary" | "initialCheck" | "latestRecheck"; muted?: boolean; deployment?: boolean }) {
    const { t } = useTranslation()
    const [expanded, setExpanded] = useState(false)
    if (!result || typeof result !== "object") return null
    const data = result as Record<string, unknown>
    if (typeof data.outcome !== "string") return null
    const [Icon, tone] = readinessIcon(data.outcome)
    const fallback = (value: string, key: "method" | "messages") => /^[a-z][a-z0-9_]*$/.test(value) ? t(`readiness.${key}.other`) : value
    const translateReason = (value: string) => t(`readiness.messages.${value}`, { defaultValue: fallback(value, "messages") })
    const diagnostic = readinessReason(t, data.message)
    const services = Array.isArray(data.services) ? data.services.filter((item): item is Record<string, unknown> => !!item && typeof item === "object") : []
    const targets = services.filter(s => s.service !== "Application probe")
    const runningCount = targets.filter(s => s.status === "healthy" && isRuntimeOnly(s)).length
    const readyCount = targets.filter(s => s.status === "healthy").length - runningCount
    const runningOnly = isRunningOnly(data)
    if (deployment) services.sort((a, b) => Number(a.status === "healthy") - Number(b.status === "healthy"))
    const limited = deployment && services.length > serviceLimit
    const visible = limited && !expanded ? services.slice(0, serviceLimit) : services
    const outcome = (value: unknown) => typeof value === "string" ? t(`readiness.outcome.${value}`, { defaultValue: t("readiness.outcome.unknown") }) : "—"
    return <div className={cn("min-w-0 text-xs [overflow-wrap:anywhere]", muted ? "space-y-1 border-t border-border/50 pt-1.5" : "space-y-1.5", !muted && !deployment && "py-1")} role={data.outcome === "pending" ? "status" : undefined}>
        <div className="flex flex-wrap items-baseline gap-x-3 gap-y-1.5 text-muted-foreground tabular-nums">
            <span className={cn(!muted && "font-medium text-foreground", deployment && "flex items-center gap-1.5", deployment && !muted && "text-sm")}>
                {deployment && <Icon className={cn("shrink-0", muted ? "size-3.5" : ["size-4", tone])} aria-hidden="true" />}
                {t(`readiness.${label}`)}: {runningOnly ? t("readiness.running") : outcome(data.outcome)}
            </span>
            {deployment && targets.length > 1 && (runningCount ? (
                <span>{[readyCount > 0 && t("tasks.readyCount", { count: readyCount }), t("tasks.runningCount", { count: runningCount })].filter(Boolean).join(" · ")}</span>
            ) : <span>{t("tasks.servicesReady", { ready: readyCount, total: targets.length })}</span>)}
            <span className={deployment ? cn("flex flex-wrap gap-x-5 gap-y-1 empty:hidden", !muted && "basis-full") : "contents"}>
                {typeof data.update_duration_seconds === "number" && Number.isFinite(data.update_duration_seconds) && <span>{t("readiness.updateElapsed", { count: Math.round(data.update_duration_seconds) })}</span>}
                {typeof data.elapsed_seconds === "number" && Number.isFinite(data.elapsed_seconds) && <span>{typeof data.timeout_seconds === "number"
                    ? t("readiness.progress", { elapsed: Math.round(data.elapsed_seconds), total: Math.round(data.timeout_seconds) })
                    : t("readiness.elapsed", { count: Math.round(data.elapsed_seconds) })}</span>}
            </span>
        </div>
        {data.message === "image_pull_retrying" && <p>{translateReason(data.message)}</p>}
        {diagnostic && !services.some(s => s.message === data.message) && <p>{diagnostic}</p>}
        {data.service_interruption_risk === true && <p className="font-medium text-destructive" role="alert">{t("readiness.messages.recreate_interruption")}</p>}
        {services.length > 0 && <ul className={deployment ? "@container/services space-y-1.5 text-muted-foreground" : "space-y-1 text-muted-foreground"}>
            {visible.map((service, index) => {
                const name = service.service === "Application probe" ? t("readiness.messages.application_probe") : service.service
                const message = service.message === "Running; no healthcheck configured" ? "running_no_healthcheck" : service.message
                const stateOnly = isRuntimeOnly(service)
                const methodKey = typeof service.method === "string" ? service.method.replace(/^manual_/, "") : ""
                const method = methodKey && !stateOnly ? t(`readiness.method.${methodKey}`, { defaultValue: fallback(methodKey, "method") }) : ""
                const reason = typeof message === "string" && message && message !== "probe_passed" && !(message === "image_pull_retrying" && data.message === message)
                    ? readinessReason(t, message) ?? translateReason(message) : ""
                const running = stateOnly && service.status === "healthy"
                const showStatus = running || services.length > 1 || service.status !== data.outcome
                return <li key={index} className={deployment && showStatus ? "grid grid-cols-[minmax(0,1fr)_auto] items-baseline gap-x-3 gap-y-0.5 @[360px]/services:grid-cols-[minmax(0,2fr)_minmax(0,1fr)_minmax(0,2fr)]" : "flex flex-wrap items-baseline gap-x-2 gap-y-0.5"}>
                    <span className="min-w-0 font-medium text-foreground">{typeof name === "string" ? name : "—"}</span>
                    {showStatus && (
                        <span className={service.status === "healthy" ? "text-success" : service.status === "unhealthy" || service.status === "timeout" ? "text-destructive" : "text-foreground"}>
                            {running ? t("readiness.running") : outcome(service.status)}
                        </span>
                    )}
                    <span className={deployment && showStatus ? "col-span-full flex min-w-0 flex-wrap gap-x-2 empty:hidden @[360px]/services:col-span-1" : "contents"}>
                        {method && <span>{method}</span>}
                        {data.outcome !== "healthy" && typeof service.replicas === "number" && typeof service.ready_replicas === "number" && typeof service.updated_replicas === "number" && (
                            <span>{t("readiness.replicas", { ready: service.ready_replicas, total: service.replicas, updated: service.updated_replicas })}</span>
                        )}
                        {reason && <span>{reason}</span>}
                        {typeof service.status_code === "number" && <span>{t("readiness.messages.status_code", { code: service.status_code })}</span>}
                    </span>
                </li>
            })}
        </ul>}
        {limited && <Button variant="link" className="h-auto px-0 py-1 text-xs" aria-expanded={expanded} onClick={() => setExpanded(!expanded)}>
            {expanded ? t("tasks.fewerServices") : t("tasks.moreServices", { count: services.length - serviceLimit })}
        </Button>}
    </div>
}
