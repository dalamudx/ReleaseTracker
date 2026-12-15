import type { UseFormReturn } from "react-hook-form"
import { useTranslation } from "react-i18next"

import type { TrackerChannelType } from "@/api/types"
import { Button } from "@/components/ui/button"
import { FormControl, FormField, FormItem, FormLabel, FormMessage } from "@/components/ui/form"
import { Input } from "@/components/ui/input"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { Switch } from "@/components/ui/switch"
import { getChannelLabel } from "@/lib/channel"

import {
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
}

const fields = {
    github: [["repo", "repo", "owner/repo"]],
    gitlab: [["project", "projectId", "group/project"], ["instance", "instanceUrl", "https://gitlab.com"]],
    gitea: [["repo", "giteaRepo", "owner/repo"], ["instance", "instanceUrl", "https://gitea.example.com"]],
    helm: [["chart", "chartName", "nginx"], ["repo", "chartRepo", "https://charts.bitnami.com/bitnami"]],
    container: [["image", "image", "ghcr.io/example/app:1.0"], ["registry", "registry", "docker.io"]],
} as const

export function TrackerDialogSourceConfigFields({ form, index, channelType }: TrackerDialogSourceConfigFieldsProps) {
    const { t } = useTranslation()
    const source = `sources.${index}` as const
    const config = `${source}.source_config` as const
    const git = REPO_PREFERRED_SOURCE_TYPES.includes(channelType)
    const { pendingTag, pendingDigest, release_channels } = form.watch(source)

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
            form.setValue(`${config}.registry`, ref.registry, { shouldDirty: true })
            if (pasted || ref.tag || ref.digest) {
                form.setValue(`${source}.pendingTag`, ref.tag)
                form.setValue(`${source}.pendingDigest`, ref.digest)
            }
        } else if (git) {
            const location = parseGitLocation(channelType, raw, current.instance)
            if (!location) return false
            const key = channelType === "gitlab" ? "project" : "repo"
            form.setValue(`${config}.${key}`, location.path, { shouldDirty: true })
            if (location.instance) form.setValue(`${config}.instance`, location.instance, { shouldDirty: true })
        } else {
            return false
        }
        form.clearErrors(config)
        return true
    }

    return (
        <>
            {fields[channelType].map(([key, label, placeholder], position) => (
                <FormField
                    key={key}
                    control={form.control}
                    name={`${config}.${key}`}
                    render={({ field }) => (
                        <FormItem className="min-w-0">
                            <FormLabel>{t(`tracker.fields.${label}`)}</FormLabel>
                            <FormControl>
                                <Input
                                    {...field}
                                    value={field.value ?? ""}
                                    placeholder={placeholder}
                                    onChange={event => {
                                        if (key === "image" && (pendingTag || pendingDigest)) clearReference()
                                        field.onChange(event)
                                    }}
                                    onPaste={event => {
                                        if (!position && normalize(event.clipboardData.getData("text"), true)) event.preventDefault()
                                    }}
                                    onBlur={event => {
                                        if (!position) normalize(event.currentTarget.value)
                                        field.onBlur()
                                    }}
                                    onKeyDown={event => {
                                        if (!position && event.key === "Enter") normalize(event.currentTarget.value)
                                    }}
                                />
                            </FormControl>
                            <FormMessage />
                        </FormItem>
                    )}
                />
            ))}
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
                    name={`${config}.fallback_tags`}
                    render={({ field }) => (
                        <FormItem className="flex items-center gap-2 md:col-span-2">
                            <FormControl>
                                <Switch checked={field.value ?? form.getValues("fallback_tags")} onCheckedChange={field.onChange} />
                            </FormControl>
                            <FormLabel>{t("tracker.fields.fallbackTags")}</FormLabel>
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
                                form.setValue(`${path}.include_pattern`, `^${pendingTag.replace(/\./g, "\\.")}$`, { shouldDirty: true })
                                form.setValue(`${path}.exclude_pattern`, "", { shouldDirty: true })
                                form.clearErrors(path)
                                clearReference()
                            }}>
                                {t(channel.include_pattern || channel.exclude_pattern ? "trackerConfig.replaceRule" : "trackerConfig.exact", { channel: getChannelLabel(channel.name, t) })}
                            </Button>
                        ))}
                        <Button type="button" size="sm" variant="ghost" onClick={clearReference}>{t("trackerConfig.ignore")}</Button>
                    </div>
                </div>
            )}
        </>
    )
}
