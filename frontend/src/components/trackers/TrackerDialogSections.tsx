import { ChevronDown, ChevronRight, Plus, Trash2 } from "lucide-react"
import type { UseFieldArrayReturn, UseFormReturn } from "react-hook-form"
import { useTranslation } from "react-i18next"
import { HeightTransition } from "@/components/ui/height-transition"

import type { ApiCredential, ReleaseChannelInput, TrackerChannelType } from "@/api/types"
import { Button } from "@/components/ui/button"
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card"
import {
    FormControl,
    FormDescription,
    FormField,
    FormItem,
    FormLabel,
    FormMessage,
} from "@/components/ui/form"
import { Input } from "@/components/ui/input"
import {
    Select,
    SelectContent,
    SelectItem,
    SelectTrigger,
    SelectValue,
} from "@/components/ui/select"
import { Switch } from "@/components/ui/switch"
import { Textarea } from "@/components/ui/textarea"

import { ChannelOrderPreview } from "./ChannelOrderPreview"
import { RuleTemplateActions } from "./RuleTemplates"
import { SourcePreview } from "./SourcePreview"
import { TrackerDialogSourceConfigFields } from "./TrackerDialogSourceConfigFields"
import { getCredentialTypeLabel } from "@/components/credentials/credentialTypeLabels"
import {
    CHANGELOG_EXTRACTION_MODE_OPTIONS,
    CHANGELOG_REF_STRATEGY_OPTIONS,
    getCredentialTypeFilter,
    getReleaseChannelHeaderLabel,
    getReleaseChannelIdentity,
    getSupportedChangelogSources,
    getTrackerSourceHeaderLabel,
    RELEASE_CHANNEL_PRESETS,
    REPO_PREFERRED_SOURCE_TYPES,
    RELEASE_TYPE_OPTIONS,
    SOURCE_TYPE_OPTIONS,
    supportsReleaseTypeFilter,
    type TrackerFormValues,
} from "./trackerDialogHelpers"
import { getChannelLabel } from "@/lib/channel"

interface TrackerDialogIdentitySectionProps {
    form: UseFormReturn<TrackerFormValues>
    trackerName?: string | null
}

export function TrackerDialogIdentitySection({ form, trackerName }: TrackerDialogIdentitySectionProps) {
    const { t } = useTranslation()

    return (
        <Card className="h-full gap-4 border-border/70 bg-background shadow-sm">
            <CardHeader className="pb-3">
                <CardTitle>{t("trackers.aggregate.identity.title")}</CardTitle>
            </CardHeader>
            <CardContent className="grid gap-4 md:grid-cols-2">
                <FormField
                    control={form.control}
                    name="name"
                    rules={{
                        required: t("trackers.aggregate.validation.nameRequired"),
                        validate: (value) => value.trim().length > 0 || t("trackers.aggregate.validation.nameRequired"),
                    }}
                    render={({ field }) => (
                        <FormItem className="md:col-span-2">
                            <FormLabel>{t("trackers.aggregate.fields.name")}</FormLabel>
                            <FormControl>
                                <Input {...field} placeholder={t("trackers.aggregate.fields.namePlaceholder")} disabled={!!trackerName} />
                            </FormControl>
                            <FormMessage />
                        </FormItem>
                    )}
                />

                <FormField
                    control={form.control}
                    name="description"
                    render={({ field }) => (
                        <FormItem className="md:col-span-2 w-full max-w-3xl">
                            <FormLabel>{t("common.description")}</FormLabel>
                            <FormControl>
                                <Textarea {...field} value={field.value ?? ""} placeholder={t("trackers.aggregate.fields.descriptionPlaceholder")} />
                            </FormControl>
                            <FormMessage />
                        </FormItem>
                    )}
                />

                <FormField
                    control={form.control}
                    name="enabled"
                    render={({ field }) => (
                        <FormItem className="flex items-center justify-between rounded-lg border border-border/50 px-4 py-3 md:col-span-2">
                            <div className="space-y-1">
                                <FormLabel>{t("trackers.aggregate.fields.enabled")}</FormLabel>
                                <FormDescription>{t("trackers.aggregate.fields.enabledDescription")}</FormDescription>
                            </div>
                            <FormControl>
                                <Switch checked={field.value} onCheckedChange={field.onChange} />
                            </FormControl>
                        </FormItem>
                    )}
                />
            </CardContent>
        </Card>
    )
}

