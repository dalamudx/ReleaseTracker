import { useTranslation } from "react-i18next"
import { Link } from "react-router"

import type { SnapshotListItem } from "@/api/types"
import { CopyableCode } from "@/components/common/CopyableCode"
import { QueryErrorState } from "@/components/common/QueryErrorState"
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { Skeleton } from "@/components/ui/skeleton"
import { useExecutorSnapshot } from "@/hooks/queries"
import { cn } from "@/lib/utils"

export function SnapshotSummary({ snapshot, compact = false }: { snapshot: SnapshotListItem; compact?: boolean }) {
    const { t } = useTranslation()
    const blocker = snapshot.recovery_blocker ?? (snapshot.recovery_task_id != null ? "busy" : undefined)
    const services = Object.entries(snapshot.services ?? {})
    const target = [snapshot.namespace, snapshot.kind, snapshot.name ?? snapshot.release_name ?? snapshot.project ?? snapshot.stack_name].filter(Boolean).join("/")
    const fields = [
        ["target", target],
        ["chart", snapshot.chart_name],
        ["chartVersion", snapshot.chart_version],
        ["revision", snapshot.revision],
        ["appVersion", compact ? undefined : snapshot.app_version],
        ["relatedRun", snapshot.executor_run_id == null ? undefined : `#${snapshot.executor_run_id}`],
    ] as const

    return (
        <div className="flex min-w-0 flex-col gap-1.5 text-xs [overflow-wrap:anywhere]">
            {snapshot.note && <p className={cn("whitespace-pre-wrap text-sm", compact && "line-clamp-2")}>{snapshot.note}</p>}
            <dl className="flex min-w-0 flex-col gap-1">
                {snapshot.recovery_scope && (
                    <div className="flex gap-2">
                        <dt className="shrink-0 text-muted-foreground">{t("executors.snapshots.columns.scope")}</dt>
                        <dd>{t(`executors.snapshots.scopes.${snapshot.recovery_scope}`)}</dd>
                    </div>
                )}
                {fields.map(([key, value]) => value != null && value !== "" && (
                    <div key={key} className="flex gap-2">
                        <dt className="shrink-0 text-muted-foreground">{t(`executors.snapshots.columns.${key}`)}</dt>
                        <dd className="min-w-0 font-mono">{value}</dd>
                    </div>
                ))}
                {!services.length && snapshot.image_at_capture && !snapshot.chart_version && (
                    <div className="flex gap-2">
                        <dt className="shrink-0 text-muted-foreground">{t("executors.snapshots.columns.imageAtCapture")}</dt>
                        <dd className="min-w-0"><CopyableCode value={snapshot.image_at_capture} truncate={compact} showCopyButton={!compact} /></dd>
                    </div>
                )}
                {(compact ? services.slice(0, 2) : services).map(([service, image]) => (
                    <div key={service} className="grid grid-cols-[minmax(0,1fr)_minmax(0,3fr)] items-start gap-2">
                        <dt className="font-mono">{service}</dt>
                        <dd><CopyableCode value={image} truncate={compact} showCopyButton={!compact} /></dd>
                    </div>
                ))}
                {!compact && snapshot.chart_digest && (
                    <div>
                        <dt className="text-muted-foreground">{t("executors.snapshots.columns.chartDigest")}</dt>
                        <dd><CopyableCode value={snapshot.chart_digest} truncate={false} /></dd>
                    </div>
                )}
                {!compact && Object.entries(snapshot.image_digests ?? {}).map(([key, digest]) => (
                    <div key={key}>
                        <dt className="text-muted-foreground">{t("executors.snapshots.columns.imageDigest")} · {key}</dt>
                        <dd><CopyableCode value={digest} truncate={false} /></dd>
                    </div>
                ))}
            </dl>
            {compact && services.length > 2 && <p>{t("executors.snapshots.moreServices", { remaining: services.length - 2 })}</p>}
            {snapshot.recovery_task_id != null && (
                <Link className="w-fit underline underline-offset-4" to={`/tasks?task=${snapshot.recovery_task_id}`}>
                    {t("executors.snapshots.recoveryTask")} #{snapshot.recovery_task_id}
                </Link>
            )}
            {blocker && (
                <p className={blocker === "busy" ? "text-muted-foreground" : "text-destructive"}>
                    {t(`executors.snapshots.blockers.${blocker}`)}
                </p>
            )}
        </div>
    )
}

export function SnapshotDetailDialog({ executorId, snapshotId, onClose }: {
    executorId: number; snapshotId: number; onClose: () => void
}) {
    const { t, i18n } = useTranslation()
    const { data, isError, refetch } = useExecutorSnapshot(executorId, snapshotId)
    return (
        <Dialog open onOpenChange={open => { if (!open) onClose() }}>
            <DialogContent className="max-h-[90dvh] grid-cols-1 overflow-y-auto sm:max-w-xl">
                <DialogHeader>
                    <DialogTitle>{t("executors.snapshots.detailTitle")} #{snapshotId}</DialogTitle>
                    <DialogDescription>{t("executors.snapshots.configurationNote")}</DialogDescription>
                </DialogHeader>
                {isError ? <QueryErrorState compact onRetry={() => void refetch()} /> : !data ? (
                    <Skeleton className="h-24" role="status" aria-label={t("common.loading")} />
                ) : (
                    <>
                        <p className="text-sm">
                            {new Date(data.created_at).toLocaleString(i18n.language)} · {t(`executors.snapshots.trigger.${data.trigger}`)}
                            {data.locked && ` · ${t("executors.snapshots.locked")}`}
                        </p>
                        <SnapshotSummary snapshot={data} />
                        <p className="text-sm">{t(`executors.snapshots.integrity.${data.integrity_status ?? "unknown"}`)}</p>
                    </>
                )}
            </DialogContent>
        </Dialog>
    )
}
