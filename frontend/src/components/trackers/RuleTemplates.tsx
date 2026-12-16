import { useState, type KeyboardEvent } from 'react'
import { useQuery } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'
import { BookmarkPlus, Check, ChevronDown, Plus, X } from 'lucide-react'
import { listTemplates, type RuleTemplate } from '@/api/rule-templates'
import { Button } from '@/components/ui/button'
import { FormControl, FormItem, FormLabel, FormMessage } from '@/components/ui/form'
import { Input } from '@/components/ui/input'
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { Popover, PopoverContent, PopoverTrigger } from '@/components/ui/popover'
import { RuleTemplateEditor } from './RuleTemplateEditor'

const presets = {
    versions: [
        ['semver', '^v?\\d+\\.\\d+\\.\\d+$', '1.28.3', 'v1.2.3'],
        ['numeric', '^\\d+\\.\\d+\\.\\d+$', '1.28.3'],
        ['prefixed', '^v\\d+\\.\\d+\\.\\d+$', 'v1.2.3'],
        ['minor', '^v?\\d+\\.\\d+$', '1.28'],
        ['four', '^v?\\d+\\.\\d+\\.\\d+\\.\\d+$', '1.2.3.4'],
        ['digits', '^\\d+$', '20261214'],
        ['date', '^\\d{4}\\.\\d{1,2}\\.\\d{1,2}$', '2026.12.14'],
        ['build', '^(?<version>\\d+)\\.v[\\w_]+-(?<revision>\\d+)$', '3386.vabc_def-1', '3386.vabc_def-10'],
    ],
    stages: [
        ['prerelease', '(?i)(alpha|beta|rc|dev|snapshot|nightly)', '1.2.3', '1.2.3-RC1'],
        ['alpha', '(?i)alpha', '1.2.3-alpha.1'],
        ['beta', '(?i)beta', '1.2.3-beta.1'],
        ['rc', '(?i)rc[.-]?\\d*', '1.2.3-rc.1'],
    ],
    tags: [
        ['alpine', '-alpine$', '1.28.3-alpine'],
        ['slim', '-slim$', '3.14-slim'],
        ['latest', '^latest$', 'latest'],
        ['nightly', '^nightly$', 'nightly'],
    ],
}
const empty: RuleTemplate = { name: '', description: '', pattern: '', samples: [] }

function useTemplates(enabled = true) {
    const { t } = useTranslation()
    const query = useQuery({ queryKey: ['rule-templates'], queryFn: listTemplates, enabled, retry: false, staleTime: 60_000 })
    const groups = [
        { title: t('ruleTemplates.custom'), items: query.data ?? [] },
        ...Object.entries(presets).map(([group, rules]) => ({
            title: t(`ruleTemplates.${group}`),
            items: rules.map(([key, pattern, ...samples]) => ({ ...empty, name: t(`ruleTemplates.presets.${key}`), pattern, samples })),
        })),
    ]
    return { query, groups }
}