interface TrackerDialogTrackerChannelsSectionProps {
    form: UseFormReturn<TrackerFormValues>
    trackerChannelsFieldArray: UseFieldArrayReturn<TrackerFormValues, "sources">
    watchedTrackerChannels: TrackerFormValues["sources"]
    credentials: ApiCredential[]
    expandedReleaseChannels: Record<string, boolean>
    sourceListError: string | null
    releaseChannelListError: string | null
    onAddSource: () => void
    onRemoveSource: (index: number) => void
    onAddReleaseChannel: (trackerChannelIndex: number) => void
    onRemoveReleaseChannel: (trackerChannelIndex: number, releaseChannelIndex: number) => void
    onToggleReleaseChannelExpanded: (releaseChannelKey: string) => void
    onClearReleaseChannelListError: () => void
}

export function TrackerDialogTrackerChannelsSection({
    form,
    trackerChannelsFieldArray,
    watchedTrackerChannels,
    credentials,
    expandedReleaseChannels,
    sourceListError,
    releaseChannelListError,
    onAddSource,
    onRemoveSource,
    onAddReleaseChannel,
    onRemoveReleaseChannel,
    onToggleReleaseChannelExpanded,
    onClearReleaseChannelListError,
}: TrackerDialogTrackerChannelsSectionProps) {
    const { t } = useTranslation()

    function changeSourceType(index: number, type: TrackerChannelType) {
        const source = form.getValues(`sources.${index}`)
        if (!type || type === source.source_type) return
        const credential = credentials.find(item => item.name === source.credential_name)
        const compatible = credential && getCredentialTypeFilter(type).includes(credential.type)
        const keepType = supportsReleaseTypeFilter(source.source_type) && supportsReleaseTypeFilter(type)
        form.clearErrors(`sources.${index}`)
        trackerChannelsFieldArray.update(index, {
            ...source,
            source_type: type,
            source_config: {
                repo: "", chart: "", project: "", image: "", registry: "",
                instance: type === "gitlab" ? "https://gitlab.com" : "",
                fetch_mode: type === "github" ? form.getValues("github_fetch_mode") : undefined,
                fallback_tags: REPO_PREFERRED_SOURCE_TYPES.includes(type) ? source.source_config.fallback_tags : undefined,
            },
            credential_name: compatible ? source.credential_name : "",
            pendingTag: undefined,
            pendingDigest: undefined,
            release_channels: source.release_channels.map(channel => ({
                ...channel, type: keepType ? channel.type : "release",
            })),
        })
    }

    return (
        <Card className="gap-4 border-border/70 bg-background shadow-sm">
            <CardHeader className="flex flex-row items-start justify-between gap-4 border-b border-border/50 pb-4">
                <div className="space-y-1.5">
                    <CardTitle>{t("trackers.aggregate.trackerChannels.title")}</CardTitle>
                </div>
                <Button type="button" variant="outline" onClick={onAddSource}>
                    <Plus className="h-4 w-4" />
                    {t("trackers.aggregate.trackerChannels.add")}
                </Button>
            </CardHeader>
            <CardContent className="space-y-5">
                {watchedTrackerChannels.length > 1 && (
                    <FormField
                        control={form.control}
                        name="primary_changelog_source_key"
                        render={({ field }) => (
                            <FormItem className="max-w-lg">
                                <FormLabel>{t("trackers.aggregate.fields.primarySource")}</FormLabel>
                                <Select value={field.value} onValueChange={field.onChange} disabled={!watchedTrackerChannels.some(source => source.enabled)}>
                                    <FormControl>
                                        <SelectTrigger><SelectValue placeholder={t("trackers.aggregate.fields.primarySourcePlaceholder")} /></SelectTrigger>
                                    </FormControl>
                                    <SelectContent>
                                        {watchedTrackerChannels.map((source, index) => source.source_key.trim() && (
                                            <SelectItem key={index} value={source.source_key.trim()} disabled={!source.enabled}>
                                                {getTrackerSourceHeaderLabel(source, t)} · {source.source_key}
                                            </SelectItem>
                                        ))}
                                    </SelectContent>
                                </Select>
                                <FormDescription>{t("trackers.aggregate.fields.primarySourceDescription")}</FormDescription>
                            </FormItem>
                        )}
                    />
                )}
                {sourceListError ? <p role="alert" className="text-destructive text-sm font-medium">{sourceListError}</p> : null}
                {releaseChannelListError ? <p className="text-destructive text-sm font-medium">{releaseChannelListError}</p> : null}

                {trackerChannelsFieldArray.fields.map((field, index) => {
                    const source = watchedTrackerChannels[index] ?? field
                    const channelType = source.source_type
                    const label = getTrackerSourceHeaderLabel(source, t)
                    const typeLabel = SOURCE_TYPE_OPTIONS.find(option => option.value === channelType)?.labelKey
                    const credentialOptions = credentials.filter((credential) => getCredentialTypeFilter(channelType).includes(credential.type))
                    const releaseChannels = watchedTrackerChannels[index]?.release_channels ?? []

                    return (
                        <div key={field.id} className="min-w-0 rounded-lg border border-border/70">
                            <div className="flex flex-col gap-3 border-b border-border/60 bg-muted/35 px-4 py-3 md:flex-row md:items-center md:justify-between">
                                <div className="min-w-0">
                                    <div className="truncate text-sm font-semibold" title={label}>{label}</div>
                                    <div className="mt-1 text-xs text-muted-foreground">{typeLabel ? t(typeLabel) : channelType}</div>
                                </div>

                                <div className="flex items-center gap-2">
                                    <FormField
                                        control={form.control}
                                        name={`sources.${index}.enabled`}
                                        render={({ field: enabledField }) => (
                                            <FormItem className="flex items-center gap-2 space-y-0">
                                                <FormLabel className="text-sm font-normal">{t("common.enabled")}</FormLabel>
                                                <FormControl>
                                                    <Switch checked={enabledField.value} onCheckedChange={enabledField.onChange} />
                                                </FormControl>
                                            </FormItem>
                                        )}
                                    />

                                    <Button
                                        type="button"
                                        variant="ghost"
                                        size="icon"
                                        onClick={() => onRemoveSource(index)}
                                        aria-label={t("trackerConfig.removeSource", { name: label })}
                                        disabled={watchedTrackerChannels.length <= 1}
                                    >
                                        <Trash2 className="h-4 w-4" />
                                    </Button>
                                </div>
                            </div>

                            <div className="space-y-4 p-4">
                                <div className="grid items-start gap-4 md:grid-cols-3">
                                    <FormField
                                        control={form.control}
                                        name={`sources.${index}.source_key`}
                                        render={({ field: channelKeyField }) => (
                                            <FormItem className="w-full">
                                                <FormLabel>{t("trackers.aggregate.fields.sourceKey")}</FormLabel>
                                                <FormControl>
                                                    <Input
                                                        {...channelKeyField}
                                                        readOnly={field.persisted}
                                                        className="read-only:bg-muted read-only:text-muted-foreground"
                                                        onChange={event => {
                                                            const old = channelKeyField.value.trim()
                                                            if (old && old === form.getValues("primary_changelog_source_key")) {
                                                                form.setValue("primary_changelog_source_key", event.target.value.trim())
                                                            }
                                                            if (old && old === form.getValues("release_notes.changelog_source_key")) {
                                                                form.setValue("release_notes.changelog_source_key", event.target.value.trim())
                                                            }
                                                            channelKeyField.onChange(event)
                                                        }}
                                                        placeholder={t("trackers.aggregate.fields.sourceKeyPlaceholder")}
                                                    />
                                                </FormControl>
                                                <FormMessage />
                                            </FormItem>
                                        )}
                                    />

                                    <FormField
                                        control={form.control}
                                        name={`sources.${index}.source_type`}
                                        render={({ field: channelTypeField }) => (
                                            <FormItem className="w-full">
                                                <FormLabel>{t("trackers.aggregate.fields.sourceType")}</FormLabel>
                                                <Select value={channelTypeField.value} onValueChange={value => changeSourceType(index, value as TrackerChannelType)}>
                                                    <FormControl>
                                                        <SelectTrigger>
                                                            <SelectValue />
                                                        </SelectTrigger>
                                                    </FormControl>
                                                    <SelectContent>
                                                        {SOURCE_TYPE_OPTIONS.map((option) => (
                                                            <SelectItem key={option.value} value={option.value}>{t(option.labelKey)}</SelectItem>
                                                        ))}
                                                    </SelectContent>
                                                </Select>
                                                <FormMessage />
                                            </FormItem>
                                        )}
                                    />

                                    <FormField
                                        control={form.control}
                                        name={`sources.${index}.credential_name`}
                                        render={({ field: credentialField }) => (
                                            <FormItem className="w-full">
                                                <FormLabel>{t("trackers.aggregate.fields.credential")}</FormLabel>
                                                <Select value={credentialField.value || "none"} onValueChange={(value) => credentialField.onChange(value === "none" ? "" : value)}>
                                                    <FormControl>
                                                        <SelectTrigger>
                                                            <SelectValue placeholder={t("trackers.aggregate.fields.credentialPlaceholder")} />
                                                        </SelectTrigger>
                                                    </FormControl>
                                                    <SelectContent>
                                                        <SelectItem value="none">{t("trackers.aggregate.fields.none")}</SelectItem>
                                                        {credentialOptions.map((credential) => (
                                                            <SelectItem key={credential.id} value={credential.name}>
                                                                {credential.name} ({getCredentialTypeLabel(t, credential.type)})
                                                            </SelectItem>
                                                        ))}
                                                    </SelectContent>
                                                </Select>
                                                <FormMessage />
                                            </FormItem>
                                        )}
                                    />
                                </div>

                                <HeightTransition className="grid items-start gap-4 md:grid-cols-2">
                                    <TrackerDialogSourceConfigFields form={form} index={index} channelType={channelType} />
                                </HeightTransition>
                                <SourcePreview form={form} sourceIndex={index} />
                            </div>

                            <div className="mx-4 mb-4 space-y-3 border-t border-border/50 pt-4">
                                <div className="flex flex-col gap-3 md:flex-row md:items-start md:justify-between">
                                    <div className="text-sm font-semibold text-foreground/90">{t("trackers.aggregate.releaseChannels.title")}</div>
                                    <Button
                                        type="button"
                                        variant="outline"
                                        size="sm"
                                        onClick={() => onAddReleaseChannel(index)}
                                        disabled={releaseChannels.length >= RELEASE_CHANNEL_PRESETS.length}
                                    >
                                        <Plus className="h-4 w-4" />
                                        {t("trackers.aggregate.releaseChannels.add")}
                                    </Button>
                                </div>

                                {releaseChannels.length === 0 ? (
                                    <p role="status" className="text-sm text-muted-foreground">{t("trackerConfig.emptyChannels")}</p>
                                ) : releaseChannels.map((releaseChannel, releaseChannelIndex) => (
                                    <TrackerDialogReleaseChannelPanel
                                        key={getReleaseChannelIdentity(
                                            releaseChannel,
                                            watchedTrackerChannels[index]?.source_key || `source-${index + 1}`,
                                            releaseChannelIndex,
                                        )}
                                        form={form}
                                        trackerChannelIndex={index}
                                        releaseChannel={releaseChannel}
                                        sourceType={channelType}
                                        releaseChannelIndex={releaseChannelIndex}
                                        releaseChannels={releaseChannels}
                                        ownerChannelKey={watchedTrackerChannels[index]?.source_key || `source-${index + 1}`}
                                        expandedReleaseChannels={expandedReleaseChannels}
                                        onRemoveReleaseChannel={onRemoveReleaseChannel}
                                        onToggleReleaseChannelExpanded={onToggleReleaseChannelExpanded}
                                        onClearReleaseChannelListError={onClearReleaseChannelListError}
                                    />
                                ))}
                            </div>
                        </div>
                    )
                })}
            </CardContent>
        </Card>
    )
}

