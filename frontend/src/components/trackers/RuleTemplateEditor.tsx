import { useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { deleteTemplate, sampleTags, saveTemplate, type RuleTemplate } from '@/api/rule-templates'
import { Button } from '@/components/ui/button'
import { DialogFooter } from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { RuleTest } from './RuleTest'

export function RuleTemplateEditor({ initial, back }: { initial: RuleTemplate, back: () => void }) {
    const { t } = useTranslation()
    const client = useQueryClient()
    const [draft, setDraft] = useState(initial)
    const [samples, setSamples] = useState(initial.samples.join('\n'))
    const [error, setError] = useState('')
    const [busy, setBusy] = useState(false)
    const pattern = draft.pattern.trim()
    async function run(action: 'save' | 'delete') {
        if (action === 'delete' && !window.confirm(t('ruleTemplates.confirmDelete', { name: initial.name }))) return
        setError('')
        setBusy(true)
        try {
            if (action === 'delete' && draft.id != null) await deleteTemplate(draft.id)
            else await saveTemplate({ ...draft, pattern, samples: sampleTags(samples), name: draft.name.trim(), description: draft.description.trim() })
            await client.invalidateQueries({ queryKey: ['rule-templates'] })
            toast.success(t(action === 'delete' ? 'common.deleted' : 'common.saved'), { position: 'bottom-center' })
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
            {(['name', 'pattern', 'description'] as const).map(key => <label className="block space-y-1" key={key}>
                <span>{t(`ruleTemplates.${key}`)}</span>
                <Input className={key === 'pattern' ? 'font-mono' : ''} spellCheck={false} value={draft[key]} maxLength={key === 'name' ? 80 : undefined}
                    onChange={e => { setDraft({ ...draft, [key]: e.target.value }); setError('') }} />
            </label>)}
            <RuleTest include={pattern} samples={samples} onSamples={value => { setSamples(value); setError('') }} />
        </fieldset>
        {error && <p role="alert" className="text-sm text-destructive">{error}</p>}
        <DialogFooter className="flex-row flex-wrap items-center justify-end">
            {draft.id != null && <>
                <Button type="button" disabled={busy} size="sm" variant="ghost" className="mr-auto text-destructive" onClick={() => void run('delete')}>{t('common.delete')}</Button>
                <Button type="button" disabled={busy} size="sm" variant="outline" onClick={() => { setDraft({ ...draft, id: undefined, name: '' }); setError('') }}>{t('ruleTemplates.saveAs')}</Button>
            </>}
            <Button type="button" disabled={busy} size="sm" variant="outline" onClick={back}>{t('common.cancel')}</Button>
            <Button type="button" size="sm" disabled={busy || !pattern || !draft.name.trim()} onClick={() => void run('save')}>{t('common.save')}</Button>
        </DialogFooter>
    </>
}
