import { useEffect, useState } from "react"
import { Loader2, Save } from "lucide-react"
import { useFieldArray, useForm, useWatch } from "react-hook-form"
import { useTranslation } from "react-i18next"

import { api } from "@/api/client"
import { testRules } from "@/api/rule-templates"
import type { ApiCredential, CreateTrackerRequest, ReleaseChannelInput } from "@/api/types"
import { Button } from "@/components/ui/button"
import {
    Dialog,
    DialogContent,
    DialogDescription,
    DialogFooter,
    DialogHeader,
    DialogTitle,
} from "@/components/ui/dialog"
import { Form } from "@/components/ui/form"
import { toast } from "sonner"

import {
    TrackerDialogFetchingSection,
    TrackerDialogIdentitySection,
    TrackerDialogReleaseNotesSection,
    TrackerDialogTrackerChannelsSection,
} from "./TrackerDialogSections"
import {
    buildNormalizedTrackerFormValues,
    buildTrackerFormValues,
    buildTrackerPayload,
    createDefaultSource,
    createDefaultReleaseChannel,
    createDefaultValues,
    boundExecutorLabels,
    getApiErrorDetailMessage,
    getEffectiveCustomChangelogSourceKey,
    sourceSelectionKey,
    getEffectivePrimarySourceKey,
    getReleaseChannelIdentity,
    getRequiredConfigKeys,
    getSupportedChangelogSources,
    RELEASE_CHANNEL_PRESETS,
    supportsReleaseTypeFilter,
    type TrackerFormValues,
} from "./trackerDialogHelpers"

interface TrackerDialogProps {
    open: boolean
    onOpenChange: (open: boolean) => void
    onSuccess: (trackerName: string) => void
    trackerName?: string | null
}