interface TrackerDialogReleaseNotesSectionProps {
    form: UseFormReturn<TrackerFormValues>
    watchedTrackerChannels: TrackerFormValues["sources"]
}

export function TrackerDialogReleaseNotesSection({ form, watchedTrackerChannels }: TrackerDialogReleaseNotesSectionProps) {
    const { t } = useTranslation()
    const supportedSources = getSupportedChangelogSources({ sources: watchedTrackerChannels })
    const selectedSource = form.watch("release_notes.source")
    const selectedRefStrategy = form.watch("release_notes.ref_strategy")
    const selectedExtractionMode = form.watch("release_notes.extraction_mode")

    if (supportedSources.length === 0) return null
    return (
        <Card className="gap-4 border-border/70 bg-background shadow-sm">
            <CardHeader className="pb-3">
                <CardTitle>{t("trackers.aggregate.releaseNotes.title")}</CardTitle>
            </CardHeader>
            <CardContent className="space-y-4">
                <FormField
                    control={form.control}
                    name="release_notes.source"
                    render={({ field }) => (
                        <FormItem>
                            <FormLabel>{t("trackers.aggregate.releaseNotes.fields.source")}</FormLabel>
                            <Select
                                value={field.value}
                                onValueChange={(value) => field.onChange(value)}
                            >
                                <FormControl>
                                    <SelectTrigger className="w-full max-w-md">
                                        <SelectValue />
                                    </SelectTrigger>
                                </FormControl>
                                <SelectContent>
                                    <SelectItem value="release_notes">{t("trackers.aggregate.releaseNotes.options.releaseNotes")}</SelectItem>
                                    <SelectItem value="custom_changelog">
                                        {t("trackers.aggregate.releaseNotes.options.customChangelog")}
                                    </SelectItem>
                                </SelectContent>
                            </Select>
                            <FormDescription>{t("trackers.aggregate.releaseNotes.description")}</FormDescription>
                            <FormMessage />
                        </FormItem>
                    )}
                />

                {selectedSource === "custom_changelog" ? (
                    <div className="grid items-start gap-4 md:grid-cols-2">
                        <FormField
                            control={form.control}
                            name="release_notes.changelog_source_key"
                            render={({ field }) => (
                                <FormItem className="w-full max-w-md">
                                    <FormLabel>{t("trackers.aggregate.releaseNotes.fields.repositorySource")}</FormLabel>
                                    <Select value={field.value} onValueChange={field.onChange}>
                                        <FormControl>
                                            <SelectTrigger>
                                                <SelectValue placeholder={t("trackers.aggregate.releaseNotes.fields.repositorySourcePlaceholder")} />
                                            </SelectTrigger>
                                        </FormControl>
                                        <SelectContent>
                                            {supportedSources.map((source, index) => source.source_key.trim() && (
                                                <SelectItem key={index} value={source.source_key.trim()}>
                                                    {getTrackerSourceHeaderLabel(source, t)} · {source.source_key}
                                                </SelectItem>
                                            ))}
                                        </SelectContent>
                                    </Select>
                                    <FormMessage />
                                </FormItem>
                            )}
                        />

                        <FormField
                            control={form.control}
                            name="release_notes.path_template"
                            render={({ field }) => (
                                <FormItem className="w-full max-w-md">
                                    <FormLabel>{t("trackers.aggregate.releaseNotes.fields.pathTemplate")}</FormLabel>
                                    <FormControl>
                                        <Input {...field} placeholder="CHANGELOG.md" />
                                    </FormControl>
                                    <FormDescription>{t("trackers.aggregate.releaseNotes.fields.pathTemplateDescription")}</FormDescription>
                                    <FormMessage />
                                </FormItem>
                            )}
                        />

                        <FormField
                            control={form.control}
                            name="release_notes.ref_strategy"
                            render={({ field }) => (
                                <FormItem className="w-full max-w-md">
                                    <FormLabel>{t("trackers.aggregate.releaseNotes.fields.refStrategy")}</FormLabel>
                                    <Select value={field.value} onValueChange={field.onChange}>
                                        <FormControl>
                                            <SelectTrigger>
                                                <SelectValue />
                                            </SelectTrigger>
                                        </FormControl>
                                        <SelectContent>
                                            {CHANGELOG_REF_STRATEGY_OPTIONS.map((option) => (
                                                <SelectItem key={option.value} value={option.value}>{t(option.labelKey)}</SelectItem>
                                            ))}
                                        </SelectContent>
                                    </Select>
                                    <FormMessage />
                                </FormItem>
                            )}
                        />

                        {selectedRefStrategy === "configured_ref" ? (
                            <FormField
                                control={form.control}
                                name="release_notes.ref"
                                render={({ field }) => (
                                    <FormItem className="w-full max-w-md">
                                        <FormLabel>{t("trackers.aggregate.releaseNotes.fields.ref")}</FormLabel>
                                        <FormControl>
                                            <Input {...field} placeholder="main" />
                                        </FormControl>
                                        <FormMessage />
                                    </FormItem>
                                )}
                            />
                        ) : null}

                        <FormField
                            control={form.control}
                            name="release_notes.extraction_mode"
                            render={({ field }) => (
                                <FormItem className="w-full max-w-md">
                                    <FormLabel>{t("trackers.aggregate.releaseNotes.fields.extractionMode")}</FormLabel>
                                    <Select value={field.value} onValueChange={field.onChange}>
                                        <FormControl>
                                            <SelectTrigger>
                                                <SelectValue />
                                            </SelectTrigger>
                                        </FormControl>
                                        <SelectContent>
                                            {CHANGELOG_EXTRACTION_MODE_OPTIONS.map((option) => (
                                                <SelectItem key={option.value} value={option.value}>{t(option.labelKey)}</SelectItem>
                                            ))}
                                        </SelectContent>
                                    </Select>
                                    <FormMessage />
                                </FormItem>
                            )}
                        />

                        <FormField
                            control={form.control}
                            name="release_notes.version_heading_template"
                            render={({ field }) => (
                                <FormItem className="w-full max-w-md">
                                    <FormLabel>{t("trackers.aggregate.releaseNotes.fields.versionHeadingTemplate")}</FormLabel>
                                    <FormControl>
                                        <Input {...field} placeholder="# {tag}" />
                                    </FormControl>
                                    <FormDescription>{t("trackers.aggregate.releaseNotes.fields.versionHeadingTemplateDescription")}</FormDescription>
                                    <FormMessage />
                                </FormItem>
                            )}
                        />

                        {selectedExtractionMode === "version_section_from_subheading" ? (
                            <FormField
                                control={form.control}
                                name="release_notes.subheading_prefix"
                                render={({ field }) => (
                                    <FormItem className="w-full max-w-md">
                                        <FormLabel>{t("trackers.aggregate.releaseNotes.fields.subheadingPrefix")}</FormLabel>
                                        <FormControl>
                                            <Input {...field} placeholder="Changelog since" />
                                        </FormControl>
                                        <FormMessage />
                                    </FormItem>
                                )}
                            />
                        ) : null}
                    </div>
                ) : null}
            </CardContent>
        </Card>
    )
}

