import { useEffect, useReducer } from "react"
import { Close as PopoverClose } from "@radix-ui/react-popover"
import { Link } from "react-router"
import { useTranslation } from "react-i18next"
import { formatDistanceToNow } from "date-fns"
import { enUS, zhCN } from "date-fns/locale"
import { Circle, CircleHelp, Clock3, Copy, Loader2, Pause, Timer, X } from "lucide-react"
import { toast } from "sonner"
import type { AggregateTracker, TrackerChannel } from "@/api/types"
import { Button } from "@/components/ui/button"
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover"
import { useDateFormatter } from "@/hooks/use-date-formatter"
import { taskErrorLabel } from "@/lib/task-errors"

const indicators = {
    healthy: [Circle, "size-2 fill-current text-success"],
    pending: [Circle, "size-2.5 text-muted-foreground"],
    disabled: [Pause, "size-3 fill-current text-muted-foreground"],
    queued: [Clock3, "size-3 text-muted-foreground"],
    running: [Loader2, "size-3 motion-safe:animate-spin text-info"],
    retry_wait: [Timer, "size-3 text-warning"],
    failed: [Circle, "size-2 fill-current text-destructive"],
} as const

export function LastTrackerCheck({ value }: { value: string | null }) {
    const { t, i18n } = useTranslation()
    const formatDate = useDateFormatter()
    const [, refresh] = useReducer(count => count + 1, 0)
    useEffect(() => {
        if (!value) return
        const timer = window.setInterval(refresh, 60_000)
        return () => window.clearInterval(timer)
    }, [value])
    if (!value || !Number.isFinite(Date.parse(value))) return null
    const time = formatDistanceToNow(new Date(value), { addSuffix: true, locale: i18n.language === "zh" ? zhCN : enUS })
    return <time className="block text-xs text-muted-foreground" dateTime={value} title={formatDate(value, "yyyy-MM-dd HH:mm:ss")}>
        {t("trackers.status.recent", { time })}
    </time>
}

interface Props {
    tracker: AggregateTracker
    source?: TrackerChannel
}

export function TrackerCheckStatus({ tracker, source }: Props) {
    const { t } = useTranslation()
    const { status } = tracker
    const sourceCheck = source && status.source_checks?.find(item => item.source_id === source.id)
    const check = source ? sourceCheck : status
    const active = status.active_checks?.find(task => {
        if (!source) return true
        if (source.id == null || !task.source_ids?.includes(source.id)) return false
        // A whole task can be waiting to retry even though this source succeeded.
        return task.state !== "retry_wait" || task.task_id === sourceCheck?.task_id
    })
    const failures = status.source_checks?.filter(item => item.error
        && (!source || item.source_id === source.id)
        && (!active || active.task_id === item.task_id)
        && tracker.sources.some(s => s.enabled && s.id === item.source_id)) ?? []
    const state = active?.state ?? (!tracker.enabled || source?.enabled === false ? "disabled"
        : check?.error || failures.length ? "failed" : check?.last_check ? "healthy" : "pending")
    const [Icon, className] = indicators[state]
    const name = source?.source_key ?? tracker.name
    const showError = state === "failed" || state === "retry_wait"
    const details = failures.length ? failures : [{ source_id: source?.id, upstream: undefined,
        error: active ? active.error : check?.error, task_id: active?.task_id }]

    async function copyMessage(message: string) {
        try {
            await navigator.clipboard.writeText(message)
            toast.success(t("common.copied"))
        } catch {
            toast.error(t("common.unexpectedError"))
        }
    }

    return <span className="inline-flex shrink-0 items-center gap-1 whitespace-nowrap align-middle text-[11px] font-medium">
        <Icon aria-hidden className={className} />
        <span className={state === "failed" ? "text-destructive" : state === "retry_wait" ? "text-warning" : "text-muted-foreground"}>
            {t(`trackers.status.${state}`)}
        </span>
        {showError && <Popover key={name}>
            <PopoverTrigger asChild>
                <Button type="button" variant="ghost" size="icon" className="-mx-1 size-6 text-muted-foreground" aria-label={t("trackers.status.details", { name })} onClick={event => event.stopPropagation()}>
                    <CircleHelp className="size-3.5" />
                </Button>
            </PopoverTrigger>
            <PopoverContent aria-label={t("trackers.status.details", { name })} className="relative max-h-[min(70dvh,var(--radix-popover-content-available-height))] w-80 max-w-[calc(100vw-1.5rem)] overflow-y-auto p-3" onClick={event => event.stopPropagation()}>
                <PopoverClose asChild>
                    <Button type="button" variant="ghost" size="icon" className="absolute right-1.5 top-1.5 size-7" aria-label={t("common.close")}><X /></Button>
                </PopoverClose>
                <h3 className="mb-2 pr-6 text-sm font-semibold">{t("trackers.status.errorTitle")}</h3>
                {details.map(item => {
                    const code = item.error && /^[a-z][a-z0-9_]{0,63}$/.test(item.error) ? item.error : "fetch_failed"
                    const message = item.upstream?.message || taskErrorLabel(t, code)
                    const label = !source && tracker.sources.length > 1 && tracker.sources.find(s => s.id === item.source_id)?.source_key
                    return <div key={item.source_id ?? tracker.name} className="space-y-1 text-xs [overflow-wrap:anywhere] [&+div]:mt-2 [&+div]:border-t [&+div]:pt-2">
                        {label && <p className="font-medium text-muted-foreground">{label}</p>}
                        <div className="flex items-start gap-2">
                            <p dir="auto" className="min-w-0 flex-1 text-sm leading-snug">{message}</p>
                            <Button type="button" variant="ghost" size="icon" className="-mr-1 -mt-1 size-7 shrink-0 text-muted-foreground" title={t("trackers.status.copyMessage")} aria-label={t("trackers.status.copyMessage")} onClick={() => copyMessage(message)}><Copy className="size-3.5" /></Button>
                        </div>
                        {item.task_id && <Link className="inline-block pt-1 text-primary underline-offset-4 hover:underline" to={`/tasks?task=${item.task_id}`}>{t("trackers.status.task", { id: item.task_id })}</Link>}
                    </div>
                })}
            </PopoverContent>
        </Popover>}
    </span>
}

