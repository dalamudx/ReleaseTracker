import { lazy, Suspense } from "react"
import { ListSkeleton } from "@/components/common/ListSkeleton"
import { ExternalLink } from "lucide-react"
import { useTranslation } from "react-i18next"
import { useDateFormatter } from "@/hooks/use-date-formatter"
import {
    Dialog,
    DialogContent,
    DialogDescription,
    DialogFooter,
    DialogHeader,
    DialogTitle,
} from "@/components/ui/dialog"

import { Button } from "@/components/ui/button"
import { SourceIcon } from "@/components/common/SourceIcon"
import { Badge } from "@/components/ui/badge"
import type { ReleaseNotesSubject } from "@/api/types"
import { getReleaseChannelBadgeText, getReleaseSourceUrl } from "./releaseNotesModalHelpers"

interface ReleaseNotesModalProps {
    release: ReleaseNotesSubject | null
    open: boolean
    onOpenChange: (open: boolean) => void
}

const ReleaseNotesBody = lazy(() => import("./ReleaseNotesModal"))

export function ReleaseNotesModal({ release, open, onOpenChange }: ReleaseNotesModalProps) {
    const { t } = useTranslation()
    const formatDate = useDateFormatter()

    if (!release) return null

    const releaseChannelLabel = getReleaseChannelBadgeText(release, t)
    const sourceUrl = getReleaseSourceUrl(release)
    return (
        <Dialog open={open} onOpenChange={onOpenChange}>
            <DialogContent showCloseButton={false} className="flex max-h-[85vh] flex-col p-3 sm:max-w-[min(72rem,calc(100%-2rem))] sm:p-6">
                <DialogHeader className="text-left">
                    <div className="flex items-center gap-2 sm:mb-3">
                        <Badge variant="outline" className="text-sm px-2.5 py-0.5">
                            {release.tracker_type && <SourceIcon type={release.tracker_type} />}
                            {release.tracker_name}
                        </Badge>
                    </div>
                    <DialogTitle className="text-2xl">
                        <div className="relative inline-flex items-center">
                            {release.name || release.tag_name}
                            {releaseChannelLabel ? (
                                <Badge
                                    variant="outline"
                                    className="absolute left-full -top-2 ml-1 h-5 rounded-full bg-transparent px-1.5 text-[11px] font-medium leading-none transition-colors hover:bg-transparent"
                                >
                                    {releaseChannelLabel}
                                </Badge>
                            ) : null}
                        </div>
                    </DialogTitle>
                    <DialogDescription>
                        {t('dashboard.releaseNotes.releasedAt', { date: (release.published_at ? formatDate(release.published_at) : "—") })}
                    </DialogDescription>
                </DialogHeader>

                <div className="flex-1 min-h-0 sm:mt-4 border rounded-md bg-muted/10 flex flex-col overflow-hidden">
                    <Suspense fallback={<ListSkeleton />}>
                        <ReleaseNotesBody release={release} />
                    </Suspense>
                </div>
                <DialogFooter className="sm:mt-2">
                    <div className="flex w-full justify-between sm:justify-end gap-2">
                        {sourceUrl && (
                            <Button variant="outline" asChild>
                                <a href={sourceUrl} target="_blank" rel="noopener noreferrer">
                                    <ExternalLink className="size-4" />
                                    {t('dashboard.releaseNotes.viewSource')}
                                </a>
                            </Button>
                        )}
                        <Button onClick={() => onOpenChange(false)}>
                            {t('common.close')}
                        </Button>
                    </div>
                </DialogFooter>
            </DialogContent>
        </Dialog>
    )
}
