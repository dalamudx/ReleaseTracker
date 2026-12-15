import { Link } from "react-router"
import { useTranslation } from "react-i18next"
import { ChevronRight, Rocket, RotateCcw } from "lucide-react"
import type { RecentExecution } from "@/api/types"
import { useDateFormatter } from "@/hooks/use-date-formatter"
import { Card, CardHeader, CardTitle } from "@/components/ui/card"

function shortVersion(version: string) {
    return version.replace(/sha256:([a-f0-9]{12})[a-f0-9]{52}/gi, "$1…")
}

export function RecentExecutions({ items }: { items: RecentExecution[] }) {
    const { t } = useTranslation()
    const formatDate = useDateFormatter()
    return <Card className="glass-card min-w-0 gap-0 py-0">
        <CardHeader className="flex items-center justify-between px-4 pt-3 pb-1">
            <CardTitle className="text-sm">{t("dashboard.executions")}</CardTitle>
            <Link className="inline-flex items-center text-xs text-primary hover:underline" to="/tasks">{t("dashboard.viewAll")}<ChevronRight className="size-4" /></Link>
        </CardHeader>
        {!items.length ? <p className="p-6 text-center text-xs text-muted-foreground">{t("dashboard.noExecutions")}</p> : (
            <ul className="divide-y divide-border/50">
                {items.map(({ id, kind, target_label, state, updated_at, same_tag_update, from_version: from, to_version: to }) => {
                    const Icon = kind === "recover" ? RotateCcw : Rocket
                    const action = same_tag_update ? t("dashboard.sameTagUpdate") : t(`tasks.kind.${kind}`)
                    const change = from && to && from !== to ? `${shortVersion(from)} → ${shortVersion(to)}` : to && shortVersion(to)
                    const tone = state === "failed" || state === "blocked" || state === "needs_attention" ? "text-destructive" : state === "succeeded" ? "text-success" : "text-muted-foreground"
                    return <li key={id}>
                        <Link to={`/tasks?task=${id}`} className="flex min-h-12 items-center gap-2 px-3 py-1.5 hover:bg-muted/40 sm:px-4">
                            <Icon className="size-4 shrink-0 text-muted-foreground" aria-hidden />
                            <div className="min-w-0 flex-1">
                                <div className="truncate text-sm font-medium" title={target_label}>{target_label}</div>
                                <div className="truncate text-xs text-muted-foreground" title={[from !== to && from, to].filter(Boolean).join(" → ")}>{action}{change && ` · ${change}`}</div>
                            </div>
                            <div className="text-right text-xs">
                                <div className={tone}>{state === "blocked" ? t("tasks.planBlockedTitle") : t(`tasks.state.${state}`)}</div>
                                <time className="tabular-nums text-muted-foreground" title={formatDate(updated_at * 1000)}>{formatDate(updated_at * 1000, "MM/dd HH:mm")}</time>
                            </div>
                        </Link>
                    </li>
                })}
            </ul>
        )}
    </Card>
}
