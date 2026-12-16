import type { UseFormReturn } from "react-hook-form"
import { useTranslation } from "react-i18next"

import { useState } from "react"
import { toast } from "sonner"
import type { RepositoryDirectory, TrackerChannelType } from "@/api/types"
import { CredentialDialog } from "@/components/credentials/CredentialDialog"
import { getCredentialTypeLabel } from "@/components/credentials/credentialTypeLabels"
import { RepositoryAddress } from "@/components/credentials/RepositoryAddress"
import { addressField, credentialAddress, defaultAddress, normalizeAddress, resolveGitLocation } from "@/components/credentials/repositoryAddresses"
import { SourceIcon } from "@/components/common/SourceIcon"
import { Button } from "@/components/ui/button"
import { FormControl, FormField, FormItem, FormLabel, FormMessage } from "@/components/ui/form"
import { Input } from "@/components/ui/input"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { getChannelLabel } from "@/lib/channel"

import {
    getCredentialTypeFilter,
    FORGEJO_INSTANCES,
    GIT_MODE_OPTIONS,
    GITHUB_FETCH_MODE_OPTIONS,
    parseContainerReference,
    parseGitLocation,
    REPO_PREFERRED_SOURCE_TYPES,
    type TrackerFormValues,
} from "./trackerDialogHelpers"

interface TrackerDialogSourceConfigFieldsProps {
    form: UseFormReturn<TrackerFormValues>
    index: number
    channelType: TrackerChannelType
    directory?: RepositoryDirectory
    onDetect: (type: TrackerChannelType, location: { path: string; instance?: string }) => void
}

const fields = {
    github: [["instance", "instanceUrl", "https://github.com"], ["repo", "repo", "owner/repo"]],
    gitlab: [["instance", "instanceUrl", "https://gitlab.com"], ["project", "projectId", "group/project"]],
    gitea: [["instance", "instanceUrl", "https://gitea.com"], ["repo", "repo", "owner/repo"]],
    forgejo: [["instance", "instanceUrl", FORGEJO_INSTANCES[0]], ["repo", "repo", "owner/repo"]],
    gitee: [["repo", "repo", "owner/repo"]],
    gitcode: [["repo", "repo", "owner/repo"]],
    cnb: [["repo", "repositoryPath", "group/team/repo"]],
    helm: [["repo", "chartRepo", "https://charts.bitnami.com/bitnami"], ["chart", "chartName", "nginx"]],
    container: [["registry", "registry", "docker.io"], ["image", "image", "ghcr.io/example/app:1.0"]],
} as const

