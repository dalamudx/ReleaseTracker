import { useState } from 'react'
import type { UseFormReturn } from 'react-hook-form'
import { useQuery } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'
import { BookOpen, Plus, BookmarkPlus } from 'lucide-react'
import { listTemplates, type RuleTemplate } from '@/api/rule-templates'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { RuleTemplateEditor } from './RuleTemplateEditor'
import type { TrackerFormValues } from './trackerDialogHelpers'

const builtinRules = [
    ['semver', '^v?\\d+\\.\\d+\\.\\d+$', '1.28.3', 'v1.2.3'],
    ['numeric', '^\\d+\\.\\d+\\.\\d+$', '1.28.3'],
    ['prefixed', '^v\\d+\\.\\d+\\.\\d+$', 'v1.2.3'],
    ['minor', '^v?\\d+\\.\\d+$', '1.28'],
    ['four', '^v?\\d+\\.\\d+\\.\\d+\\.\\d+$', '1.2.3.4'],
    ['digits', '^\\d+$', '20261214'],
    ['date', '^\\d{4}\\.\\d{1,2}\\.\\d{1,2}$', '2026.12.14'],
    ...['alpha', 'beta', 'rc'].map(s => [s, `^v?\\d+\\.\\d+\\.\\d+-${s}[.-]?\\d*$`, `1.2.3-${s}.1`]),
    ['alpine', '^\\d+\\.\\d+\\.\\d+-alpine$', '1.28.3-alpine'],
    ['latest', '^latest$', 'latest'],
    ['nightly', '^nightly$', 'nightly'],
    ['build', '^(?<version>\\d+)\\.v[\\w_]+-(?<revision>\\d+)$', '3386.vabc_def-1', '3386.vabc_def-10'],
    ['stable', '', '1.2.3', '1.2.3-RC1'],
]
const empty: RuleTemplate = { name: '', description: '', include_pattern: '', exclude_pattern: '', samples: [] }

type LibraryProps = {
    initial?: RuleTemplate
    apply?: (item: RuleTemplate) => void
    close: () => void
}

function TemplateLibrary({ initial, apply, close }: LibraryProps) {
    const { t } = useTranslation()
    const [draft, setDraft] = useState(initial)
    const [search, setSearch] = useState('')
    const query = useQuery({ queryKey: ['rule-templates'], queryFn: listTemplates, enabled: !draft, retry: false })
    const builtins = builtinRules.map(([key, pattern, ...samples]) => ({
        ...empty, name: t(`ruleTemplates.presets.${key}`), samples, include_pattern: pattern,
        exclude_pattern: key === 'stable' ? '(?i)(alpha|beta|rc|dev|snapshot|nightly)' : '',
    }))
    const matches = (r: RuleTemplate) => [r.name, r.description, r.include_pattern, r.exclude_pattern]
        .some(value => value.toLowerCase().includes(search.trim().toLowerCase()))
    const groups = [
        { title: t('ruleTemplates.custom'), items: (query.data ?? []).filter(matches) },
        { title: t('ruleTemplates.builtin'), items: builtins.filter(matches) },
    ]
    const back = () => initial ? close() : setDraft(undefined)
    return (
        <Dialog open onOpenChange={open => { if (!open) close() }}>
            <DialogContent className="flex max-h-[90dvh] flex-col gap-3 p-4 sm:max-w-2xl sm:p-6">
                <DialogHeader className="pr-7 text-left">
                    <DialogTitle>{draft ? t(draft.id ? 'ruleTemplates.edit' : 'ruleTemplates.create') : t('ruleTemplates.title')}</DialogTitle>
                    <DialogDescription>{t('ruleTemplates.hint')}</DialogDescription>
                </DialogHeader>
                {draft ? <RuleTemplateEditor initial={draft} back={back} /> : <>
                    <div className="flex gap-2">
                        <Input type="search" aria-label={t('ruleTemplates.search')} placeholder={t('ruleTemplates.search')}
                            value={search} onChange={e => setSearch(e.target.value)} />
                        <Button type="button" variant="outline" onClick={() => setDraft(empty)}><Plus />{t('ruleTemplates.new')}</Button>
                    </div>
                    <div className="min-h-0 space-y-4 overflow-y-auto pr-1">
                        {query.isPending && <p role="status">{t('common.loading')}</p>}
                        {query.isError && <p role="alert" className="text-sm text-destructive">{t('common.loadFailedTitle')}
                            <Button type="button" variant="link" onClick={() => void query.refetch()}>{t('common.retry')}</Button></p>}
                        {query.isSuccess && groups.every(g => !g.items.length) && <p role="status" className="text-sm">{t('ruleTemplates.noResults')}</p>}
                        {groups.map(group => group.items.length > 0 && <section key={group.title}>
                            <h3 className="text-xs font-medium text-muted-foreground">{group.title}</h3>
                            <ul className="divide-y">{group.items.map(item => <li key={item.id ?? item.name} className="flex flex-wrap items-center justify-between gap-2 py-3">
                                <div className="min-w-0 flex-[1_1_13rem] text-sm [overflow-wrap:anywhere]">
                                    <p className="font-medium">{item.name}</p>
                                    {item.description && <p className="text-muted-foreground">{item.description}</p>}
                                    {item.include_pattern && <code className="text-xs">{item.include_pattern}</code>}
                                    {item.exclude_pattern && <p className="text-xs">{t('ruleTemplates.exclude')}: <code>{item.exclude_pattern}</code></p>}
                                </div>
                                <div className="flex gap-1">
                                    <Button type="button" size="sm" variant="ghost" onClick={() => setDraft(item)}>{t(item.id ? 'common.edit' : 'ruleTemplates.customize')}</Button>
                                    {apply && <Button type="button" size="sm" variant="outline" onClick={() => apply(item)}>{t('ruleTemplates.apply')}</Button>}
                                </div>
                            </li>)}</ul>
                        </section>)}
                    </div>
                </>}
            </DialogContent>
        </Dialog>
    )
}

