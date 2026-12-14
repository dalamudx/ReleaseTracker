import { useTranslation } from "react-i18next"
import type { QueueTask } from "@/api/task-types"
import { taskErrorLabel } from "@/lib/task-errors"

export function SourceDiagnostics({ result, mode = "reason" }: { result?: QueueTask["result"]; mode?: "reason" | "history" | "metadata" }) {
    const { t } = useTranslation()
    const failures = result?.source_failures ?? []
    const multiple = failures.length > 1 || Object.keys(result?.source_fetch_run_ids ?? {}).length > 1
    return failures.map(({ source_id, source_key, code, upstream }) => {
        const metadata = mode !== "reason" && [upstream?.status && `HTTP ${upstream.status}`, upstream?.code].filter(Boolean).join(" · ")
        if (mode === "metadata" && !metadata) return null
        return <p key={source_id} className="w-full text-sm leading-snug [overflow-wrap:anywhere]">
            {multiple && <span className="mr-2 font-medium">{source_key || `#${source_id}`}</span>}
            {mode !== "metadata" && <bdi>{upstream?.message || taskErrorLabel(t, code)}</bdi>}
            {metadata && <span className="text-xs text-muted-foreground not-first:ml-2">{t("tasks.upstreamResponse")} · {metadata}</span>}
        </p>
    })
}
