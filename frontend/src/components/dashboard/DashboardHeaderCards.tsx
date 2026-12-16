import { useTranslation } from "react-i18next"
import { Link } from "react-router"
import { ChevronRight, Clock, Cpu, FolderGit2, History, TriangleAlert } from "lucide-react"
import { Card } from "@/components/ui/card"
import { Skeleton } from "@/components/ui/skeleton"
import type { ReleaseStats } from "@/api/types"
import { useDateFormatter } from "@/hooks/use-date-formatter"

export function DashboardHeaderCards({ stats }: { stats?: ReleaseStats }) {
    const { t } = useTranslation()
    const formatDate = useDateFormatter()
    const latest = stats?.latest_update
    const cards = [
        { to: "/trackers", label: t("sidebar.trackers"), icon: FolderGit2, count: stats?.total_trackers, id: "kpi-total-trackers",
            hint: t("dashboard.enabled", { count: stats?.enabled_trackers }) },
        { to: "/executors", label: t("sidebar.executors"), icon: Cpu, count: stats?.total_executors, id: "executors-total-count",
            hint: t("dashboard.enabled", { count: stats?.enabled_executors }) },
        { to: "/history", label: t("sidebar.history"), icon: History, count: stats?.total_releases, id: "kpi-total-releases",
            hint: latest ? t("dashboard.lastPublished", { date: formatDate(latest, "yyyy-MM-dd") }) : t("dashboard.kpi.viewAllReleases") },
        { to: "/history?recent=true", label: t("dashboard.kpi.recentReleases"), icon: Clock, count: stats?.recent_releases, id: "kpi-recent-releases",
            hint: t("dashboard.firstCollected") },
    ]
    const alerts = [
        { to: "/trackers?failed=true", label: t("dashboard.failedChecks"), count: stats?.failed_trackers },
        { to: "/tasks?category=approval", label: t("tasks.category.approval"), count: stats?.pending_approvals },
        { to: "/tasks?category=unresolved", label: t("tasks.category.unresolved"), count: stats?.failed_executions, processing: stats?.processing_failures },
        { to: "/tasks?category=attention", label: t("tasks.category.attention"), count: stats?.needs_attention },
    ].filter(item => item.count)

    return <>
        <section className="grid grid-cols-2 gap-2 md:grid-cols-4 md:gap-3">
            {cards.map(({ to, label, icon: Icon, count, id, hint }) => stats ? (
                <Link key={to} to={to} className="min-w-0 rounded-xl focus-visible:ring-2 focus-visible:ring-ring">
                    <Card className="glass-card h-full gap-1 px-3 py-2.5 transition-colors hover:border-primary/50 sm:px-4">
                        <div className="flex items-center justify-between gap-1 text-xs font-medium text-muted-foreground">{label}<Icon className="size-4 shrink-0" /></div>
                        <strong className="text-2xl font-semibold tabular-nums" data-testid={id}>{count ?? "—"}</strong>
                        <span className="text-xs text-pretty text-muted-foreground">{hint}</span>
                    </Card>
                </Link>
            ) : <Skeleton key={to} className="h-24 rounded-xl" />)}
        </section>
        {alerts.length > 0 && <section className="flex flex-wrap items-center gap-x-5 rounded-lg border border-warning/40 bg-warning/5 px-3 py-1 text-sm">
            <h2 className="flex min-h-8 items-center gap-2 font-medium"><TriangleAlert className="size-4 text-warning" />{t("dashboard.attention")}</h2>
            <div className="flex flex-wrap gap-x-4">
                {alerts.map(({ to, label, count, processing }) => <Link key={to} to={to} className="inline-flex min-h-9 items-center gap-1.5 hover:underline">
                    {label} <strong className="tabular-nums">{count}</strong>
                    {!!processing && <span className="text-xs text-muted-foreground">{t("tasks.failure.processing", { total: processing })}</span>}
                    <ChevronRight className="size-3.5 text-muted-foreground" />
                </Link>)}
            </div>
        </section>}
    </>
}