interface TrackerDialogReleaseChannelPanelProps {
    form: UseFormReturn<TrackerFormValues>
    trackerChannelIndex: number
    releaseChannel: ReleaseChannelInput
    sourceType: TrackerChannelType
    releaseChannelIndex: number
    releaseChannels: ReleaseChannelInput[]
    ownerChannelKey: string
    expandedReleaseChannels: Record<string, boolean>
    onRemoveReleaseChannel: (trackerChannelIndex: number, releaseChannelIndex: number) => void
    onToggleReleaseChannelExpanded: (releaseChannelKey: string) => void
    onClearReleaseChannelListError: () => void
}

function TrackerDialogReleaseChannelPanel({
    form,
    trackerChannelIndex,
    releaseChannel,
    sourceType,
    releaseChannelIndex,
    releaseChannels,
    ownerChannelKey,
    expandedReleaseChannels,
    onRemoveReleaseChannel,
    onToggleReleaseChannelExpanded,
    onClearReleaseChannelListError,
}: TrackerDialogReleaseChannelPanelProps) {
    const { t } = useTranslation()

    const releaseChannelIdentity = getReleaseChannelIdentity(releaseChannel, ownerChannelKey, releaseChannelIndex)
    const releaseChannelErrors = form.formState.errors.sources?.[trackerChannelIndex]?.release_channels?.[releaseChannelIndex]
    const hasReleaseChannelError = Boolean(releaseChannelErrors)
    const isReleaseChannelExpanded = hasReleaseChannelError || expandedReleaseChannels[releaseChannelIdentity] === true
    const canFilterByReleaseType = supportsReleaseTypeFilter(sourceType)
    const legacyPrerelease = sourceType === "gitlab" && releaseChannel.type === "prerelease"
    const include = releaseChannel.include_pattern?.trim() || ""
    const exclude = releaseChannel.exclude_pattern?.trim() || ""
    const duplicate = releaseChannel.enabled !== false && releaseChannels.slice(0, releaseChannelIndex).find(other =>
        other.enabled !== false && (other.include_pattern?.trim() || "") === include && (other.exclude_pattern?.trim() || "") === exclude
        && ((!canFilterByReleaseType && sourceType !== "gitlab") || other.type === releaseChannel.type),
    )
    const availableNames = RELEASE_CHANNEL_PRESETS.filter((preset) => (
        preset.name === releaseChannel.name
        || !releaseChannels.some((channel, channelIndex) => channelIndex !== releaseChannelIndex && channel.name === preset.name)
    ))

    return (
        <div className="rounded-xl border border-border/60 bg-muted/20 p-3">
            <div className="flex flex-col gap-3 md:flex-row md:items-center md:justify-between">
                <div className="flex flex-col gap-1">
                    <Button
                        type="button"
                        variant="ghost"
                        size="sm"
                        className="-ml-2 h-auto px-2 py-1 text-left"
                        aria-expanded={isReleaseChannelExpanded}
                        onClick={() => onToggleReleaseChannelExpanded(releaseChannelIdentity)}
                    >
                        {isReleaseChannelExpanded ? <ChevronDown className="h-4 w-4" /> : <ChevronRight className="h-4 w-4" />}
                        <span className="text-sm font-semibold">{getReleaseChannelHeaderLabel(releaseChannel, t, sourceType)}</span>
                    </Button>
                </div>

                <p className="min-w-0 break-all text-sm text-muted-foreground md:flex-1">
                    {include && t("trackerConfig.include", { pattern: include })}
                    {include && exclude && " · "}
                    {exclude && t("trackerConfig.exclude", { pattern: exclude })}
                    {!include && !exclude && t("trackerConfig.noRule")}
                </p>

                <div className="flex items-center gap-2">
                    <FormField
                        control={form.control}
                        name={`sources.${trackerChannelIndex}.release_channels.${releaseChannelIndex}.enabled`}
                        render={({ field }) => (
                            <FormItem className="flex items-center gap-2 space-y-0">
                                <FormLabel className="text-sm font-normal">{t("common.enabled")}</FormLabel>
                                <FormControl>
                                    <Switch checked={field.value ?? true} onCheckedChange={field.onChange} />
                                </FormControl>
                            </FormItem>
                        )}
                    />

                    <Button
                        type="button"
                        variant="ghost"
                        size="icon"
                        aria-label={t("trackerConfig.removeChannel", { name: getChannelLabel(releaseChannel.name, t) })}
                        onClick={() => onRemoveReleaseChannel(trackerChannelIndex, releaseChannelIndex)}
                    >
                        <Trash2 className="h-4 w-4" />
                    </Button>
                </div>
            </div>
            {duplicate && (
                <p role="status" className="mt-2 text-sm text-muted-foreground">
                    {t("trackerConfig.duplicate", { channel: getChannelLabel(duplicate.name, t) })}
                </p>
            )}
            {legacyPrerelease && (
                <div className="mt-2 flex flex-wrap items-center gap-2 text-sm">
                    <span>{t("trackerConfig.gitlabLegacy")}</span>
                    <Button type="button" size="sm" variant="outline" onClick={() => {
                        form.setValue(`sources.${trackerChannelIndex}.release_channels.${releaseChannelIndex}.type`, "release", { shouldDirty: true })
                    }}>{t("trackerConfig.useRelease")}</Button>
                </div>
            )}
            {isReleaseChannelExpanded ? (
                <div className="mt-3 grid min-w-0 gap-4 border-t pt-4 md:grid-cols-2">
                    <FormField
                        control={form.control}
                        name={`sources.${trackerChannelIndex}.release_channels.${releaseChannelIndex}.name`}
                        render={({ field }) => (
                            <FormItem className={canFilterByReleaseType ? "min-w-0" : "md:col-span-2"}>
                                <FormLabel>{t("trackerConfig.preset")}</FormLabel>
                                <Select
                                    value={field.value}
                                    onValueChange={(value) => {
                                        field.onChange(value as ReleaseChannelInput["name"])
                                        onClearReleaseChannelListError()
                                    }}
                                >
                                    <FormControl>
                                        <SelectTrigger>
                                            <SelectValue />
                                        </SelectTrigger>
                                    </FormControl>
                                    <SelectContent>
                                        {availableNames.map((preset) => (
                                            <SelectItem key={preset.name} value={preset.name}>
                                                {getChannelLabel(preset.name, t)}
                                            </SelectItem>
                                        ))}
                                    </SelectContent>
                                </Select>
                                <FormMessage />
                            </FormItem>
                        )}
                    />

                    {canFilterByReleaseType ? (
                        <FormField
                            control={form.control}
                            name={`sources.${trackerChannelIndex}.release_channels.${releaseChannelIndex}.type`}
                            render={({ field }) => (
                                <FormItem className="w-full">
                                    <FormLabel>{t("trackers.aggregate.releaseChannels.fields.type")}</FormLabel>
                                    <Select
                                        value={field.value ?? undefined}
                                        onValueChange={(value) => field.onChange(value as NonNullable<ReleaseChannelInput["type"]>)}
                                    >
                                        <FormControl>
                                            <SelectTrigger>
                                                <SelectValue placeholder={t("trackers.aggregate.releaseChannels.fields.typePlaceholder")} />
                                            </SelectTrigger>
                                        </FormControl>
                                        <SelectContent>
                                            {RELEASE_TYPE_OPTIONS.map((option) => (
                                                <SelectItem key={option.value} value={option.value}>
                                                    {t(option.labelKey)}
                                                </SelectItem>
                                            ))}
                                        </SelectContent>
                                    </Select>
                                    <FormMessage />
                                </FormItem>
                            )}
                        />
                    ) : null}
                    <p className="text-sm text-muted-foreground md:col-span-2">{t("trackerConfig.ruleHint")}</p>
                    <FormField
                        control={form.control}
                        name={`sources.${trackerChannelIndex}.release_channels.${releaseChannelIndex}.include_pattern`}
                        render={({ field }) => (
                            <FormItem className="w-full">
                                <FormLabel>{t("trackers.aggregate.releaseChannels.fields.includePattern")}</FormLabel>
                                <FormControl>
                                    <Input
                                        {...field}
                                        value={field.value ?? ""}
                                        placeholder={t("trackers.aggregate.releaseChannels.fields.includePatternPlaceholder")}
                                    />
                                </FormControl>
                                <FormMessage />
                            </FormItem>
                        )}
                    />

                    <FormField
                        control={form.control}
                        name={`sources.${trackerChannelIndex}.release_channels.${releaseChannelIndex}.exclude_pattern`}
                        render={({ field }) => (
                            <FormItem className="w-full">
                                <FormLabel>{t("trackers.aggregate.releaseChannels.fields.excludePattern")}</FormLabel>
                                <FormControl>
                                    <Input
                                        {...field}
                                        value={field.value ?? ""}
                                        placeholder={t("trackers.aggregate.releaseChannels.fields.excludePatternPlaceholder")}
                                    />
                                </FormControl>
                                <FormMessage />
                            </FormItem>
                        )}
                    />
                    <RuleTemplateActions form={form} sourceIndex={trackerChannelIndex} channelIndex={releaseChannelIndex} />
                    {sourceType === "container" && <ChannelOrderPreview channel={form.watch(`sources.${trackerChannelIndex}.release_channels.${releaseChannelIndex}`)} />}
                </div>
            ) : null}
        </div>
    )
}