// Channel saves normalize named captures; templates keep the author's spelling.
function samePattern(left: string, right?: string) {
    if (right == null) return false
    const normalize = (pattern: string) => pattern.replace(/\(\?<([A-Za-z_][\p{L}\p{N}_]*)>/gu, '(?P<$1>')
    return normalize(left) === normalize(right)
}

export function RuleSummary({ include, exclude }: { include: string, exclude: string }) {
    const { t } = useTranslation()
    const { groups } = useTemplates(Boolean(include || exclude))
    const items = groups.flatMap(g => g.items)
    const label = (pattern: string) => items.find(item => samePattern(item.pattern, pattern))?.name ?? pattern
    return <p className="min-w-0 truncate text-sm text-muted-foreground md:flex-1" title={[include, exclude].filter(Boolean).join(' · ')}>
        {include && t('trackerConfig.include', { pattern: label(include) })}
        {include && exclude && ' · '}
        {exclude && t('trackerConfig.exclude', { pattern: label(exclude) })}
        {!include && !exclude && t('trackerConfig.noRule')}
    </p>
}

function navigate(event: KeyboardEvent<HTMLDivElement>) {
    const { key, target, currentTarget } = event
    const search = currentTarget.querySelector('input')
    const choices = Array.from(currentTarget.querySelectorAll<HTMLButtonElement>('button[data-template]'))
    if (key === 'Enter' && target === search) {
        event.preventDefault()
        choices[0]?.click()
    }
    if (key !== 'ArrowDown' && key !== 'ArrowUp') return
    event.preventDefault()
    const index = choices.indexOf(target as HTMLButtonElement)
    const next = index < 0 ? (key === 'ArrowUp' ? choices.length - 1 : 0) : index + (key === 'ArrowDown' ? 1 : -1)
    const targetControl = choices[next] ?? search
    targetControl?.focus()
}

function TemplateList({ pattern, choose, manage }: {
    pattern?: string
    choose: (item: RuleTemplate) => void
    manage?: () => void
}) {
    const { t } = useTranslation()
    const [search, setSearch] = useState('')
    const { groups, query } = useTemplates()
    const filtered = groups.map(group => ({ ...group, items: group.items.filter(item =>
        [item.name, item.description, item.pattern].some(value => value.toLowerCase().includes(search.trim().toLowerCase()))) }))
    return <div className="flex min-h-0 flex-col gap-2" onKeyDown={navigate}>
        <div className="flex gap-2">
            <Input type="search" aria-label={t('ruleTemplates.search')} placeholder={t('ruleTemplates.search')}
                value={search} onChange={e => setSearch(e.target.value)} />
            {!manage && <Button type="button" variant="outline" onClick={() => choose(empty)}><Plus />{t('ruleTemplates.new')}</Button>}
        </div>
        <div className="min-h-0 space-y-3 overflow-y-auto overscroll-contain">
            {query.isPending && <p role="status">{t('common.loading')}</p>}
            {query.isError && <p role="alert" className="text-sm text-destructive">{t('common.loadFailedTitle')}
                <Button type="button" variant="link" onClick={() => void query.refetch()}>{t('common.retry')}</Button></p>}
            {query.isSuccess && filtered.every(g => !g.items.length) && <p role="status" className="text-sm">{t('ruleTemplates.noResults')}</p>}
            {filtered.map(group => group.items.length > 0 && <section key={group.title}>
                <h3 className="px-2 py-1 text-xs font-medium text-muted-foreground">{group.title}</h3>
                {group.items.map(item => <button key={item.id ?? item.name} type="button" data-template="" onClick={() => choose(item)}
                    aria-pressed={manage ? samePattern(item.pattern, pattern) : undefined}
                    className="flex w-full items-center gap-2 rounded-md px-2 py-2 text-left text-sm hover:bg-accent focus-visible:bg-accent focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-ring">
                    <span className="min-w-0 flex-1 [overflow-wrap:anywhere]">
                        <span className="block font-medium">{item.name}</span>
                        {item.description && <span className="block text-muted-foreground">{item.description}</span>}
                        <code className="block text-xs text-muted-foreground">{item.pattern}</code>
                    </span>
                    {samePattern(item.pattern, pattern) && <Check className="size-4 shrink-0" />}
                    {!manage && <span className="text-xs text-muted-foreground">{t(item.id ? 'common.edit' : 'ruleTemplates.customize')}</span>}
                </button>)}
            </section>)}
        </div>
        {manage && <Button type="button" variant="ghost" size="sm" className="border-t" onClick={manage}>{t('ruleTemplates.manage')}</Button>}
    </div>
}

function TemplateLibrary({ initial, close }: { initial?: RuleTemplate, close: () => void }) {
    const { t } = useTranslation()
    const [draft, setDraft] = useState(initial)
    return <Dialog open onOpenChange={open => { if (!open) close() }}>
        <DialogContent className="flex max-h-[90dvh] flex-col gap-3 p-4 sm:max-w-xl sm:p-6">
            <DialogHeader className="pr-7 text-left">
                <DialogTitle>{draft ? t(draft.id ? 'ruleTemplates.edit' : 'ruleTemplates.create') : t('ruleTemplates.title')}</DialogTitle>
                <DialogDescription>{t('ruleTemplates.hint')}</DialogDescription>
            </DialogHeader>
            {draft ? <RuleTemplateEditor initial={draft} back={() => initial ? close() : setDraft(undefined)} /> : <TemplateList choose={setDraft} />}
        </DialogContent>
    </Dialog>
}

export function RuleTemplateSettings() {
    const { t } = useTranslation()
    const [open, setOpen] = useState(false)
    return <div className="flex flex-wrap items-center justify-between gap-3 py-4">
        <div className="min-w-0 flex-[1_1_16rem]">
            <h3 className="text-sm font-medium">{t('ruleTemplates.title')}</h3>
            <p className="text-sm text-muted-foreground">{t('ruleTemplates.hint')}</p>
        </div>
        <Button type="button" variant="outline" size="sm" onClick={() => setOpen(true)}>{t('ruleTemplates.manage')}</Button>
        {open && <TemplateLibrary close={() => setOpen(false)} />}
    </div>
}

export function PatternField({ value, onChange, label, placeholder, ...input }: {
    value: string, onChange: (value: string) => void, label: string, placeholder: string,
    name: string, onBlur: () => void, ref: React.Ref<HTMLInputElement>
}) {
    const { t } = useTranslation()
    const [open, setOpen] = useState(false)
    const [dialog, setDialog] = useState<'save' | 'manage'>()
    const [previous, setPrevious] = useState<string>()
    const pattern = value.trim()
    function update(next: string, undo = false) {
        setPrevious(undo && value ? value : undefined)
        onChange(next)
    }
    return <FormItem className="col-span-full min-w-0 self-start gap-1 @min-[38rem]/rules:col-span-1">
        <div className="flex flex-wrap items-center justify-between gap-x-1">
            <FormLabel>{label}</FormLabel>
            <div className="flex items-center">
                <Popover modal open={open} onOpenChange={setOpen}>
                    <PopoverTrigger asChild>
                        <Button type="button" variant="ghost" size="sm" className="h-8 gap-1 px-1 text-xs sm:px-2 sm:text-sm" aria-label={`${label} · ${t('ruleTemplates.choose')}`}>
                            {t('ruleTemplates.choose')}<ChevronDown className="size-3" />
                        </Button>
                    </PopoverTrigger>
                    <PopoverContent align="end" collisionPadding={12} aria-label={label}
                        className="flex max-h-[min(28rem,var(--radix-popover-content-available-height))] w-96 max-w-[calc(100vw-1.5rem)] flex-col p-2">
                        <TemplateList pattern={pattern} choose={item => {
                            if (!samePattern(item.pattern, value)) update(item.pattern, true)
                            setOpen(false)
                        }} manage={() => { setOpen(false); setDialog('manage') }} />
                    </PopoverContent>
                </Popover>
                <Button type="button" variant="ghost" size="icon" className="size-8" aria-label={`${label} · ${t('ruleTemplates.saveAs')}`}
                    title={t('ruleTemplates.saveAs')} disabled={!pattern} onClick={() => setDialog('save')}><BookmarkPlus /></Button>
            </div>
        </div>
        <div className="relative">
            <FormControl>
                <Input {...input} spellCheck={false} autoCapitalize="none" className="pr-9 font-mono placeholder:font-sans" value={value}
                    placeholder={placeholder} onChange={e => update(e.target.value)} />
            </FormControl>
            {value && <Button type="button" variant="ghost" size="icon" className="absolute top-0.5 right-0.5 size-8 text-muted-foreground"
                aria-label={`${label} · ${t('ruleTemplates.clear')}`} onClick={() => update('')}><X /></Button>}
        </div>
        <FormMessage />
        {previous !== undefined && <div role="status" className="flex items-center gap-2 text-xs text-muted-foreground">
            {t('ruleTemplates.applied')}<Button type="button" size="sm" variant="link" className="h-6 px-0" onClick={() => update(previous)}>{t('ruleTemplates.undo')}</Button>
        </div>}
        {dialog && <TemplateLibrary close={() => setDialog(undefined)} initial={dialog === 'save' ? { ...empty, pattern } : undefined} />}
    </FormItem>
}
