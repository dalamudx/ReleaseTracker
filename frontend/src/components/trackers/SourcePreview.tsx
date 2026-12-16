import { useState } from 'react'
import { useWatch, type UseFormReturn } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { Loader2 } from 'lucide-react'
import { apiClient } from '@/api/client'
import { Button } from '@/components/ui/button'
import { taskErrorLabel } from '@/lib/task-errors'
import { buildTrackerPayload, createDefaultReleaseNotes, getApiErrorDetailMessage, sourceSelectionKey, type TrackerFormValues } from './trackerDialogHelpers'

type Preview = {
    items: { tag: string, version: string, digest?: string, prerelease?: boolean, body?: string }[]
    selected?: string
    selected_by_channel?: Record<string, string>
    warning?: string
}

export function SourcePreview({ form, sourceIndex }: { form: UseFormReturn<TrackerFormValues>, sourceIndex: number }) {
    const { t } = useTranslation()
    const [source, notes, limit, timeout, fallback, mode] = useWatch({ control: form.control, name: [
        `sources.${sourceIndex}`, 'release_notes', 'fetch_limit', 'fetch_timeout', 'fallback_tags', 'github_fetch_mode',
    ] as const })
    const [busy, setBusy] = useState(false)
    const [response, setResponse] = useState<{ key: string, data?: Preview, error?: string }>()
    if (!source) return null
    const channels = source.release_channels.filter(ch => ch.enabled !== false)
    const key = JSON.stringify([source, notes, limit, timeout, fallback, mode])
    const result = response?.key === key ? response : undefined
    const allDisabled = source.release_channels.length > 0 && !channels.length
    async function preview() {
        if (!await form.trigger(`sources.${sourceIndex}.source_config`)) return
        const values = form.getValues()
        const payload = buildTrackerPayload({
            ...values, name: values.name.trim() || 'preview',
            sources: [{ ...source, enabled: true }],
            release_notes: notes.changelog_source_key === sourceSelectionKey(source) ? notes : createDefaultReleaseNotes(),
        }, sourceSelectionKey(source))
        setResponse(undefined)
        setBusy(true)
        try {
            const { data } = await apiClient.post<Preview>('/api/trackers/source-preview', payload)
            setResponse({ key, data })
        } catch (e) {
            const upstream = (e as { response?: { data?: { upstream?: string } } }).response?.data?.upstream
            const detail = getApiErrorDetailMessage(e)
            const error = detail && /^[a-z][a-z0-9_]+$/.test(detail) ? taskErrorLabel(t, detail) : detail
            setResponse({ key, error: upstream || error || t('common.checkFailed') })
        } finally {
            setBusy(false)
        }
    }
    const data = result?.data
    return <div className="min-w-0 space-y-2 text-sm [overflow-wrap:anywhere]">
        <div className="flex flex-wrap items-center gap-2">
            <Button type="button" size="sm" variant="outline" disabled={busy || allDisabled || !!source.pendingTag || !!source.pendingDigest} onClick={() => void preview()}>
                {busy && <Loader2 className="animate-spin" />}{t('sourcePreview.run')}
            </Button>
            <span className="text-xs text-muted-foreground">{t(allDisabled ? 'sourcePreview.disabled' : 'sourcePreview.hint')}</span>
        </div>
        {result?.error && <p role="alert" className="text-destructive">{result.error}</p>}
        {data && <div role="status" className="space-y-1 border-l-2 pl-3">
            {channels.length > 1 ? channels.map(ch => <p key={ch.name}>
                {t(`channel.${ch.name}`)} · {data.selected_by_channel?.[ch.name] || t('sourcePreview.miss')}
            </p>) : <p>{data.selected ? t('sourcePreview.selected', { tag: data.selected }) : t('sourcePreview.none')}</p>}
            {data.warning && <p className="text-muted-foreground">{data.warning === 'changelog_unavailable'
                ? t('sourcePreview.changelog') : t('sourcePreview.warning', { warning: data.warning })}</p>}
            {data.items.length > 0 && <details>
                <summary className="cursor-pointer text-muted-foreground">{t('sourcePreview.items', { count: data.items.length })}</summary>
                <ul className="max-h-64 divide-y overflow-y-auto">{data.items.map((item, i) => <li className="space-y-1 py-2" key={i}>
                    <code>{item.tag}</code>{item.version !== item.tag && ` · ${item.version}`}
                    {item.prerelease && ` · ${t('tracker.fields.preRelease')}`}
                    {item.digest && <p className="font-mono text-xs text-muted-foreground">{item.digest}</p>}
                    {item.body && <details><summary className="cursor-pointer">{t('sourcePreview.notes')}</summary>
                        <p className="whitespace-pre-wrap">{item.body}</p></details>}
                </li>)}</ul>
            </details>}
        </div>}
    </div>
}
