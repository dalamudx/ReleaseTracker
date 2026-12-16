import type { useTranslation } from "react-i18next"
import type { TrackerSourceType } from "@/api/types"
import { GIT_MODE_OPTIONS, GITHUB_FETCH_MODE_OPTIONS, REPO_PREFERRED_SOURCE_TYPES } from "./trackerDialogHelpers"

export function getTrackerChannelConfigValueLabel(
    key: string,
    value: unknown,
    t: ReturnType<typeof useTranslation>["t"],
): string {
    if (key === "git_mode" || key === "fetch_mode") {
        const options = key === "git_mode" ? GIT_MODE_OPTIONS : GITHUB_FETCH_MODE_OPTIONS
        const option = options.find((entry) => entry.value === value)
        if (option) return t(option.labelKey)
    }
    return String(value)
}

export function getTrackerChannelConfigEntries(config: Record<string, unknown>, type?: TrackerSourceType, fallbackTags?: boolean) {
    const entries = Object.entries(config).filter(([key, value]) => key !== "published_at_mode" && key !== "fallback_tags" && Boolean(value))
    if (type && REPO_PREFERRED_SOURCE_TYPES.includes(type) && !config.git_mode) {
        entries.push(["git_mode", (config.fallback_tags ?? fallbackTags) ? "release_first" : "releases"])
    }
    return entries
}

type ArtifactTimeFields = {
    artifact_type?: string | null
    published_at?: string | null
    registry_pushed_at?: string | null
    registry_created_at?: string | null
    registry_modified_at?: string | null
    source_created_at?: string | null
}

export function getArtifactReleaseTimes(artifact: ArtifactTimeFields) {
    // Legacy container publication dates may be build/observation fallbacks.
    const fields = artifact.artifact_type === "container_image"
        ? [["pushed", artifact.registry_pushed_at], ["registered", artifact.registry_created_at], ["modified", artifact.registry_modified_at]] as const
        : [
            ["publication", artifact.published_at],
            ["pushed", artifact.registry_pushed_at],
            ["index", artifact.source_created_at],
        ] as const
    return fields.flatMap(([kind, value]) => value && Number.isFinite(Date.parse(value))
        ? [{ kind, value }]
        : [])
}