interface TrackerDialogFetchingSectionProps {
    form: UseFormReturn<TrackerFormValues>
}

export function TrackerDialogFetchingSection({ form }: TrackerDialogFetchingSectionProps) {
    const { t } = useTranslation()

    return (
        <Card className="h-full gap-4 border-border/70 bg-background shadow-sm">
            <CardHeader className="pb-3">
                <CardTitle>{t("trackers.aggregate.fetching.title")}</CardTitle>
            </CardHeader>
            <CardContent className="grid items-start gap-4 md:grid-cols-2">
                <FormField
                    control={form.control}
                    name="interval"
                    render={({ field }) => (
                        <FormItem className="md:col-span-2">
                            <FormLabel>{t("tracker.fields.interval")}</FormLabel>
                            <FormControl>
                                <Input type="number" min={1} value={field.value} onChange={(event) => field.onChange(Number(event.target.value) || 360)} />
                            </FormControl>
                            <div className="flex flex-wrap gap-1">
                                {[15, 60, 360, 720, 1440].map(minutes => (
                                    <Button key={minutes} type="button" size="sm" variant={field.value === minutes ? "secondary" : "ghost"}
                                        aria-pressed={field.value === minutes} onClick={() => field.onChange(minutes)}>
                                        {minutes < 60 ? t("trackerConfig.minutes", { count: minutes }) : t("trackerConfig.hours", { count: minutes / 60 })}
                                    </Button>
                                ))}
                            </div>
                            <FormMessage />
                        </FormItem>
                    )}
                />

                <FormField
                    control={form.control}
                    name="fetch_limit"
                    render={({ field }) => (
                        <FormItem className="w-full max-w-xs">
                            <FormLabel>{t("tracker.fields.fetchLimit")}</FormLabel>
                            <FormControl>
                                <Input type="number" min={1} max={100} value={field.value} onChange={(event) => field.onChange(Number(event.target.value) || 10)} />
                            </FormControl>
                            <FormMessage />
                        </FormItem>
                    )}
                />

                <FormField
                    control={form.control}
                    name="fetch_timeout"
                    render={({ field }) => (
                        <FormItem className="w-full max-w-xs">
                            <FormLabel>{t("tracker.fields.fetchTimeout")}</FormLabel>
                            <FormControl>
                                <Input type="number" min={1} max={180} value={field.value} onChange={(event) => field.onChange(Number(event.target.value) || 15)} />
                            </FormControl>
                            <FormMessage />
                        </FormItem>
                    )}
                />



            </CardContent>
        </Card>
    )
}
