import { useRef } from "react"
import { useTranslation } from "react-i18next"
import type { CredentialType, TrackerChannelType } from "@/api/types"
import { SourceIcon } from "@/components/common/SourceIcon"
import { Button } from "@/components/ui/button"
import {
    Combobox, ComboboxCollection, ComboboxContent, ComboboxEmpty, ComboboxGroup,
    ComboboxInput, ComboboxItem, ComboboxLabel, ComboboxList, ComboboxTrigger,
} from "@/components/ui/combobox"
import { FormControl } from "@/components/ui/form"

type Type = CredentialType | TrackerChannelType

export function SourceTypePicker<T extends Type>({ value, groups, label, onChange, disabled }: {
    value: T
    groups: { label: string; items: T[] }[]
    label: (type: T) => string
    onChange: (type: T) => void
    disabled?: boolean
}) {
    const { t } = useTranslation()
    const container = useRef<HTMLDivElement>(null)
    const enterprise = groups.some(group => group.items.some(item => item === "github_enterprise")) ? "github_enterprise" : "github"
    return (
        <div ref={container}>
            <Combobox<T> items={groups} value={value} disabled={disabled} onValueChange={type => type && onChange(type)}
                itemToStringLabel={label} filter={(type, query) => {
                    const aliases = type === "forgejo" ? "codeberg" : type === enterprise ? "enterprise ghes" : ""
                    return `${label(type)} ${type} ${aliases}`.toLowerCase().includes(query.trim().toLowerCase())
                }}>
                <FormControl>
                    <ComboboxTrigger render={<Button type="button" variant="outline" />} role="combobox"
                        className="w-full justify-between px-3 font-normal">
                        <span className="flex min-w-0 items-center gap-2"><SourceIcon type={value} /><span className="truncate">{label(value)}</span></span>
                    </ComboboxTrigger>
                </FormControl>
                <ComboboxContent container={container} className="min-w-(--anchor-width)">
                    <ComboboxInput showTrigger={false} aria-label={t("trackerConfig.searchType")} placeholder={t("trackerConfig.searchType")} />
                    <ComboboxEmpty>{t("trackerConfig.noType")}</ComboboxEmpty>
                    <ComboboxList>
                        {(group: { label: string; items: T[] }) => (
                            <ComboboxGroup key={group.label} items={group.items}>
                                <ComboboxLabel>{group.label}</ComboboxLabel>
                                <ComboboxCollection>
                                    {(type: T) => <ComboboxItem key={type} value={type}><SourceIcon type={type} />{label(type)}</ComboboxItem>}
                                </ComboboxCollection>
                            </ComboboxGroup>
                        )}
                    </ComboboxList>
                </ComboboxContent>
            </Combobox>
        </div>
    )
}
