import { useTranslation } from "react-i18next"

interface Checks {
    health_check?: unknown
    initial_readiness_failure?: unknown
    health_recheck?: unknown
    readiness_recheck?: boolean
}

export function ReadinessChecks({ checks }: { checks?: Checks | null }) {
    if (!checks) return null
    // A successful recheck can replace health_check on the original task.
    const initial = checks.initial_readiness_failure ?? checks.health_check
    if (checks.health_recheck) {
        return <div className="space-y-1.5">
            <ReadinessSummary result={checks.health_recheck} label="latestRecheck" />
            <ReadinessSummary result={initial} label="initialCheck" muted />
        </div>
    }
    const label = checks.readiness_recheck ? "latestRecheck" : "summary"
    return <ReadinessSummary result={initial} label={label} />
}
/** Accept legacy diagnostics without inventing a health result for missing data. */
export function ReadinessSummary({ result, label = "summary", muted = false }: { result?: unknown; label?: "summary" | "initialCheck" | "latestRecheck"; muted?: boolean }) {
    const { t } = useTranslation()
    if (!result || typeof result !== "object") return null
    const data = result as Record<string, unknown>
    if (typeof data.outcome !== "string") return null
    const fallback = (value: string, key: "method" | "messages") => /^[a-z][a-z0-9_]*$/.test(value) ? t(`readiness.${key}.other`) : value
    const translateReason = (value: string) => t(`readiness.messages.${value}`, { defaultValue: fallback(value, "messages") })
    const services = Array.isArray(data.services) ? data.services.filter((item): item is Record<string, unknown> => !!item && typeof item === "object") : []
    const outcome = (value: unknown) => typeof value === "string" ? t(`readiness.outcome.${value}`, { defaultValue: t("readiness.outcome.unknown") }) : "—"
    return <div className={muted ? "min-w-0 space-y-1 border-t border-border/50 pt-1.5 text-xs [overflow-wrap:anywhere]" : "min-w-0 space-y-1.5 py-1 text-xs [overflow-wrap:anywhere]"} role={data.outcome === "pending" ? "status" : undefined}>
        <div className="flex flex-wrap items-baseline gap-x-3 gap-y-1 text-muted-foreground tabular-nums">
            <span className={muted ? "text-muted-foreground" : "font-medium text-foreground"}>{t(`readiness.${label}`)}: {outcome(data.outcome)}</span>
            {typeof data.update_duration_seconds === "number" && Number.isFinite(data.update_duration_seconds) && <span>{t("readiness.updateElapsed", { count: Math.round(data.update_duration_seconds) })}</span>}
            {typeof data.elapsed_seconds === "number" && Number.isFinite(data.elapsed_seconds) && <span>{t("readiness.elapsed", { count: Math.round(data.elapsed_seconds) })}</span>}
        </div>
        {data.message === "image_pull_retrying" && <p>{translateReason(data.message)}</p>}
        {data.service_interruption_risk === true && <p className="font-medium text-destructive" role="alert">{t("readiness.messages.recreate_interruption")}</p>}
        {services.length > 0 && <ul className="space-y-1 text-muted-foreground">
            {services.map((service, index) => {
                const name = service.service === "Application probe" ? t("readiness.messages.application_probe") : service.service
                const message = service.message === "Running; no healthcheck configured" ? "running_no_healthcheck" : service.message
                const stateOnly = message === "running_no_healthcheck"
                const method = typeof service.method === "string" && service.method && !(stateOnly && service.method === "runtime_state")
                    ? t(`readiness.method.${service.method}`, { defaultValue: fallback(service.method, "method") }) : ""
                const reason = typeof message === "string" && message && !(message === "image_pull_retrying" && data.message === message) ? translateReason(message) : ""
                const running = stateOnly && service.status === "healthy"
                return <li key={index} className="flex flex-wrap items-baseline gap-x-2 gap-y-0.5">
                    <span className="min-w-0 font-medium text-foreground">{typeof name === "string" ? name : "—"}</span>
                    {(running || services.length > 1 || service.status !== data.outcome) && (
                        <span className={service.status === "healthy" ? "text-success" : service.status === "unhealthy" || service.status === "timeout" ? "text-destructive" : "text-foreground"}>
                            {running ? t("readiness.running") : outcome(service.status)}
                        </span>
                    )}
                    {method && <span>{method}</span>}
                    {reason && <span>{reason}</span>}
                    {typeof service.status_code === "number" && <span>{t("readiness.messages.status_code", { code: service.status_code })}</span>}
                </li>
            })}
        </ul>}
    </div>
}
