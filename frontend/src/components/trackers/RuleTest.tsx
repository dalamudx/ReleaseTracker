import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { useMutation } from '@tanstack/react-query'
import { ChevronRight } from 'lucide-react'
import { api } from '@/api/client'
import { sampleTags, testRules } from '@/api/rule-templates'
import { Button } from '@/components/ui/button'
import { Textarea } from '@/components/ui/textarea'
import type { TrackerChannelType } from '@/api/types'

interface HistorySource {
    tracker: string
    key: string
    type: TrackerChannelType
}


async function historyTags(source: HistorySource) {
    const { items } = await api.getTrackerReleaseHistory(source.tracker, { limit: 100 })
    const tags = items.flatMap(item => (item.source_contributions ?? [])
        .filter(c => c.source_key === source.key && c.source_type === source.type)
        .map(c => c.tag_name))
    return [...new Set(tags.filter(Boolean))]
}

export function RuleTest({ include, exclude, source, samples, onSamples }: {
    include: string
    exclude?: string
    source?: HistorySource
    samples: string
    onSamples: (value: string) => void
}) {
    const { t } = useTranslation()
    const history = useMutation({ mutationFn: historyTags })
    const test = useMutation({ mutationFn: testRules })
    const input = { include_pattern: include, exclude_pattern: exclude ?? '', samples: sampleTags(samples) }
    const current = JSON.stringify(test.variables) === JSON.stringify(input)
    const results = current ? test.data?.results : undefined
    const code = (test.error as { response?: { data?: { code?: string } } } | null)?.response?.data?.code
    const single = exclude === undefined
    return <details className="group/test min-w-0 text-sm md:col-span-2">
        <summary className="flex w-fit cursor-pointer items-center gap-1 font-medium [&::-webkit-details-marker]:hidden">
            <ChevronRight className="size-4 group-open/test:rotate-90" />{t('ruleTemplates.test')}
        </summary>
        <div className="mt-3 space-y-2">
            <div className="flex flex-wrap items-center justify-between gap-1">
                <span className="text-xs text-muted-foreground">{t('ruleTemplates.samples')}</span>
                {source && <Button type="button" size="sm" variant="link" className="h-7 px-0" disabled={history.isPending}
                    onClick={() => history.mutate(source, { onSuccess: tags => {
                        const additions = tags.filter(tag => !input.samples.includes(tag)).slice(0, Math.max(0, 100 - input.samples.length))
                        if (additions.length) onSamples([...input.samples, ...additions].join('\n'))
                    } })}>{t(history.isPending ? 'common.loading' : 'ruleTemplates.history')}</Button>}
            </div>
            {history.isError && <p role="alert" className="text-destructive">{t('common.loadFailedTitle')}</p>}
            {history.data?.length === 0 && <p role="status">{t('ruleTemplates.noHistory')}</p>}
            <Textarea className="max-h-48 min-h-20 font-mono" aria-label={t('ruleTemplates.samples')} value={samples}
                disabled={history.isPending} placeholder={'1.28.3\n1.28.3-alpine'} onChange={e => onSamples(e.target.value)} />
            <div className="flex flex-wrap items-center justify-between gap-2">
                <Button type="button" variant="outline" size="sm" disabled={test.isPending || history.isPending || !input.samples.length || (single && !include)}
                    onClick={() => test.mutate(input)}>{t(test.isPending ? 'common.loading' : 'ruleTemplates.run')}</Button>
                {results && <span role="status">{t('ruleTemplates.summary', { matched: results.filter(r => r.matched).length, total: results.length })}</span>}
            </div>
            {current && test.isError && <p role="alert" className="text-destructive">
                {t(`ruleTemplates.errors.${single && code === 'invalid_include_pattern' ? 'invalid_pattern' : code}`, { defaultValue: t('common.unexpectedError') })}
            </p>}
            {results && <ul className="max-h-56 divide-y overflow-y-auto">
                {results.map((row, i) => <li key={i} className="flex flex-wrap justify-between gap-2 py-1 [overflow-wrap:anywhere]">
                    <code>{row.tag}</code>
                    <span className={row.matched ? 'font-medium' : 'text-muted-foreground'}>
                        {t(row.matched ? 'ruleTemplates.matched' : single ? 'ruleTemplates.unmatched' : row.reason === 'excluded' ? 'ruleTemplates.excluded' : 'ruleTemplates.missed')}
                        {row.version && ` · version=${row.version}`}{row.revision && ` · revision=${row.revision}`}
                    </span>
                </li>)}
            </ul>}
        </div>
    </details>
}

export function ChannelRuleTest({ include, exclude, source }: { include: string, exclude: string, source?: HistorySource }) {
    const [samples, setSamples] = useState('')
    return <RuleTest include={include} exclude={exclude} source={source} samples={samples} onSamples={setSamples} />
}