export function RuleTemplateSettings() {
    const { t } = useTranslation()
    const [open, setOpen] = useState(false)
    return <div className="flex flex-wrap items-center justify-between gap-3 py-4">
        <div className="min-w-0 flex-[1_1_16rem]">
            <h3 className="text-sm font-medium">{t('ruleTemplates.title')}</h3>
            <p className="text-sm text-muted-foreground">{t('ruleTemplates.hint')}</p>
        </div>
        <Button type="button" variant="outline" size="sm" onClick={() => setOpen(true)}><BookOpen />{t('ruleTemplates.manage')}</Button>
        {open && <TemplateLibrary close={() => setOpen(false)} />}
    </div>
}

export function RuleTemplateActions({ form, sourceIndex, channelIndex }: {
    form: UseFormReturn<TrackerFormValues>, sourceIndex: number, channelIndex: number
}) {
    const { t } = useTranslation()
    const [open, setOpen] = useState<'list' | 'save'>()
    const path = `sources.${sourceIndex}.release_channels.${channelIndex}` as const
    const channel = form.watch(path)
    const include = channel?.include_pattern?.trim() || ''
    const exclude = channel?.exclude_pattern?.trim() || ''
    function apply(item: RuleTemplate) {
        if ((include || exclude) && (include !== item.include_pattern || exclude !== item.exclude_pattern)
            && !window.confirm(t('ruleTemplates.replace'))) return
        for (const key of ['include_pattern', 'exclude_pattern'] as const) {
            form.setValue(`${path}.${key}`, item[key], { shouldDirty: true })
            form.clearErrors(`${path}.${key}`)
        }
        setOpen(undefined)
    }
    return <div className="col-span-full flex flex-wrap gap-2">
        <Button type="button" variant="outline" size="sm" onClick={() => setOpen('list')}><BookOpen />{t('ruleTemplates.choose')}</Button>
        <Button type="button" variant="ghost" size="sm" disabled={!include && !exclude} onClick={() => setOpen('save')}><BookmarkPlus />{t('ruleTemplates.saveAs')}</Button>
        {open && <TemplateLibrary close={() => setOpen(undefined)} apply={apply}
            initial={open === 'save' ? { ...empty, include_pattern: include, exclude_pattern: exclude } : undefined} />}
    </div>
}