export function TrackerDialog({ open, onOpenChange, onSuccess, trackerName }: TrackerDialogProps) {
    const { t } = useTranslation()
    const [credentials, setCredentials] = useState<ApiCredential[]>([])
    const [loading, setLoading] = useState(false)
    const [sourceListError, setSourceListError] = useState<string | null>(null)
    const [releaseChannelListError, setReleaseChannelListError] = useState<string | null>(null)
    const [expandedReleaseChannels, setExpandedReleaseChannels] = useState<Record<string, boolean>>({})

    const form = useForm<TrackerFormValues>({
        defaultValues: createDefaultValues(),
    })

    const trackerChannelsFieldArray = useFieldArray({
        control: form.control,
        name: "sources",
    })

    const watchedTrackerChannels = useWatch({ control: form.control, name: "sources" })

    useEffect(() => {
        if (!open) return
        let cancelled = false

        const loadData = async () => {
            try {
                const [credentialsData, trackerData] = await Promise.all([
                    api.getCredentials({ limit: 1000 }),
                    trackerName ? api.getTrackerConfig(trackerName) : Promise.resolve(null),
                ])

                if (cancelled) return
                setCredentials(credentialsData.items)
                setSourceListError(null)
                setReleaseChannelListError(null)
                setExpandedReleaseChannels({})

                form.reset(trackerData ? buildTrackerFormValues(trackerData) : createDefaultValues())
            } catch (error) {
                if (cancelled) return
                console.error("Failed to load tracker dialog data", error)
                toast.error(t("common.unexpectedError"))
            }
        }

        void loadData()
        return () => { cancelled = true }
    }, [form, open, t, trackerName])

    useEffect(() => {
        const values = form.getValues()
        const primary = getEffectivePrimarySourceKey(values)
        if (values.primary_changelog_source_key !== primary) form.setValue("primary_changelog_source_key", primary)
        const custom = getEffectiveCustomChangelogSourceKey(values)
        if (values.release_notes.changelog_source_key !== custom) form.setValue("release_notes.changelog_source_key", custom)
        if (!custom && values.release_notes.source === "custom_changelog" && !getSupportedChangelogSources(values).length) {
            form.setValue("release_notes.source", "release_notes")
        }
    }, [form, watchedTrackerChannels])

    const handleAddSource = () => {
        const keys = watchedTrackerChannels.flatMap(source => [source.source_key.trim(), sourceSelectionKey(source)])
        const savedKeys = form.formState.defaultValues?.sources?.map(source => source?.source_key ?? "") ?? []
        trackerChannelsFieldArray.append(createDefaultSource(watchedTrackerChannels.length, [...keys, ...savedKeys]))

        setSourceListError(null)
    }

    const handleRemoveSource = (index: number) => {
        const currentChannels = form.getValues("sources")

        if (currentChannels.length <= 1) {
            setSourceListError(t("trackers.aggregate.validation.atLeastOneSource"))
            return
        }

        trackerChannelsFieldArray.remove(index)
    }

    const handleAddReleaseChannel = (trackerChannelIndex: number) => {
        const ownerChannelKey = sourceSelectionKey(form.getValues(`sources.${trackerChannelIndex}`))
        const currentChannels = form.getValues(`sources.${trackerChannelIndex}.release_channels`) ?? []
        const usedNames = new Set(currentChannels.map((channel) => channel.name))
        const nextPreset = RELEASE_CHANNEL_PRESETS.find((preset) => !usedNames.has(preset.name))

        if (!nextPreset) {
            return
        }

        let keyIndex = currentChannels.length
        let nextReleaseChannel = createDefaultReleaseChannel(nextPreset.name, "release", ownerChannelKey, keyIndex)
        while (currentChannels.some(channel => channel.release_channel_key === nextReleaseChannel.release_channel_key)) {
            nextReleaseChannel = createDefaultReleaseChannel(nextPreset.name, "release", ownerChannelKey, ++keyIndex)
        }
        const nextChannels = [...currentChannels, nextReleaseChannel]

        form.setValue(`sources.${trackerChannelIndex}.release_channels`, nextChannels, {
            shouldDirty: true,
        })

        const releaseChannelKey = getReleaseChannelIdentity(nextReleaseChannel, ownerChannelKey, currentChannels.length)
        setExpandedReleaseChannels((current) => ({
            ...current,
            [releaseChannelKey]: true,
        }))
        setReleaseChannelListError(null)
    }

    const handleRemoveReleaseChannel = (trackerChannelIndex: number, releaseChannelIndex: number) => {
        const currentChannels = form.getValues(`sources.${trackerChannelIndex}.release_channels`) ?? []
        const ownerChannelKey = sourceSelectionKey(form.getValues(`sources.${trackerChannelIndex}`))
        const removedChannelKey = currentChannels[releaseChannelIndex]
            ? getReleaseChannelIdentity(currentChannels[releaseChannelIndex], ownerChannelKey, releaseChannelIndex)
            : null
        const nextChannels = currentChannels.filter((_, index) => index !== releaseChannelIndex)

        form.setValue(`sources.${trackerChannelIndex}.release_channels`, nextChannels, {
            shouldDirty: true,
        })

        if (removedChannelKey) {
            setExpandedReleaseChannels((current) => {
                const nextState = { ...current }
                delete nextState[removedChannelKey]
                return nextState
            })
        }

        setReleaseChannelListError(null)
    }

    const toggleReleaseChannelExpanded = (releaseChannelKey: string) => {
        setExpandedReleaseChannels((current) => ({
            ...current,
            [releaseChannelKey]: !(current[releaseChannelKey] ?? false),
        }))
    }

    const validateSources = (values: TrackerFormValues): boolean => {
        let isValid = true
        const seenSourceKeys = new Set<string>()
        const effectivePrimaryChannelKey = getEffectivePrimarySourceKey(values)

        setSourceListError(null)

        if (values.sources.length === 0) {
            setSourceListError(t("trackers.aggregate.validation.atLeastOneSource"))
            return false
        }

        values.sources.forEach((channel, index) => {
            const normalizedChannelKey = channel.source_key.trim()

            if (!normalizedChannelKey) {
                form.setError(`sources.${index}.source_key`, {
                    type: "manual",
                    message: t("trackers.aggregate.validation.sourceKeyRequired"),
                })
                isValid = false
            } else if (seenSourceKeys.has(normalizedChannelKey)) {
                form.setError(`sources.${index}.source_key`, {
                    type: "manual",
                    message: t("trackers.aggregate.validation.sourceKeyUnique"),
                })
                isValid = false
            } else {
                seenSourceKeys.add(normalizedChannelKey)
            }

            if (channel.source_type === "github" && (channel.source_config.fetch_mode ?? values.github_fetch_mode) === "graphql_first" && !channel.credential_name) {
                form.setError(`sources.${index}.credential_name`, { message: t("trackerConfig.graphqlCredential") })
                isValid = false
            }
            if (channel.source_type === "container" && (channel.pendingTag || channel.pendingDigest)) {
                form.setError(`sources.${index}.source_config.image`, { message: t("trackerConfig.chooseFilter") })
                isValid = false
            }
            for (const configKey of getRequiredConfigKeys(channel.source_type)) {
                const value = channel.source_config[configKey]?.trim()
                if (!value) {
                    form.setError(`sources.${index}.source_config.${configKey}`, {
                        type: "manual",
                        message: t("trackers.aggregate.validation.requiredField"),
                    })
                    isValid = false
                }
            }
        })

        if (!effectivePrimaryChannelKey || !values.sources.some(channel => sourceSelectionKey(channel) === effectivePrimaryChannelKey)) {
            isValid = false
        }

        return isValid
    }

    const validateReleaseNotes = (values: TrackerFormValues): boolean => {
        if (values.release_notes.source !== "custom_changelog") {
            return true
        }

        let isValid = true
        const supportedSourceKey = getEffectiveCustomChangelogSourceKey(values)
        if (!supportedSourceKey) {
            form.setError("release_notes.source", {
                type: "manual",
                message: t("trackers.aggregate.releaseNotes.noRepositoryDescription"),
            })
            isValid = false
        }

        if (!values.release_notes.path_template.trim()) {
            form.setError("release_notes.path_template", {
                type: "manual",
                message: t("trackers.aggregate.validation.requiredField"),
            })
            isValid = false
        }

        if (values.release_notes.ref_strategy === "configured_ref" && !values.release_notes.ref.trim()) {
            form.setError("release_notes.ref", {
                type: "manual",
                message: t("trackers.aggregate.validation.requiredField"),
            })
            isValid = false
        }

        if (
            values.release_notes.extraction_mode === "version_section_from_subheading"
            && !values.release_notes.subheading_prefix.trim()
        ) {
            form.setError("release_notes.subheading_prefix", {
                type: "manual",
                message: t("trackers.aggregate.validation.requiredField"),
            })
            isValid = false
        }

        return isValid
    }

    const validateReleaseChannels = (values: TrackerFormValues): boolean => {
        let isValid = true
        let totalReleaseChannels = 0

        setReleaseChannelListError(null)

        values.sources.forEach((trackerChannel, trackerChannelIndex) => {
            const seenReleaseChannelNames = new Set<ReleaseChannelInput["name"]>()
            const channels = trackerChannel.release_channels ?? []
            totalReleaseChannels += channels.length

            channels.forEach((channel, index) => {
                if (seenReleaseChannelNames.has(channel.name)) {
                    form.setError(`sources.${trackerChannelIndex}.release_channels.${index}.name`, {
                        type: "manual",
                        message: t("trackers.aggregate.validation.releaseChannelUnique"),
                    })
                    isValid = false
                } else {
                    seenReleaseChannelNames.add(channel.name)
                }

                if (supportsReleaseTypeFilter(trackerChannel.source_type) && !channel.type) {
                    form.setError(`sources.${trackerChannelIndex}.release_channels.${index}.type`, {
                        type: "manual",
                        message: t("trackers.aggregate.validation.requiredField"),
                    })
                    isValid = false
                }

            })
        })

        if (totalReleaseChannels === 0) {
            setReleaseChannelListError(t("trackers.aggregate.validation.atLeastOneReleaseChannel"))
            return false
        }

        return isValid
    }

    const validatePatterns = async (sources: CreateTrackerRequest["sources"]) => {
        for (const [sourceIndex, source] of sources.entries()) {
            for (const [index, channel] of source.release_channels.entries()) {
                const include_pattern = channel.include_pattern ?? ""
                const exclude_pattern = channel.exclude_pattern ?? ""
                if (!include_pattern && !exclude_pattern) continue
                try {
                    await testRules({ include_pattern, exclude_pattern, samples: [] })
                } catch (error) {
                    const response = (error as { response?: { status: number; data?: { code?: string } } })?.response
                    const code = response?.data?.code
                    if (response?.status !== 422 || (code !== "invalid_include_pattern" && code !== "invalid_exclude_pattern")) throw error
                    const include = code === "invalid_include_pattern"
                    const key = getReleaseChannelIdentity(channel, sourceSelectionKey(form.getValues(`sources.${sourceIndex}`)), index)
                    setExpandedReleaseChannels(current => ({ ...current, [key]: true }))
                    form.setError(`sources.${sourceIndex}.release_channels.${index}.${include ? "include_pattern" : "exclude_pattern"}`, {
                        message: t(include ? "trackers.aggregate.validation.invalidIncludePattern" : "trackers.aggregate.validation.invalidExcludePattern"),
                    })
                    return false
                }
            }
        }
        return true
    }

    const onSubmit = async (values: TrackerFormValues) => {
        form.clearErrors()

        const effectivePrimaryChannelKey = getEffectivePrimarySourceKey(values)

        const normalizedValues = buildNormalizedTrackerFormValues(values, effectivePrimaryChannelKey)
        const sourcesAreValid = validateSources(normalizedValues)
        const releaseNotesAreValid = validateReleaseNotes(normalizedValues)
        const releaseChannelsAreValid = validateReleaseChannels(normalizedValues)

        if (!sourcesAreValid || !releaseNotesAreValid || !releaseChannelsAreValid) {
            return
        }

        const payload: CreateTrackerRequest = buildTrackerPayload(normalizedValues, effectivePrimaryChannelKey)

        setLoading(true)
        try {
            if (!await validatePatterns(payload.sources)) return
            if (trackerName) {
                await api.updateTracker(trackerName, payload)
            } else {
                await api.createTracker(payload)
            }

            toast.success(t("common.saved"))
            onSuccess(payload.name)
            onOpenChange(false)
        } catch (error: unknown) {
            console.error("Failed to save tracker", error)
            const executors = boundExecutorLabels(error)
            if (executors) {
                toast.error(t("tracker.errors.boundSources", { executors }))
                return
            }
            const detailMessage = getApiErrorDetailMessage(error)
            const normalizedDetailMessage = detailMessage?.toLowerCase() ?? ""

            if (detailMessage?.includes("名称已存在") || normalizedDetailMessage.includes("exist")) {
                form.setError("name", {
                    type: "manual",
                    message: t("tracker.errors.nameExists", { defaultValue: "Tracker name already exists." }),
                })
            }

            toast.error(detailMessage || t("common.unexpectedError"))
        } finally {
            setLoading(false)
        }
    }

    return (
        <Dialog open={open} onOpenChange={onOpenChange}>
            <DialogContent className="flex max-h-[92dvh] flex-col gap-0 overflow-hidden p-0 sm:max-w-[min(94vw,68rem)]">
                <DialogHeader className="border-b border-border/60 bg-background/95 px-6 py-5 backdrop-blur">
                    <DialogTitle className="text-xl">{trackerName ? t("trackers.aggregate.editTitle") : t("trackers.aggregate.addTitle")}</DialogTitle>
                    <DialogDescription className="max-w-3xl">{t("trackers.aggregate.description")}</DialogDescription>
                </DialogHeader>

                <Form {...form}>
                    <form onSubmit={form.handleSubmit(onSubmit)} className="flex min-h-0 flex-1 flex-col">
                        <div className="min-h-0 flex-1 space-y-5 overflow-y-auto bg-muted/20 px-3 py-5 sm:px-6">
                            <div className="grid gap-5 xl:grid-cols-[minmax(0,0.9fr)_minmax(0,1.1fr)]">
                                <TrackerDialogIdentitySection form={form} trackerName={trackerName} />
                                <TrackerDialogFetchingSection form={form} />
                            </div>
                            <TrackerDialogTrackerChannelsSection
                                form={form}
                                trackerChannelsFieldArray={trackerChannelsFieldArray}
                                watchedTrackerChannels={watchedTrackerChannels}
                                credentials={credentials}
                                expandedReleaseChannels={expandedReleaseChannels}
                                sourceListError={sourceListError}
                                releaseChannelListError={releaseChannelListError}
                                onAddSource={handleAddSource}
                                onRemoveSource={handleRemoveSource}
                                onAddReleaseChannel={handleAddReleaseChannel}
                                onRemoveReleaseChannel={handleRemoveReleaseChannel}
                                onToggleReleaseChannelExpanded={toggleReleaseChannelExpanded}
                                onClearReleaseChannelListError={() => setReleaseChannelListError(null)}
                            />
                            <TrackerDialogReleaseNotesSection
                                form={form}
                                watchedTrackerChannels={watchedTrackerChannels}
                            />
                        </div>

                        <DialogFooter className="border-t border-border/60 bg-background/95 px-6 py-4 backdrop-blur">
                            <Button type="submit" disabled={loading}>
                                {loading ? <Loader2 className="h-4 w-4 animate-spin" /> : <Save className="h-4 w-4" />}
                                {loading ? t("common.saving") : t("common.save")}
                            </Button>
                        </DialogFooter>
                    </form>
                </Form>
            </DialogContent>
        </Dialog>
    )
}
