import { useState } from "react"
import { Bar, BarChart, CartesianGrid, XAxis, YAxis } from "recharts"
import { useTranslation } from "react-i18next"
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card"
import { Button } from "@/components/ui/button"
import { ChartContainer, ChartTooltip, ChartTooltipContent } from "@/components/ui/chart"
import type { ReleaseStats } from "@/api/types"
import { getChannelLabel } from "@/lib/channel"

// Dates are calendar days in the instance timezone, not instants in the browser timezone.
const dayLabel = (day: string) => day.slice(5).replace("-", "/")

export function ReleaseTrendChart({ stats }: { stats: ReleaseStats }) {
    const { t } = useTranslation()
    const [days, setDays] = useState(7)
    const all = stats.daily_stats ?? []
    const range = all.slice(-days)
    const names = Array.from(new Set(all.flatMap(day => Object.keys(day.channels)))).sort()
    const series = names.map((name, i) => ({
        key: `channel_${i}`, name, label: getChannelLabel(name, t), color: `var(--chart-${i % 5 + 1})`,
    })).filter(({ name }) => range.some(day => day.channels[name] > 0))
    const config = Object.fromEntries(series.map(item => [item.key, item]))
    const data = range.map(({ date, channels }) => ({
        date, total: Object.values(channels).reduce((sum, count) => sum + count, 0),
        ...Object.fromEntries(series.map(({ key, name }) => [key, channels[name] ?? 0])),
    }))
    const total = data.reduce((sum, day) => sum + day.total, 0)
    const peak = data.reduce((best, day) => day.total > best.total ? day : best, { total: 0, date: "" })

    return <Card className="glass-card min-w-0 gap-1 py-3">
        <CardHeader className="gap-1 px-4">
            <div className="flex flex-wrap items-center justify-between gap-1">
                <CardTitle className="text-sm">{t("dashboard.releaseTrend.title")}</CardTitle>
                <div className="flex gap-1">
                    {[7, 30].map(n => <Button size="sm" key={n} variant={days === n ? "secondary" : "ghost"} aria-pressed={days === n} onClick={() => setDays(n)}>
                        {t("dashboard.days", { count: n })}
                    </Button>)}
                </div>
            </div>
            <div className="flex flex-wrap gap-x-4 text-xs text-muted-foreground" aria-live="polite">
                <span>{t("dashboard.releaseTrend.totalInRange")} <strong className="text-foreground">{total}</strong></span>
                {total > 0 && <span>{t("dashboard.releaseTrend.peakDay")} {dayLabel(peak.date)} · {peak.total}</span>}
            </div>
        </CardHeader>
        <CardContent className="min-w-0 px-3">
            {total > 0 ? <ChartContainer config={config} className="aspect-auto h-[204px] w-full">
                <BarChart accessibilityLayer data={data} margin={{ top: 10, right: 8 }}>
                    <CartesianGrid vertical={false} />
                    <XAxis dataKey="date" axisLine={false} tickLine={false} tickFormatter={dayLabel} minTickGap={14} />
                    <YAxis width={32} axisLine={false} tickLine={false} allowDecimals={false} />
                    <ChartTooltip cursor={{ fill: "var(--muted)" }} content={<ChartTooltipContent indicator="dot" />} />
                    {series.map(({ key }) => <Bar key={key} dataKey={key} stackId="releases" maxBarSize={36} fill={`var(--color-${key})`} isAnimationActive={false} />)}
                </BarChart>
            </ChartContainer> : <p className="py-10 text-center text-sm text-muted-foreground">{t("dashboard.noPublications")}</p>}
            {series.length > 1 && <div className="flex flex-wrap justify-center gap-x-3 gap-y-1 text-xs">
                {series.map(({ key, label, color }) => <span key={key} className="flex min-w-0 items-center gap-1"><span className="size-2 shrink-0 rounded-xs" style={{ backgroundColor: color }} /><span className="truncate" title={label}>{label}</span></span>)}
            </div>}
            {!!stats.unknown_published && <p className="mt-1 px-1 text-xs text-muted-foreground">{t("dashboard.unknownPublished", { count: stats.unknown_published })}</p>}
        </CardContent>
    </Card>
}
