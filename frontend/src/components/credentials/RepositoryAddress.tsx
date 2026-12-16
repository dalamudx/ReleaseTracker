import { useRef } from "react"
import { useTranslation } from "react-i18next"
import type { RepositoryDirectory, TrackerChannelType } from "@/api/types"
import { FormControl } from "@/components/ui/form"
import { Combobox, ComboboxContent, ComboboxInput, ComboboxItem, ComboboxList } from "@/components/ui/combobox"
import { addressOptions, defaultAddress, normalizeAddress } from "./repositoryAddresses"

interface Props {
    type: TrackerChannelType
    directory?: RepositoryDirectory
    value: string
    onChange: (value: string) => void
    onBlur: () => void
    placeholder?: string
    enterpriseOnly?: boolean
}

export function RepositoryAddress({ type, directory, value, onChange, onBlur, placeholder, enterpriseOnly }: Props) {
    const { t } = useTranslation()
    const container = useRef<HTMLDivElement>(null)
    const choices = addressOptions(type, directory).filter(item => !enterpriseOnly || !item.official)
    const selected = choices.find(item => item.address === value) ?? null
    const query = value.trim().toLowerCase()
    const filtered = selected || !query ? choices : choices.filter(item =>
        [item.address, ...item.names].some(part => part.toLowerCase().includes(query)))
    return (
        <div ref={container} className="min-w-0">
            <Combobox items={choices} modal={false} inputValue={value} itemToStringLabel={item => item.address}
                value={selected}
                isItemEqualToValue={(a, b) => a.address === b.address}
                filteredItems={filtered}
                onValueChange={item => { if (item) onChange(item.address) }}
                onInputValueChange={(input, details) => { if (details.reason === "input-change") onChange(input) }}>
                <FormControl>
                    <ComboboxInput placeholder={placeholder || defaultAddress(type)} autoComplete="off" showTrigger={choices.length > 0}
                        onBlur={() => {
                            const base = normalizeAddress(type, value)
                            if (base && base !== value) onChange(base)
                            onBlur()
                        }} />
                </FormControl>
                {choices.length > 0 && (
                    <ComboboxContent container={container} className="min-w-(--anchor-width)" aria-label={t("repositoryAddress.suggestions")}>
                        <ComboboxList>
                            {item => (
                                <ComboboxItem key={item.address} value={item}>
                                    <div className="min-w-0">
                                        <div className="break-all">{item.address}</div>
                                        <div className="truncate text-xs text-muted-foreground">
                                            {[item.official && t("repositoryAddress.official"), ...item.names,
                                                item.count > 0 && t("repositoryAddress.usage", { count: item.count })].filter(Boolean).join(" · ")}
                                        </div>
                                    </div>
                                </ComboboxItem>
                            )}
                        </ComboboxList>
                    </ComboboxContent>
                )}
            </Combobox>
        </div>
    )
}