export function TrackerDialogSourceConfigFields({ form, index, channelType, directory, onDetect }: TrackerDialogSourceConfigFieldsProps) {
    const { t } = useTranslation()
    const source = `sources.${index}` as const
    const config = `${source}.source_config` as const
    const git = REPO_PREFERRED_SOURCE_TYPES.includes(channelType)
    const { sourceId, pendingTag, pendingDigest, release_channels, credential_name, source_config } = form.watch(source)
    const [creating, setCreating] = useState(false)
    const [addressChosen, setAddressChosen] = useState(false)
    const addressKey = addressField(channelType)
    const fallback = defaultAddress(channelType)
    const rawAddress = addressKey ? source_config[addressKey] ?? "" : ""
    const address = normalizeAddress(channelType, rawAddress) ?? (rawAddress ? "" : fallback)
    const allowed = getCredentialTypeFilter(channelType, address)
    const canSwitch = !sourceId && !addressChosen && !credential_name && address === fallback
    const choices = (directory?.items ?? []).flatMap(item => {
        const base = credentialAddress(channelType, item)
        const compatible = allowed.includes(item.type) || channelType === "github" && canSwitch && item.type === "github_enterprise"
        if (!compatible || channelType === "container" && item.type === "gitlab" && !base) return []
        const switchTo = base && base !== address ? base : ""
        if (switchTo && !canSwitch) return []
        return [{ ...item, switchTo }]
    }).sort((a, b) => Number(!!a.switchTo) - Number(!!b.switchTo))

    function changeAddress(value: string) {
        if (!addressKey) return
        setAddressChosen(!!value)
        const next = normalizeAddress(channelType, value) ?? (value ? "" : fallback)
        if (credential_name && next !== address) {
            form.setValue(`${source}.credential_name`, "", { shouldDirty: true })
            toast.info(t("repositoryAddress.cleared"))
        }
        form.setValue(`${config}.${addressKey}`, value, { shouldDirty: true })
        form.clearErrors(`${config}.${addressKey}`)
    }

    function chooseCredential(name: string, base?: string) {
        if (addressKey && base) form.setValue(`${config}.${addressKey}`, base, { shouldDirty: true })
        form.setValue(`${source}.credential_name`, name, { shouldDirty: true })
        form.clearErrors(`${source}.credential_name`)
    }

    function clearReference() {
        form.setValue(`${source}.pendingTag`, undefined)
        form.setValue(`${source}.pendingDigest`, undefined)
        form.clearErrors(`${config}.image`)
    }

    function normalize(raw: string, pasted = false) {
        const current = form.getValues(config)
        if (channelType === "container") {
            const ref = parseContainerReference(raw, current.registry)
            if (!ref) return false
            form.setValue(`${config}.image`, ref.image, { shouldDirty: true })
            if (ref.registry !== current.registry) changeAddress(ref.registry)
            if (pasted || ref.tag || ref.digest) {
                form.setValue(`${source}.pendingTag`, ref.tag)
                form.setValue(`${source}.pendingDigest`, ref.digest)
            }
        } else if (git) {
            const parsed = resolveGitLocation(raw, channelType, current.instance, directory)
            if (!parsed) return false
            const { type, location } = parsed
            if (type !== channelType) {
                onDetect(type, location)
                return true
            }
            const key = type === "gitlab" ? "project" : "repo"
            form.setValue(`${config}.${key}`, location.path, { shouldDirty: true })
            if (location.instance !== undefined) changeAddress(location.instance)
        } else {
            return false
        }
        form.clearErrors(config)
        return true
    }

    return (
        <>
            {fields[channelType].map(([key, label, placeholder]) => (
                <FormField
                    key={key}
                    control={form.control}
                    name={`${config}.${key}`}
                    rules={{ validate: value => {
                        if (key === addressKey && value?.trim()) {
                            const base = normalizeAddress(channelType, value)
                            if (!base || (credential_name && base.startsWith("http:"))) return t(channelType === "github" ? "trackerConfig.invalidGitHubInstance" : "trackerConfig.invalidGitInstance")
                        }
                        if (channelType === "cnb" && key === "repo" && !parseGitLocation("cnb", value ?? "")) return t("trackerConfig.invalidRepo")
                        return true
                    } }}
                    render={({ field }) => (
                        <FormItem className="min-w-0">
                            <FormLabel>{t(`tracker.fields.${label}`)}</FormLabel>
                            {key === addressKey ? (
                                <RepositoryAddress type={channelType} directory={directory} placeholder={placeholder}
                                    value={field.value ?? ""} onChange={changeAddress} onBlur={field.onBlur} />
                            ) : (
                                <FormControl>
                                    <Input {...field} value={field.value ?? ""} placeholder={placeholder}
                                        onChange={event => {
                                            if (key === "image" && (pendingTag || pendingDigest)) clearReference()
                                            field.onChange(event)
                                        }}
                                        onPaste={event => {
                                            if (normalize(event.clipboardData.getData("text"), true)) event.preventDefault()
                                        }}
                                        onBlur={event => {
                                            normalize(event.currentTarget.value)
                                            field.onBlur()
                                        }}
                                        onKeyDown={event => {
                                            if (event.key === "Enter" && normalize(event.currentTarget.value)) event.preventDefault()
                                        }} />
                                </FormControl>
                            )}
                            <FormMessage />
                            {git && key !== addressKey && <p className="text-xs text-muted-foreground">{t("repositoryAddress.paste")}</p>}
                        </FormItem>
                    )}
                />
            ))}
            <FormField control={form.control} name={`${source}.credential_name`} render={({ field }) => (
                <FormItem className="min-w-0">
                    <div className="flex items-center justify-between gap-2">
                        <FormLabel>{t("trackers.aggregate.fields.credential")}</FormLabel>
                        <Button type="button" variant="link" className="h-auto p-0 text-xs" onClick={() => setCreating(true)}>
                            {t("credentials.addNew")}
                        </Button>
                    </div>
                    <Select value={field.value ? `name:${field.value}` : "none"} onValueChange={value => {
                        const item = choices.find(c => `name:${c.name}` === value)
                        if (item) chooseCredential(item.name, item.switchTo)
                        else if (value === "none") chooseCredential("")
                    }}>
                        <FormControl>
                            <SelectTrigger className="w-full"><SelectValue>{field.value ? (
                                <span className="flex min-w-0 items-center gap-2">
                                    <SourceIcon type={directory?.items.find(item => item.name === field.value)?.type ?? channelType} />
                                    <span className="truncate">{field.value}</span>
                                </span>
                            ) : t("trackers.aggregate.fields.none")}</SelectValue></SelectTrigger>
                        </FormControl>
                        <SelectContent>
                            <SelectItem value="none">{t("trackers.aggregate.fields.none")}</SelectItem>
                            {choices.map(item => (
                                <SelectItem key={item.id} value={`name:${item.name}`}>
                                    <SourceIcon type={item.type} />
                                    <span className="break-all">{item.name} ({getCredentialTypeLabel(t, item.type)})
                                        {item.switchTo && <span className="block text-xs text-muted-foreground">{t("repositoryAddress.switch", { address: item.switchTo })}</span>}
                                    </span>
                                </SelectItem>
                            ))}
                        </SelectContent>
                    </Select>
                    <FormMessage />
                </FormItem>
            )} />
            {creating && <CredentialDialog open onOpenChange={setCreating} onCreated={chooseCredential}
                presetAddress={address} presetType={channelType === "container" ? "docker" : channelType === "github" && address !== fallback ? "github_enterprise" : channelType} />}
            {channelType === "github" && (
                <FormField
                    control={form.control}
                    name={`${config}.fetch_mode`}
                    render={({ field }) => (
                        <FormItem>
                            <FormLabel>{t("tracker.fields.githubFetchMode")}</FormLabel>
                            <Select value={field.value ?? form.getValues("github_fetch_mode")} onValueChange={mode => {
                                field.onChange(mode)
                                form.clearErrors(`${source}.credential_name`)
                            }}>
                                <FormControl><SelectTrigger><SelectValue /></SelectTrigger></FormControl>
                                <SelectContent>
                                    {GITHUB_FETCH_MODE_OPTIONS.map(option => (
                                        <SelectItem key={option.value} value={option.value}>{t(option.labelKey)}</SelectItem>
                                    ))}
                                </SelectContent>
                            </Select>
                            <FormMessage />
                        </FormItem>
                    )}
                />
            )}
            {git && (
                <FormField
                    control={form.control}
                    name={`${config}.git_mode`}
                    render={({ field }) => (
                        <FormItem>
                            <FormLabel>{t("tracker.fields.gitMode")}</FormLabel>
                            <Select value={field.value ?? ((source_config.fallback_tags ?? form.getValues("fallback_tags")) ? "release_first" : "releases")} onValueChange={field.onChange}>
                                <FormControl><SelectTrigger><SelectValue /></SelectTrigger></FormControl>
                                <SelectContent>
                                    {GIT_MODE_OPTIONS.map(option => (
                                        <SelectItem key={option.value} value={option.value}>{t(option.labelKey)}</SelectItem>
                                    ))}
                                </SelectContent>
                            </Select>
                            <FormMessage />
                        </FormItem>
                    )}
                />
            )}
            {channelType === "container" && (pendingTag || pendingDigest) && (
                <div role="status" className="space-y-2 text-sm md:col-span-2">
                    {pendingDigest && <p className="break-all">{t("trackerConfig.digest", { digest: pendingDigest })}</p>}
                    {pendingTag && <p className="break-all">{t("trackerConfig.pastedTag", { tag: pendingTag })}</p>}
                    <div className="flex flex-wrap gap-2">
                        {pendingTag && release_channels.map((channel, channelIndex) => (
                            <Button key={channel.release_channel_key} type="button" size="sm" variant="outline" onClick={() => {
                                const path = `${source}.release_channels.${channelIndex}` as const
                                const literalTag = pendingTag.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")
                                form.setValue(`${path}.include_pattern`, `^${literalTag}$`, { shouldDirty: true })
                                form.clearErrors(`${path}.include_pattern`)
                                clearReference()
                            }}>
                                {t(channel.include_pattern ? "trackerConfig.replaceRule" : "trackerConfig.exact", { channel: getChannelLabel(channel.name, t) })}
                            </Button>
                        ))}
                        <Button type="button" size="sm" variant="ghost" onClick={clearReference}>{t("trackerConfig.ignore")}</Button>
                    </div>
                </div>
            )}
        </>
    )
}
