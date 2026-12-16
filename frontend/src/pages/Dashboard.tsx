import { Suspense, lazy } from "react"
import { Link } from "react-router"
import { useTranslation } from "react-i18next"
import { RefreshCw } from "lucide-react"
import { useLatestCurrentReleases, useStats } from "@/hooks/queries"
import { useDateFormatter } from "@/hooks/use-date-formatter"
import { DashboardHeaderCards } from "@/components/dashboard/DashboardHeaderCards"
import { RecentExecutions } from "@/components/dashboard/RecentExecutions"
import { RecentReleases } from "@/components/dashboard/RecentReleases"
import { Button } from "@/components/ui/button"
import { Skeleton } from "@/components/ui/skeleton"

const ReleaseTrendChart = lazy(() => import("@/components/dashboard/ReleaseTrendChart").then(m => ({ default: m.ReleaseTrendChart })))

function LoadError({ title, cached, retry }: { title: string; cached: boolean; retry: () => void }) {
    const { t } = useTranslation()
    return <div role="alert" className="flex items-center justify-between gap-2 rounded-lg border border-destructive/30 p-3 text-sm">
        <span>{title} · {t(cached ? "dashboard.stale" : "common.loadFailedTitle")}</span>
        <Button variant="outline" size="sm" onClick={retry}>{t("common.retry")}</Button>
    </div>
}

export default function DashboardPage() {
    const { t } = useTranslation()
    const formatDate = useDateFormatter()
    const stats = useStats()
    const releases = useLatestCurrentReleases(6)
    const refreshing = stats.isFetching || releases.isFetching
    const updated = Math.min(stats.dataUpdatedAt, releases.dataUpdatedAt)
    const trendFallback = <Skeleton className="h-72 w-full" />

    return <div className="@container/dashboard flex min-w-0 shrink-0 flex-col gap-3">
        <div className="flex min-h-8 flex-wrap items-center justify-end gap-x-3 text-xs text-muted-foreground">
            {!!stats.data?.running_tasks && <Link className="mr-auto text-primary hover:underline" to="/tasks?category=running">
                {t("dashboard.running", { count: stats.data.running_tasks })}
            </Link>}
            {updated > 0 && <time dateTime={new Date(updated).toISOString()} title={formatDate(updated)}>
                {t("dashboard.refreshed", { time: formatDate(updated, "HH:mm:ss") })}
            </time>}
            <Button size="sm" variant="ghost" disabled={refreshing} onClick={() => { void stats.refetch(); void releases.refetch() }}>
                <RefreshCw className={refreshing ? "motion-safe:animate-spin" : undefined} />{t("common.refresh")}
            </Button>
        </div>
        {stats.isError && <LoadError title={t("dashboard.title")} cached={!!stats.data} retry={() => void stats.refetch()} />}
        {(stats.data || stats.isLoading) && <DashboardHeaderCards stats={stats.data} />}
        <section className="grid min-w-0 gap-3 @min-[52rem]/dashboard:grid-cols-[minmax(0,1.1fr)_minmax(0,1fr)]">
            <div className="flex min-w-0 flex-col gap-3 @min-[52rem]/dashboard:col-start-2 @min-[52rem]/dashboard:row-span-2 @min-[52rem]/dashboard:row-start-1">
                {releases.isError && <LoadError title={t("dashboard.recentReleases.title")} cached={!!releases.data} retry={() => void releases.refetch()} />}
                {(releases.data || releases.isLoading) && <RecentReleases releases={releases.data ?? []} loading={releases.isLoading} />}
            </div>
            {stats.data && <RecentExecutions items={stats.data.recent_executions ?? []} />}
            <div className="min-w-0 @min-[52rem]/dashboard:col-start-1 @min-[52rem]/dashboard:row-start-1">
                {stats.isLoading ? trendFallback : stats.data && <Suspense fallback={trendFallback}>
                    <ReleaseTrendChart stats={stats.data} />
                </Suspense>}
            </div>
        </section>
    </div>
}
