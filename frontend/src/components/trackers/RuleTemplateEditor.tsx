import { useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { deleteTemplate, saveTemplate, testRules, type RuleTemplate, type RuleResult } from '@/api/rule-templates'
import { Button } from '@/components/ui/button'
import { DialogFooter } from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { Textarea } from '@/components/ui/textarea'

const fields = ['name', 'description', 'include_pattern', 'exclude_pattern'] as const

export function RuleTemplateEditor({ initial, back }: { initial: RuleTemplate, back: () => void }) {
    const { t } = useTranslation()
    const client = useQueryClient()
    const [draft, setDraft] = useState(initial)
    const [samples, setSamples] = useState(initial.samples.join('\n'))
    const [results, setResults] = useState<RuleResult[]>()
    const [error, setError] = useState('')
    const [busy, setBusy] = useState(false)
    const rules = {
        include_pattern: draft.include_pattern.trim(), exclude_pattern: draft.exclude_pattern.trim(),
        samples: samples.split(/\r?\n/).map(v => v.trim()).filter(Boolean),
    }
    const hasRule = Boolean(rules.include_pattern || rules.exclude_pattern)
    function resetResult() {
        setResults(undefined)
        setError('')
    }
    async function run(action: 'test' | 'save' | 'delete') {
        if (action === 'delete' && !window.confirm(t('ruleTemplates.confirmDelete', { name: initial.name }))) return
        resetResult()
        setBusy(true)
        try {
            if (action === 'test') {
                setResults((await testRules(rules)).results)
                return
            }
            if (action === 'delete' && draft.id != null) await deleteTemplate(draft.id)
            else await saveTemplate({ ...draft, ...rules, name: draft.name.trim(), description: draft.description.trim() })
            await client.invalidateQueries({ queryKey: ['rule-templates'] })
            toast.success(t(action === 'delete' ? 'common.deleted' : 'common.saved'))
            back()
        } catch (e) {
            const code = (e as { response?: { data?: { code?: string } } }).response?.data?.code
            setError(t(`ruleTemplates.errors.${code}`, { defaultValue: t('common.unexpectedError') }))
        } finally {
            setBusy(false)
        }
    }
    return <>
        <fieldset disabled={busy} className="min-h-0 min-w-0 space-y-3 overflow-y-auto p-1 text-sm">
            {fields.map(key => <label className="block space-y-1" key={key}>
                <span>{t(`ruleTemplates.${key}`)}</span>
                <Input className={key.endsWith('_pattern') ? 'font-mono' : ''} value={draft[key]} maxLength={key === 'name' ? 80 : undefined}
                    onChange={e => { setDraft({ ...draft, [key]: e.target.value }); resetResult() }} />
            </label>)}
            <label className="block space-y-1">
                <span>{t('ruleTemplates.samples')}</span>
                <Textarea className="min-h-20 font-mono" value={samples} placeholder={'1.28.3\n1.28.3-alpine'}
                    onChange={e => { setSamples(e.target.value); resetResult() }} />
            </label>
            <Button type="button" variant="outline" size="sm" disabled={!hasRule || !rules.samples.length} onClick={() => void run('test')}>{t('ruleTemplates.test')}</Button>
            {results && <div role="status" className="space-y-2">
                <p>{t('ruleTemplates.summary', { matched: results.filter(r => r.matched).length, total: results.length })}</p>
                <ul className="divide-y">{results.map((row, i) => <li key={i} className="flex flex-wrap justify-between gap-2 py-1 [overflow-wrap:anywhere]">
                    <code>{row.tag}</code>
                    <span className={row.matched ? 'font-medium' : 'text-muted-foreground'}>
                        {t(row.matched ? 'ruleTemplates.matched' : row.reason === 'excluded' ? 'ruleTemplates.excluded' : 'ruleTemplates.missed')}
                        {row.version && ` · version=${row.version}`}{row.revision && ` · revision=${row.revision}`}
                    </span>
                </li>)}</ul>
            </div>}
        </fieldset>
        {error && <p role="alert" className="text-sm text-destructive">{error}</p>}
        <DialogFooter className="flex-row flex-wrap items-center justify-end">
            {draft.id != null && <>
                <Button type="button" disabled={busy} size="sm" variant="ghost" className="mr-auto text-destructive" onClick={() => void run('delete')}>{t('common.delete')}</Button>
                <Button type="button" disabled={busy} size="sm" variant="outline" onClick={() => { setDraft({ ...draft, id: undefined, name: '' }); resetResult() }}>{t('ruleTemplates.saveAs')}</Button>
            </>}
            <Button type="button" disabled={busy} size="sm" variant="outline" onClick={back}>{t('common.cancel')}</Button>
            <Button type="button" size="sm" disabled={busy || !hasRule || !draft.name.trim()} onClick={() => void run('save')}>{t('common.save')}</Button>
        </DialogFooter>
    </>
}
