import { useState } from "react"
import { BookOpen, ChevronRight, Container, ExternalLink, GitBranch, GitFork, Github, Gitlab, ShipWheel } from "lucide-react"
import { useTranslation } from "react-i18next"
import { formatDistanceToNow } from "date-fns"
import { enUS, zhCN } from "date-fns/locale"
import { Link } from "react-router"

import {
    Card,
    CardContent,
    CardHeader,
    CardTitle,
} from "@/components/ui/card"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import type { LatestCurrentReleaseSummary } from "@/api/types"
import { ReleaseNotesModal } from "@/components/dashboard/ReleaseNotesModalLazy"
import { getReleaseChannelDisplayLabel } from "@/components/dashboard/releaseNotesModalHelpers"
import { useDateFormatter } from "@/hooks/use-date-formatter"

const sourceIcons: Record<string, typeof Github> = { github: Github, gitlab: Gitlab, gitea: GitFork, helm: ShipWheel, container: Container }

interface RecentReleasesProps {
    releases: LatestCurrentReleaseSummary[]
    loading: boolean
}

export function RecentReleases({ releases, loading }: RecentReleasesProps) {
    const { t, i18n } = useTranslation()
    const formatDate = useDateFormatter()
    const [selectedRelease, setSelectedRelease] = useState<LatestCurrentReleaseSummary | null>(null)
    const [modalOpen, setModalOpen] = useState(false)

    const handleViewNotes = (release: LatestCurrentReleaseSummary) => {
        setSelectedRelease(release)
        setModalOpen(true)
    }

    const getTrackerChannelTypeLabel = (channelType: string | null | undefined): string => {
        if (!channelType) {
            return t("trackers.aggregate.detail.channelType.unknown")
        }
        const key = `trackers.aggregate.detail.channelType.${channelType}`
        const translated = t(key)
        return translated === key ? channelType : translated
    }

    const resolveLinkTarget = (release: LatestCurrentReleaseSummary): string | undefined => {
        const candidate = release.changelog_url ?? release.url
        return typeof candidate === "string" && candidate.trim() ? candidate : undefined
    }

    const formatRelative = (value: string): string => {
        try {
            return formatDistanceToNow(new Date(value), {
                addSuffix: true,
                locale: i18n.language === "zh" ? zhCN : enUS,
            })
        } catch {
            return formatDate(value)
        }
    }

    return (
        <>
            <Card className="glass-card @container/recent min-w-0 flex-1 gap-0 py-0">
                <CardHeader className="flex items-center justify-between px-4 pt-4 pb-2">
                    <CardTitle className="text-sm font-semibold">{t("dashboard.recentReleases.title")}</CardTitle>
                    <Link className="inline-flex items-center text-xs text-primary hover:underline" to="/history">{t("dashboard.viewAll")}<ChevronRight className="size-4" /></Link>
                </CardHeader>
                <CardContent className="flex min-w-0 flex-1 flex-col p-0">
                    {loading ? (
                        <div className="space-y-1.5 p-3">
                            {[1, 2, 3, 4, 5].map((i) => (
                                <div key={i} className="h-8 w-full animate-pulse rounded bg-muted/40" />
                            ))}
                        </div>
                    ) : releases.length === 0 ? (
                        <div className="flex flex-1 items-center justify-center p-6 text-xs text-muted-foreground">
                            {t("dashboard.recentReleases.noReleases")}
                        </div>
                    ) : (
                        <ul className="flex flex-1 flex-col divide-y divide-border/50">
                            {releases.map((release) => {
                                const sourceType = release.primary_source?.source_type
                                    ?? release.primary_source_type
                                    ?? release.tracker_type
                                    ?? null
                                const releaseChannelLabel = getReleaseChannelDisplayLabel(release, t)
                                const sourceTypeLabel = getTrackerChannelTypeLabel(sourceType)
                                const Icon = sourceIcons[sourceType ?? ""] ?? GitBranch
                                const releaseTypeLabel = releaseChannelLabel && releaseChannelLabel !== t("channel.stable")
                                    ? releaseChannelLabel : release.prerelease ? t("channel.prerelease") : null
                                const versionLabel = release.tag_name || release.version
                                const relativePublished = (release.published_at ? formatRelative(release.published_at) : "—")
                                const linkHref = resolveLinkTarget(release)

                                return (
                                    <li
                                        key={`${release.tracker_release_history_id}-${release.published_at}`}
                                        className="grid min-h-16 max-h-[5.5rem] flex-1 grid-cols-[auto_minmax(0,1fr)_auto] content-center items-center gap-x-2 px-3 py-1.5 hover:bg-muted/30 @min-[24rem]/recent:px-4"
                                    >
                                        <span title={sourceTypeLabel} role="img" aria-label={sourceTypeLabel} className="text-muted-foreground"><Icon className="size-4" /></span>
                                        <Link to={`/trackers?tracker=${encodeURIComponent(release.tracker_name)}`}
                                            className="truncate text-sm font-medium hover:text-primary hover:underline" title={release.tracker_name}>
                                            {release.tracker_name}
                                        </Link>
                                        <span className="text-right text-xs tabular-nums text-muted-foreground" title={release.published_at ? formatDate(release.published_at) : undefined}>{relativePublished}</span>
                                        <div className="col-span-2 flex min-w-0 items-center gap-1.5 @min-[24rem]/recent:col-span-1 @min-[24rem]/recent:col-start-2">
                                            <span title={versionLabel} className="truncate font-mono text-xs">{versionLabel}</span>
                                            {releaseTypeLabel && <Badge variant="secondary" className="max-w-1/2"><span className="truncate">{releaseTypeLabel}</span></Badge>}
                                        </div>
                                        <div className="flex items-center justify-end text-muted-foreground">
                                            <Button
                                                variant="ghost"
                                                size="icon"
                                                disabled={!release.body?.trim()}
                                                onClick={() => handleViewNotes(release)}
                                                title={t("dashboard.recentReleases.viewNotes")}
                                                aria-label={t("dashboard.recentReleases.viewNotes")}
                                                className="size-11 @min-[36rem]/recent:size-8"
                                            >
                                                <BookOpen className="h-3.5 w-3.5" aria-hidden="true" />
                                            </Button>
                                            {linkHref ? (
                                                <Button
                                                    variant="ghost"
                                                    size="icon"
                                                    asChild
                                                    className="size-11 @min-[36rem]/recent:size-8"
                                                    title={t("dashboard.releaseNotes.viewSource")}
                                                    aria-label={t("dashboard.releaseNotes.viewSource")}
                                                >
                                                    <a href={linkHref} target="_blank" rel="noreferrer">
                                                        <ExternalLink className="h-3.5 w-3.5" />
                                                    </a>
                                                </Button>
                                            ) : null}
                                        </div>
                                    </li>
                                )
                            })}
                        </ul>
                    )}
                </CardContent>
            </Card>

            <ReleaseNotesModal
                open={modalOpen}
                onOpenChange={setModalOpen}
                release={selectedRelease}
            />
        </>
    )
}
