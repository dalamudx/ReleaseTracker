import { memo, useCallback, useContext, useEffect, useMemo, useRef, useState, type ReactNode, type RefObject } from "react"
import { READINESS_FIELDS } from "@/lib/readiness"
import { Activity, AlertTriangle, Archive, Clock3, Copy, Database, Eye, EyeOff, Globe, KeyRound, Layers, Link2, Network, Regex, RotateCcw, RotateCw, Save, Settings2, Tag, X, Zap } from "lucide-react"
import type { LucideIcon } from "lucide-react"
import type { SettingItem } from "@/api/types"
import { useTranslation } from "react-i18next"
import { appPath } from "@/lib/base-path"
import { toast } from "sonner"

import i18nInstance from "@/i18n/config"
import { RuleTemplateManagerButton } from "@/components/trackers/RuleTemplates"
import settingsEnglish from "@/i18n/locales/system-settings.en.json"
import settingsChinese from "@/i18n/locales/system-settings.zh.json"
import securityEnglish from "@/i18n/locales/security-keys.en.json"
import securityChinese from "@/i18n/locales/security-keys.zh.json"
import { QueryErrorState } from "@/components/common/QueryErrorState"
import { BackupSettings } from "@/components/settings/BackupSettings"

// Neither section takes props, so memo keeps them out of the form's per-keystroke re-renders.
const SafeBackupSettings = memo(function SafeBackupSettings() {
    const client = useContext(QueryClientContext)
    if (!client) return null
    return <BackupSettings />
})
import { OIDCProvidersManagement } from "@/components/admin/OIDCProvidersManagement"

const MemoOIDCProvidersManagement = memo(OIDCProvidersManagement)
import { clearAuthStorage } from "@/api/client"
import { useBlocker } from "react-router"
import {
    AlertDialog, AlertDialogCancel, AlertDialogContent, AlertDialogDescription,
    AlertDialogFooter, AlertDialogHeader, AlertDialogTitle,
} from "@/components/ui/alert-dialog"
import { Button } from "@/components/ui/button"
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card"
import {
    Dialog,
    DialogContent,
    DialogDescription,
    DialogFooter,
    DialogHeader,
    DialogTitle,
} from "@/components/ui/dialog"
import { Input } from "@/components/ui/input"
import { InputGroup, InputGroupAddon, InputGroupButton, InputGroupInput } from "@/components/ui/input-group"
import { Label } from "@/components/ui/label"
import { Switch } from "@/components/ui/switch"
import {
    Select,
    SelectContent,
    SelectItem,
    SelectTrigger,
    SelectValue,
} from "@/components/ui/select"
import { Textarea } from "@/components/ui/textarea"
import { cn } from "@/lib/utils"
import { QueryClientContext } from "@tanstack/react-query"
import {
    formatPolicyList,
    INSTANCE_POLICY_DEFAULTS,
    INSTANCE_POLICY_INTEGER_BOUNDS,
    INSTANCE_POLICY_SETTING_KEYS,
    isValidPolicyInteger,
} from "@/lib/instance-policy"
import {
    useCleanupReleaseHistory,
    useCleanupSnapshotHistory,
    useMetricsTokenStatus,
    useRotateEncryptionKey,
    useRotateJwtSecret,
    useSecurityKeys,
    useSetMetricsToken,
    useSettings,
    useUpdateSetting,
} from "@/hooks/queries"

i18nInstance.addResourceBundle("en", "translation", { systemSettings: { ...settingsEnglish, securityKeys: securityEnglish } }, true)
i18nInstance.addResourceBundle("zh", "translation", { systemSettings: { ...settingsChinese, securityKeys: securityChinese } }, true)

export const SYSTEM_TIMEZONE_SETTING_KEY = "system.timezone"
export const SYSTEM_LOG_LEVEL_SETTING_KEY = "system.log_level"
export const SYSTEM_BASE_URL_SETTING_KEY = "system.base_url"
export const SYSTEM_RELEASE_HISTORY_RETENTION_COUNT_SETTING_KEY = "system.release_history_retention_count"
export const SYSTEM_EXECUTOR_SNAPSHOT_RETENTION_COUNT_SETTING_KEY = "system.executor_snapshot_retention_count"
export const SYSTEM_SOURCE_REDIRECTS_ENABLED_SETTING_KEY = "system.oci_registry_redirects_enabled"
const FAKE_IP_SETTING = "system.webhook_fake_ip_cidrs"
export const SYSTEM_BACKUP_RETENTION_SETTING_KEY = "system.backup_retention"
export const SYSTEM_BACKUP_INTERVAL_HOURS_SETTING_KEY = "system.backup_interval_hours"

const DEFAULT_BACKUP_RETENTION = "7"
const DEFAULT_BACKUP_INTERVAL_HOURS = "0"
const MIN_BACKUP_RETENTION = 1
const MAX_BACKUP_RETENTION = 100
const MIN_BACKUP_INTERVAL_HOURS = 0
const MAX_BACKUP_INTERVAL_HOURS = 8760

const DEFAULT_LOG_LEVEL = "INFO"
const LOG_LEVEL_OPTIONS = ["DEBUG", "INFO", "WARNING", "ERROR"]
const DEFAULT_RELEASE_HISTORY_COUNT = 20
const MIN_RELEASE_HISTORY_COUNT = 1
const MAX_RELEASE_HISTORY_COUNT = 1000
const DEFAULT_EXECUTOR_SNAPSHOT_HISTORY_COUNT = 10
const MIN_EXECUTOR_SNAPSHOT_HISTORY_COUNT = 1
const MAX_EXECUTOR_SNAPSHOT_HISTORY_COUNT = 1000

const RETRY_COUNT_SETTING = "system.fetch_retry_count"
const LIST_SETTINGS = [FAKE_IP_SETTING, INSTANCE_POLICY_SETTING_KEYS.corsOrigins, INSTANCE_POLICY_SETTING_KEYS.forwardedAllowIps]

function validInteger(value: string, min: number, max: number) {
    return /^(0|[1-9]\d*)$/.test(value) && Number(value) >= min && Number(value) <= max
}

function savedSettings(settings: SettingItem[]): Record<string, string> {
    const values = Object.fromEntries(settings.map(({ key, value }) => [key, String(value ?? "").trim()]))
    const logLevel = values[SYSTEM_LOG_LEVEL_SETTING_KEY]?.toUpperCase()
    for (const [key, min, max, fallback] of [
        [SYSTEM_RELEASE_HISTORY_RETENTION_COUNT_SETTING_KEY, MIN_RELEASE_HISTORY_COUNT, MAX_RELEASE_HISTORY_COUNT, DEFAULT_RELEASE_HISTORY_COUNT],
        [SYSTEM_EXECUTOR_SNAPSHOT_RETENTION_COUNT_SETTING_KEY, MIN_EXECUTOR_SNAPSHOT_HISTORY_COUNT, MAX_EXECUTOR_SNAPSHOT_HISTORY_COUNT, DEFAULT_EXECUTOR_SNAPSHOT_HISTORY_COUNT],
        [SYSTEM_BACKUP_RETENTION_SETTING_KEY, MIN_BACKUP_RETENTION, MAX_BACKUP_RETENTION, DEFAULT_BACKUP_RETENTION],
        [SYSTEM_BACKUP_INTERVAL_HOURS_SETTING_KEY, MIN_BACKUP_INTERVAL_HOURS, MAX_BACKUP_INTERVAL_HOURS, DEFAULT_BACKUP_INTERVAL_HOURS],
    ] as const) {
        if (!validInteger(values[key], min, max)) values[key] = String(fallback)
    }
    return {
        ...INSTANCE_POLICY_DEFAULTS,
        ...Object.fromEntries(READINESS_FIELDS.map(field => [`system.${field.key}`, String(field.defaultValue)])),
        [RETRY_COUNT_SETTING]: "3",
        [FAKE_IP_SETTING]: "",
        [SYSTEM_BASE_URL_SETTING_KEY]: "",
        [SYSTEM_SOURCE_REDIRECTS_ENABLED_SETTING_KEY]: "false",
        ...values,
        [SYSTEM_TIMEZONE_SETTING_KEY]: values[SYSTEM_TIMEZONE_SETTING_KEY] || getBrowserTimezone(),
        [SYSTEM_LOG_LEVEL_SETTING_KEY]: LOG_LEVEL_OPTIONS.includes(logLevel) ? logLevel : DEFAULT_LOG_LEVEL,
    }
}

function normalizeBaseUrl(value: string): string | null {
    const raw = value.trim()
    if (!raw) return ""
    // Check the original path before URL removes dot segments or converts backslashes.
    const match = /^https:\/\/([^/@?#\\\s]+)(\/[^?#\\\s]*)?$/i.exec(raw)
    if (!match || match[1].includes("%") || /\p{Cc}/u.test(raw)) return null
    const path = (match[2] ?? "").replace(/\/+$/, "")
    if (path.includes("//") || /\/\.{1,2}(?:\/|$)/.test(path)) return null
    if (/%(?:2e|2f|5c)|%(?![\da-f]{2})/i.test(path)) return null
    try {
        return new URL(raw).origin + path
    } catch {
        return null
    }
}

function normalizeSetting(key: string, value: string) {
    if (LIST_SETTINGS.includes(key)) return formatPolicyList(value)
    if (key === SYSTEM_BASE_URL_SETTING_KEY) return normalizeBaseUrl(value)
    return value.trim()
}

const FALLBACK_TIMEZONES = [
    "UTC",
    "Asia/Shanghai",
    "Asia/Hong_Kong",
    "Asia/Taipei",
    "Asia/Tokyo",
    "Asia/Seoul",
    "Asia/Singapore",
    "Asia/Kolkata",
    "Europe/London",
    "Europe/Berlin",
    "Europe/Paris",
    "America/New_York",
    "America/Chicago",
    "America/Denver",
    "America/Los_Angeles",
    "Australia/Sydney",
]

function getBrowserTimezone() {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC"
}

function getSupportedTimezones() {
    const intlWithSupportedValues = Intl as typeof Intl & {
        supportedValuesOf?: (key: "timeZone") => string[]
    }

    return intlWithSupportedValues.supportedValuesOf?.("timeZone") ?? FALLBACK_TIMEZONES
}

const settingRowClass = "grid grid-cols-1 items-start gap-4 py-5 @2xl:grid-cols-[minmax(0,1fr)_22rem] @5xl:grid-cols-[minmax(0,1fr)_28rem]"

function BaseUrlSettingItem({
    baseUrl,
    invalid,
    onBaseUrlChange,
}: {
    baseUrl: string
    invalid: boolean
    onBaseUrlChange: (value: string) => void
}) {
    const { t } = useTranslation()

    return (
        <div className={settingRowClass}>
            <div className="flex min-w-0 gap-3">
                <div className="mt-0.5 flex h-9 w-9 shrink-0 items-center justify-center rounded-lg bg-primary/10 text-primary">
                    <Link2 className="h-4 w-4" />
                </div>
                <div className="min-w-0 space-y-1">
                    <h3 className="text-sm font-semibold text-foreground">
                        {t("systemSettings.global.baseUrl.title")}
                    </h3>
                    <p className="text-sm leading-relaxed text-muted-foreground">
                        {t("systemSettings.global.baseUrl.description")}
                    </p>
                </div>
            </div>
            <div className="min-w-0 space-y-2">
                <Label className="text-sm font-medium" htmlFor="system-base-url">
                    {t("systemSettings.global.baseUrl.label")}
                </Label>
                <Input
                    id="system-base-url"
                    aria-invalid={invalid}
                    aria-describedby={invalid ? "system-base-url-error" : undefined}
                    value={baseUrl}
                    onChange={(event) => onBaseUrlChange(event.target.value)}
                    placeholder={t("systemSettings.global.baseUrl.placeholder")}
                    className="min-w-0"
                />
                {invalid && (
                    <p id="system-base-url-error" role="alert" className="text-xs text-destructive">
                        {t("systemSettings.global.baseUrl.invalid")}
                    </p>
                )}
            </div>
        </div>
    )
}

function LogLevelSettingItem({
    logLevel,
    onLogLevelChange,
}: {
    logLevel: string
    onLogLevelChange: (value: string) => void
}) {
    const { t } = useTranslation()

    return (
        <div className={settingRowClass}>
            <div className="flex min-w-0 gap-3">
                <div className="mt-0.5 flex h-9 w-9 shrink-0 items-center justify-center rounded-lg bg-primary/10 text-primary">
                    <Settings2 className="h-4 w-4" />
                </div>
                <div className="min-w-0 space-y-1">
                    <h3 className="text-sm font-semibold text-foreground">
                        {t("systemSettings.global.logLevel.title")}
                    </h3>
                    <p className="text-sm leading-relaxed text-muted-foreground">
                        {t("systemSettings.global.logLevel.description")}
                    </p>
                </div>
            </div>
            <div className="min-w-0 space-y-2">
                <Label className="text-sm font-medium" htmlFor="system-log-level">
                    {t("systemSettings.global.logLevel.label")}
                </Label>
                <Select value={logLevel} onValueChange={onLogLevelChange}>
                    <SelectTrigger id="system-log-level" className="min-w-0">
                        <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                        {LOG_LEVEL_OPTIONS.map((option) => (
                            <SelectItem key={option} value={option}>
                                {option}
                            </SelectItem>
                        ))}
                    </SelectContent>
                </Select>
            </div>
        </div>
    )
}

function ReleaseHistoryCountSettingItem({
    countDraft,
    cleanupPending,
    onCountDraftChange,
    onCleanup,
}: {
    countDraft: string
    cleanupPending: boolean
    onCountDraftChange: (value: string) => void
    onCleanup: () => void
}) {
    const { t } = useTranslation()

    return (
        <div className={settingRowClass}>
            <div className="flex min-w-0 gap-3">
                <div className="mt-0.5 flex h-9 w-9 shrink-0 items-center justify-center rounded-lg bg-primary/10 text-primary">
                    <Tag className="h-4 w-4" />
                </div>
                <div className="min-w-0 space-y-1">
                    <h3 className="text-sm font-semibold text-foreground">
                        {t("systemSettings.global.releaseHistoryCount.title")}
                    </h3>
                    <p className="text-sm leading-relaxed text-muted-foreground">
                        {t("systemSettings.global.releaseHistoryCount.description")}
                    </p>
                </div>
            </div>
            <div className="min-w-0 space-y-2">
                <Label className="text-sm font-medium" htmlFor="release-history-count">
                    {t("systemSettings.global.releaseHistoryCount.label")}
                </Label>
                <div className="flex min-w-0 flex-col gap-2 sm:flex-row">
                    <Input
                        id="release-history-count"
                        type="number"
                        min={MIN_RELEASE_HISTORY_COUNT}
                        max={MAX_RELEASE_HISTORY_COUNT}
                        value={countDraft}
                        onChange={(event) => onCountDraftChange(event.target.value)}
                        className="min-w-0"
                    />
                    <Button
                        type="button"
                        variant="outline"
                        disabled={cleanupPending}
                        onClick={onCleanup}
                    >
                        {cleanupPending
                            ? t("systemSettings.global.cleanup.cleaning")
                            : t("systemSettings.global.cleanup.cleanNow")}
                    </Button>
                </div>
            </div>
        </div>
    )
}

function SnapshotHistoryCountSettingItem({
    countDraft,
    cleanupPending,
    onCountDraftChange,
    onCleanup,
}: {
    countDraft: string
    cleanupPending: boolean
    onCountDraftChange: (value: string) => void
    onCleanup: () => void
}) {
    const { t } = useTranslation()

    return (
        <div className={settingRowClass}>
            <div className="flex min-w-0 gap-3">
                <div className="mt-0.5 flex h-9 w-9 shrink-0 items-center justify-center rounded-lg bg-primary/10 text-primary">
                    <Layers className="h-4 w-4" />
                </div>
                <div className="min-w-0 space-y-1">
                    <h3 className="text-sm font-semibold text-foreground">
                        {t("systemSettings.global.snapshotHistoryCount.title")}
                    </h3>
                    <p className="text-sm leading-relaxed text-muted-foreground">
                        {t("systemSettings.global.snapshotHistoryCount.description")}
                    </p>
                </div>
            </div>
            <div className="min-w-0 space-y-2">
                <Label className="text-sm font-medium" htmlFor="snapshot-history-count">
                    {t("systemSettings.global.snapshotHistoryCount.label")}
                </Label>
                <div className="flex min-w-0 flex-col gap-2 sm:flex-row">
                    <Input
                        id="snapshot-history-count"
                        type="number"
                        min={MIN_EXECUTOR_SNAPSHOT_HISTORY_COUNT}
                        max={MAX_EXECUTOR_SNAPSHOT_HISTORY_COUNT}
                        value={countDraft}
                        onChange={(event) => onCountDraftChange(event.target.value)}
                        className="min-w-0"
                    />
                    <Button
                        type="button"
                        variant="outline"
                        disabled={cleanupPending}
                        onClick={onCleanup}
                    >
                        {cleanupPending
                            ? t("systemSettings.global.cleanup.cleaning")
                            : t("systemSettings.global.cleanup.cleanNow")}
                    </Button>
                </div>
            </div>
        </div>
    )
}

function BackupRetentionSettingItem({
    retentionDraft,
    onRetentionDraftChange,
    isValid,
}: {
    retentionDraft: string
    onRetentionDraftChange: (value: string) => void
    isValid: boolean
}) {
    const { t } = useTranslation()

    return (
        <div className={settingRowClass}>
            <div className="flex min-w-0 gap-3">
                <div className="mt-0.5 flex h-9 w-9 shrink-0 items-center justify-center rounded-lg bg-primary/10 text-primary">
                    <Archive className="h-4 w-4" />
                </div>
                <div className="min-w-0 space-y-1">
                    <h3 className="text-sm font-semibold text-foreground">
                        {t("systemSettings.global.backupRetention.title")}
                    </h3>
                    <p className="text-sm leading-relaxed text-muted-foreground">
                        {t("systemSettings.global.backupRetention.description")}
                    </p>
                </div>
            </div>
            <div className="min-w-0 space-y-2">
                <Label className="text-sm font-medium" htmlFor="system-backup-retention">
                    {t("systemSettings.global.backupRetention.label")}
                </Label>
                <Input
                    id="system-backup-retention"
                    type="number"
                    min={MIN_BACKUP_RETENTION}
                    max={MAX_BACKUP_RETENTION}
                    value={retentionDraft}
                    onChange={(event) => onRetentionDraftChange(event.target.value)}
                    className="min-w-0"
                />
                {!isValid && (
                    <p role="alert" className="text-xs text-destructive">
                        {t("systemSettings.global.backupRetention.invalid")}
                    </p>
                )}
            </div>
        </div>
    )
}

function BackupIntervalSettingItem({
    intervalDraft,
    onIntervalDraftChange,
    isValid,
}: {
    intervalDraft: string
    onIntervalDraftChange: (value: string) => void
    isValid: boolean
}) {
    const { t } = useTranslation()

    return (
        <div className={settingRowClass}>
            <div className="flex min-w-0 gap-3">
                <div className="mt-0.5 flex h-9 w-9 shrink-0 items-center justify-center rounded-lg bg-primary/10 text-primary">
                    <Clock3 className="h-4 w-4" />
                </div>
                <div className="min-w-0 space-y-1">
                    <h3 className="text-sm font-semibold text-foreground">
                        {t("systemSettings.global.backupInterval.title")}
                    </h3>
                    <p className="text-sm leading-relaxed text-muted-foreground">
                        {t("systemSettings.global.backupInterval.description")}
                    </p>
                </div>
            </div>
            <div className="min-w-0 space-y-2">
                <Label className="text-sm font-medium" htmlFor="system-backup-interval">
                    {t("systemSettings.global.backupInterval.label")}
                </Label>
                <Input
                    id="system-backup-interval"
                    type="number"
                    min={MIN_BACKUP_INTERVAL_HOURS}
                    max={MAX_BACKUP_INTERVAL_HOURS}
                    value={intervalDraft}
                    onChange={(event) => onIntervalDraftChange(event.target.value)}
                    className="min-w-0"
                />
                {!isValid && (
                    <p role="alert" className="text-xs text-destructive">
                        {t("systemSettings.global.backupInterval.invalid")}
                    </p>
                )}
            </div>
        </div>
    )
}


function FetchRetryCountSettingItem({
    retryCount,
    validRetryCount,
    onRetryCountChange,
}: {
    retryCount: string
    validRetryCount: boolean
    onRetryCountChange: (value: string) => void
}) {
    const { t } = useTranslation()

    return (
        <div className={settingRowClass}>
            <div className="flex min-w-0 gap-3">
                <div className="mt-0.5 flex h-9 w-9 shrink-0 items-center justify-center rounded-lg bg-primary/10 text-primary">
                    <RotateCcw className="h-4 w-4" />
                </div>
                <div className="min-w-0 space-y-1">
                    <h3 className="text-sm font-semibold text-foreground">
                        {t("tasks.retrySetting")}
                    </h3>
                    <p className="text-sm leading-relaxed text-muted-foreground">
                        {t("tasks.retryHelp")}
                    </p>
                </div>
            </div>
            <div className="min-w-0 space-y-2">
                <Label className="text-sm font-medium" htmlFor="fetch-retry-count">
                    {t("tasks.retrySetting")}
                </Label>
                <Input
                    id="fetch-retry-count"
                    type="number"
                    min={0}
                    max={10}
                    step={1}
                    value={retryCount}
                    onChange={(event) => onRetryCountChange(event.target.value)}
                    aria-invalid={!validRetryCount}
                    className="min-w-0"
                />
            </div>
        </div>
    )
}

function ReadinessDefaultsSettingItem({
    readinessValue,
    validReadiness,
    onReadinessChange,
}: {
    readinessValue: (field: (typeof READINESS_FIELDS)[number]) => string
    validReadiness: boolean
    onReadinessChange: (key: string, value: string) => void
}) {
    const { t } = useTranslation()

    return (
        <div className={settingRowClass}>
            <div className="flex min-w-0 gap-3">
                <div className="mt-0.5 flex h-9 w-9 shrink-0 items-center justify-center rounded-lg bg-primary/10 text-primary">
                    <Activity className="h-4 w-4" />
                </div>
                <div className="min-w-0 space-y-1">
                    <h3 className="text-sm font-semibold text-foreground">
                        {t("readiness.defaultsTitle")}
                    </h3>
                    <p className="text-sm leading-relaxed text-muted-foreground">
                        {t("readiness.useDefaultsHelp")}
                    </p>
                </div>
            </div>
            <div className="min-w-0 space-y-3">
                <div className="grid gap-2.5 sm:grid-cols-2">
                    {READINESS_FIELDS.map((field) => (
                        <div key={field.key} className="space-y-1.5 rounded-lg border border-border/50 bg-muted/20 p-2.5">
                            <Label htmlFor={field.key} className="text-xs font-medium text-foreground">
                                {t(`readiness.${field.key}`)}
                            </Label>
                            <Input
                                id={field.key}
                                type="number"
                                min={field.min}
                                max={field.max}
                                step={1}
                                value={readinessValue(field)}
                                onChange={(event) => onReadinessChange(field.key, event.target.value)}
                                className="h-8 text-xs font-mono"
                            />
                        </div>
                    ))}
                </div>
                {!validReadiness ? (
                    <p role="alert" className="text-xs font-medium text-destructive">
                        {t("readiness.invalid")}
                    </p>
                ) : null}
            </div>
        </div>
    )
}

function TimezoneSettingItem({
    timezone,
    timezoneOptions,
    onTimezoneChange,
}: {
    timezone: string
    timezoneOptions: string[]
    onTimezoneChange: (value: string) => void
}) {
    const { t } = useTranslation()

    return (
        <div className={settingRowClass}>
            <div className="flex min-w-0 gap-3">
                <div className="mt-0.5 flex h-9 w-9 shrink-0 items-center justify-center rounded-lg bg-primary/10 text-primary">
                    <Clock3 className="h-4 w-4" />
                </div>
                <div className="min-w-0 space-y-1">
                    <h3 className="text-sm font-semibold text-foreground">
                        {t("systemSettings.global.timezone.title")}
                    </h3>
                    <p className="text-sm leading-relaxed text-muted-foreground">
                        {t("systemSettings.global.timezone.description")}
                    </p>
                </div>
            </div>
            <div className="min-w-0 space-y-2">
                <Label className="text-sm font-medium" htmlFor="system-timezone">
                    {t("systemSettings.global.timezone.label")}
                </Label>
                <Select value={timezone} onValueChange={onTimezoneChange}>
                    <SelectTrigger id="system-timezone" className="min-w-0">
                        <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                        {timezoneOptions.map((option) => (
                            <SelectItem key={option} value={option}>
                                {option}
                            </SelectItem>
                        ))}
                    </SelectContent>
                </Select>
            </div>
        </div>
    )
}

function SecurityKeyRow({
    title,
    description,
    fingerprint,
    details,
    rotateLabel,
    disabled,
    onRotate,
}: {
    title: string
    description: string
    fingerprint?: string
    details: Array<{ label: string; value: number | string }>
    rotateLabel: string
    disabled?: boolean
    onRotate: () => void
}) {
    return (
        <div className="space-y-4 py-5">
            <div className="grid gap-4 @xl:grid-cols-[minmax(0,1fr)_auto] @xl:items-start">
                <div className="flex min-w-0 gap-3">
                    <div className="mt-0.5 flex h-9 w-9 shrink-0 items-center justify-center rounded-lg bg-primary/10 text-primary">
                        <KeyRound className="h-4 w-4" />
                    </div>
                    <div className="min-w-0 space-y-2">
                        <div className="space-y-1">
                            <h3 className="text-sm font-semibold text-foreground">{title}</h3>
                            <p className="text-sm leading-relaxed text-muted-foreground">{description}</p>
                        </div>
                        <div className="inline-flex max-w-full rounded bg-muted px-2 py-1 font-mono text-xs text-muted-foreground">
                            <span className="truncate">{fingerprint ?? "—"}</span>
                        </div>
                    </div>
                </div>
                <Button type="button" variant="outline" disabled={disabled} onClick={onRotate}>
                    <RotateCw className="h-4 w-4" />
                    {rotateLabel}
                </Button>
            </div>
            {details.length > 0 ? (
                <div className="grid gap-3 @xl:grid-cols-2 @xl:pl-12 @4xl:grid-cols-4">
                    {details.map((detail) => (
                        <div key={detail.label} className="wrap-anywhere rounded-lg border border-border/60 bg-muted/30 px-3 py-2">
                            <div className="text-xs text-muted-foreground">{detail.label}</div>
                            <div className="mt-1 text-sm font-medium text-foreground">{detail.value}</div>
                        </div>
                    ))}
                </div>
            ) : null}
        </div>
    )
}

function RotateSecurityKeyDialog({
    open,
    title,
    description,
    warning,
    manualLabel,
    isPending,
    onOpenChange,
    onSubmit,
}: {
    open: boolean
    title: string
    description: string
    warning: string
    manualLabel: string
    isPending: boolean
    onOpenChange: (open: boolean) => void
    onSubmit: (payload: { generate: boolean; value?: string | null }) => Promise<void>
}) {
    const { t } = useTranslation()
    const [mode, setMode] = useState<"generate" | "manual">("generate")
    const [manualValue, setManualValue] = useState("")

    const handleSubmit = async () => {
        await onSubmit({
            generate: mode === "generate",
            value: mode === "manual" ? manualValue : null,
        })
        setManualValue("")
        setMode("generate")
    }

    return (
        <Dialog open={open} onOpenChange={onOpenChange}>
            <DialogContent>
                <DialogHeader>
                    <DialogTitle>{title}</DialogTitle>
                    <DialogDescription>{description}</DialogDescription>
                </DialogHeader>
                <div className="space-y-4">
                    <div className="rounded-md border border-destructive/40 bg-destructive/10 p-3 text-sm text-destructive">
                        {warning}
                    </div>
                    <div className="grid gap-2 sm:grid-cols-2">
                        <Button
                            type="button"
                            variant={mode === "generate" ? "default" : "outline"}
                            onClick={() => setMode("generate")}
                        >
                            {t("systemSettings.securityKeys.generate")}
                        </Button>
                        <Button
                            type="button"
                            variant={mode === "manual" ? "default" : "outline"}
                            onClick={() => setMode("manual")}
                        >
                            {t("systemSettings.securityKeys.manual")}
                        </Button>
                    </div>
                    {mode === "manual" ? (
                        <div className="space-y-2">
                            <Label className="text-sm font-medium" htmlFor="security-key-manual-value">
                                {manualLabel}
                            </Label>
                            <Textarea
                                id="security-key-manual-value"
                                value={manualValue}
                                onChange={(event) => setManualValue(event.target.value)}
                                className="min-h-24 font-mono text-xs"
                            />
                        </div>
                    ) : null}
                </div>
                <DialogFooter showCloseButton>
                    <Button
                        type="button"
                        variant="destructive"
                        disabled={isPending || (mode === "manual" && !manualValue.trim())}
                        onClick={handleSubmit}
                    >
                        {isPending ? t("common.saving") : t("systemSettings.securityKeys.confirmRotate")}
                    </Button>
                </DialogFooter>
            </DialogContent>
        </Dialog>
    )
}

function PolicySettingRow({
    icon: Icon,
    title,
    description,
    children,
}: {
    icon: LucideIcon
    title: string
    description: string
    children: ReactNode
}) {
    return (
        <div className={settingRowClass}>
            <div className="flex min-w-0 gap-3">
                <div className="mt-0.5 flex h-9 w-9 shrink-0 items-center justify-center rounded-lg bg-primary/10 text-primary">
                    <Icon className="h-4 w-4" />
                </div>
                <div className="min-w-0 space-y-1">
                    <h3 className="text-sm font-semibold text-foreground">{title}</h3>
                    <p className="text-sm leading-relaxed text-muted-foreground">{description}</p>
                </div>
            </div>
            <div className="min-w-0 space-y-2">{children}</div>
        </div>
    )
}

function PolicyIntegerSettingItem({
    settingKey,
    copyPath,
    id,
    icon,
    value,
    onChange,
}: {
    settingKey: string
    copyPath: string
    id: string
    icon: LucideIcon
    value: string
    onChange: (value: string) => void
}) {
    const { t } = useTranslation()
    const [min, max] = INSTANCE_POLICY_INTEGER_BOUNDS[settingKey] ?? [0, 0]
    const invalid = !isValidPolicyInteger(settingKey, value)
    const invalidMessage = settingKey === INSTANCE_POLICY_SETTING_KEYS.runtimeHealthIntervalSeconds
        ? t(`systemSettings.global.${copyPath}.invalid`)
        : t("systemSettings.global.policies.rangeInvalid", { min, max })

    return (
        <PolicySettingRow icon={icon} title={t(`systemSettings.global.${copyPath}.title`)} description={t(`systemSettings.global.${copyPath}.description`)}>
            <Label className="text-sm font-medium" htmlFor={id}>
                {t(`systemSettings.global.${copyPath}.label`)}
            </Label>
            <Input
                id={id}
                type="number"
                min={min}
                max={max}
                step={1}
                value={value}
                aria-invalid={invalid}
                onChange={(event) => onChange(event.target.value)}
                className="min-w-0"
            />
            {invalid ? (
                <p role="alert" className="text-xs text-destructive">
                    {invalidMessage}
                </p>
            ) : null}
        </PolicySettingRow>
    )
}

function PolicyListSettingItem({
    copyPath,
    id,
    icon,
    value,
    invalid,
    onChange,
}: {
    copyPath: string
    id: string
    icon: LucideIcon
    value: string
    invalid: boolean
    onChange: (value: string) => void
}) {
    const { t } = useTranslation()
    const [entry, setEntry] = useState("")
    const inputRef = useRef<HTMLInputElement>(null)
    const items = formatPolicyList(value).split("\n").filter(Boolean)
    function add(text: string) {
        const additions = formatPolicyList(text).split("\n").filter(Boolean)
        if (!additions.length) return
        onChange([...new Set([...items, ...additions])].join("\n"))
        setEntry("")
        inputRef.current?.focus()
    }
    return (
        <PolicySettingRow icon={icon} title={t(`systemSettings.global.${copyPath}.title`)} description={t(`systemSettings.global.${copyPath}.description`)}>
            <Label className="text-sm font-medium" htmlFor={id}>
                {t(`systemSettings.global.${copyPath}.label`)}
            </Label>
            <div className="flex items-center gap-2">
                <Input id={id} ref={inputRef} value={entry} autoComplete="off" spellCheck={false}
                    placeholder={t(`systemSettings.global.${copyPath}.placeholder`)}
                    aria-invalid={invalid} aria-describedby={invalid ? `${id}-error` : undefined}
                    className="min-w-0 flex-1 font-mono text-xs" onChange={event => setEntry(event.target.value)}
                    onKeyDown={event => {
                        if (event.key === "Enter" && !event.nativeEvent.isComposing) {
                            event.preventDefault()
                            add(entry)
                        }
                    }}
                    onPaste={event => {
                        const text = event.clipboardData.getData("text")
                        if (!entry && text.includes("\n")) {
                            event.preventDefault()
                            add(text)
                        }
                    }} />
                <Button type="button" variant="outline" size="sm" disabled={!entry.trim()} onClick={() => add(entry)}>
                    {t("common.add")}
                </Button>
            </div>
            {items.length > 0 && (
                <ul className="flex min-w-0 flex-wrap gap-1.5">
                    {items.map(item => (
                        <li key={item} className="inline-flex max-w-full items-center gap-1 rounded-md border bg-muted/40 pl-2">
                            <span className="min-w-0 break-all font-mono text-xs">{item}</span>
                            <Button type="button" variant="ghost" size="icon-xs" aria-label={`${t("common.delete")} ${item}`}
                                onClick={() => { onChange(items.filter(value => value !== item).join("\n")); inputRef.current?.focus() }}>
                                <X aria-hidden="true" />
                            </Button>
                        </li>
                    ))}
                </ul>
            )}
            {invalid ? (
                <p id={`${id}-error`} role="alert" className="text-xs text-destructive">
                    {t(`systemSettings.global.${copyPath}.invalid`)}
                </p>
            ) : null}
        </PolicySettingRow>
    )
}

function PolicySwitchSettingItem({
    copyPath, id, icon, checked, onChange, hint,
}: {
    copyPath: string
    id: string
    icon: LucideIcon
    checked: boolean
    onChange: (checked: boolean) => void
    hint?: string
}) {
    const { t } = useTranslation()
    return (
        <PolicySettingRow icon={icon} title={t(`systemSettings.global.${copyPath}.title`)} description={t(`systemSettings.global.${copyPath}.description`)}>
            <div className="flex min-w-0 items-center justify-between gap-3 rounded-lg border border-border/60 bg-muted/20 px-3 py-2.5">
                <Label className="min-w-0 cursor-pointer text-sm font-medium" htmlFor={id}>{t(`systemSettings.global.${copyPath}.label`)}</Label>
                <Switch id={id} checked={checked} onCheckedChange={onChange} aria-describedby={hint ? `${id}-hint` : undefined} />
            </div>
            {hint && <p id={`${id}-hint`} className="text-xs leading-relaxed text-muted-foreground">{hint}</p>}
        </PolicySettingRow>
    )
}

function MetricsTokenSettingItem({
    draft,
    error,
    isPending,
    onDraftChange,
    revoke,
    onRevokeChange,
}: {
    draft: string
    error: string | null
    isPending: boolean
    onDraftChange: (value: string) => void
    revoke: boolean
    onRevokeChange: (value: boolean) => void
}) {
    const { t } = useTranslation()
    const { data, dataUpdatedAt = 0, isError, refetch } = useMetricsTokenStatus()
    const [revealed, setRevealed] = useState<number | "draft" | null>(null)
    const token = draft || data?.token
    const version = draft ? "draft" : dataUpdatedAt
    const visible = revealed === version && !isPending
    const prefix = "systemSettings.global.inbound.metricsToken"
    const toggleLabel = t(`${prefix}.${visible ? "hide" : "show"}`)
    const savedStatus = data?.configured ? "configured" : "notConfigured"
    const draftStatus = data?.configured ? "replacing" : "pending"
    const status = revoke ? "revoking" : draft ? draftStatus : savedStatus

    function generate() {
        const bytes = crypto.getRandomValues(new Uint8Array(12))
        setRevealed(null)
        onDraftChange(btoa(String.fromCharCode(...bytes)).replace(/\+/g, "-").replace(/\//g, "_"))
    }

    async function copyToken() {
        if (!token) return
        try {
            await navigator.clipboard.writeText(token)
            toast.success(t("common.copied"))
        } catch {
            toast.error(t(`${prefix}.copyFailed`))
        }
    }

    return (
        <PolicySettingRow
            icon={KeyRound}
            title={t(`${prefix}.title`)}
            description={t(`${prefix}.description`)}
        >
            <div className="flex flex-wrap items-center justify-between gap-2">
                <span role="status" className={cn("text-xs", revoke ? "text-destructive" : draft ? "text-warning" : "text-muted-foreground")}>
                    {data ? t(`${prefix}.${status}`) : isError ? t(`${prefix}.loadFailed`) : t("common.loading")}
                </span>
                {!data && isError && <Button type="button" variant="outline" size="sm" onClick={() => refetch()}>{t("common.retry")}</Button>}
                {data && <div className="ml-auto flex flex-wrap items-center gap-1">
                    {!revoke && <Button type="button" variant="outline" size="sm" onClick={generate}>
                        {t(`${prefix}.${token ? "regenerate" : "generate"}`)}
                    </Button>}
                    {draft ? <Button type="button" variant="ghost" size="sm" onClick={() => { setRevealed(null); onDraftChange("") }}>
                        {t("common.cancel")}
                    </Button> : data.configured && <Button type="button" variant={revoke ? "outline" : "ghost"} size="sm"
                        className={revoke ? undefined : "text-destructive hover:text-destructive"}
                        onClick={() => { setRevealed(null); onRevokeChange(!revoke) }}>
                        {t(`${prefix}.${revoke ? "undoRevoke" : "revoke"}`)}
                    </Button>}
                </div>}
            </div>
            {token && !revoke && (
                <InputGroup onKeyDown={event => { if (event.key === "Escape") setRevealed(null) }}>
                    <InputGroupInput id="system-metrics-token" aria-label={t(`${prefix}.label`)} readOnly
                        type={visible ? "text" : "password"} value={visible ? token : ""} placeholder="••••••••••••"
                        autoComplete="off" spellCheck={false} className="font-mono text-sm"
                        onFocus={event => event.currentTarget.select()} />
                    <InputGroupAddon align="inline-end" className="gap-0 pr-1 has-[>button]:mr-0">
                        <InputGroupButton size="icon-sm" aria-label={toggleLabel} title={toggleLabel} onClick={() => setRevealed(visible ? null : version)}>
                            {visible ? <EyeOff /> : <Eye />}
                        </InputGroupButton>
                        <InputGroupButton size="icon-sm" aria-label={t(`${prefix}.copy`)} title={t(`${prefix}.copy`)} onClick={copyToken}>
                            <Copy />
                        </InputGroupButton>
                    </InputGroupAddon>
                </InputGroup>
            )}
            {error && <p role="alert" className="text-xs text-destructive">{error}</p>}
        </PolicySettingRow>
    )
}

type SettingsSection = {
    id: string
    icon: LucideIcon
    label: string
}

// Owns the scroll-spy state so section changes only re-render the navigator,
// not the whole settings form, while the user scrolls.
const SettingsSectionNav = memo(function SettingsSectionNav({
    sections,
    scrollRootRef,
}: {
    sections: SettingsSection[]
    scrollRootRef: RefObject<HTMLDivElement | null>
}) {
    const { t } = useTranslation()
    const [activeSection, setActiveSection] = useState(sections[0]?.id ?? "")
    const programmaticScrollRef = useRef(false)
    const unlockTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null)

    const unlockScrollSpy = useCallback(() => {
        programmaticScrollRef.current = false
        if (unlockTimerRef.current) {
            clearTimeout(unlockTimerRef.current)
            unlockTimerRef.current = null
        }
    }, [])

    const scrollToSection = (id: string) => {
        // Pin the clicked anchor: sections passed during the smooth scroll must not take over.
        programmaticScrollRef.current = true
        setActiveSection(id)
        if (unlockTimerRef.current) clearTimeout(unlockTimerRef.current)
        document.getElementById(id)?.scrollIntoView?.({ behavior: "smooth", block: "start" })
        // Released by scrollend / scroll idle; this covers clicks that need no scrolling.
        unlockTimerRef.current = setTimeout(unlockScrollSpy, 300)
    }

    useEffect(() => {
        const root = scrollRootRef.current
        if (!root || typeof IntersectionObserver === "undefined") return

        const visible = new Set<string>()
        let reachedEnd = false
        const syncActive = () => {
            if (programmaticScrollRef.current) return
            const next = reachedEnd
                ? sections[sections.length - 1]?.id
                : sections.find((section) => visible.has(section.id))?.id
            if (next) setActiveSection(next)
        }

        // The first section inside the top third of the scroll area is the current one.
        const sectionObserver = new IntersectionObserver((entries) => {
            for (const entry of entries) {
                if (entry.isIntersecting) visible.add(entry.target.id)
                else visible.delete(entry.target.id)
            }
            syncActive()
        }, { root, rootMargin: "0px 0px -65% 0px" })
        // Short trailing sections never reach the top band, so the bottom selects the last one.
        const endObserver = new IntersectionObserver(([entry]) => {
            reachedEnd = entry?.isIntersecting ?? false
            syncActive()
        }, { root })

        for (const section of sections) {
            const element = document.getElementById(section.id)
            if (element) sectionObserver.observe(element)
        }
        const endMarker = root.querySelector("[data-settings-scroll-end]")
        if (endMarker) endObserver.observe(endMarker)

        const handleScroll = () => {
            if (!programmaticScrollRef.current) return
            if (unlockTimerRef.current) clearTimeout(unlockTimerRef.current)
            unlockTimerRef.current = setTimeout(unlockScrollSpy, 150)
        }
        root.addEventListener("scroll", handleScroll, { passive: true })
        root.addEventListener("scrollend", unlockScrollSpy)
        root.addEventListener("wheel", unlockScrollSpy, { passive: true })
        root.addEventListener("touchmove", unlockScrollSpy, { passive: true })
        window.addEventListener("keydown", unlockScrollSpy)

        return () => {
            sectionObserver.disconnect()
            endObserver.disconnect()
            root.removeEventListener("scroll", handleScroll)
            root.removeEventListener("scrollend", unlockScrollSpy)
            root.removeEventListener("wheel", unlockScrollSpy)
            root.removeEventListener("touchmove", unlockScrollSpy)
            window.removeEventListener("keydown", unlockScrollSpy)
            unlockScrollSpy()
        }
    }, [sections, scrollRootRef, unlockScrollSpy])

    return (
        <aside className="min-w-0 self-center xl:row-span-2 xl:max-h-full xl:self-start xl:overflow-y-auto">
            <div className="rounded-xl border border-border/60 bg-card/80 p-1.5 shadow-xs xl:p-4">
                <div className="mb-4 hidden items-center justify-between border-b border-border/40 pb-3 xl:flex">
                    <div className="flex items-center gap-2 text-sm font-semibold text-foreground">
                        <Settings2 className="size-4 text-primary" />
                        <span>{t("systemSettings.tabs.navigator", { defaultValue: "设置导航" })}</span>
                    </div>
                    <span className="text-[11px] text-muted-foreground font-mono">
                        {sections.findIndex((s) => s.id === activeSection) + 1} / {sections.length}
                    </span>
                </div>

                {/* Below xl the navigator collapses into one horizontally scrolling row so the cards keep the viewport. */}
                <nav className="flex gap-1 overflow-x-auto xl:flex-col xl:overflow-visible">
                    {sections.map((section) => {
                        const isActive = activeSection === section.id
                        const Icon = section.icon
                        return (
                            <button
                                key={section.id}
                                type="button"
                                onClick={() => scrollToSection(section.id)}
                                aria-current={isActive ? "location" : undefined}
                                className={cn(
                                    "group flex shrink-0 items-center gap-2.5 rounded-lg px-3 py-2 text-left text-xs font-medium whitespace-nowrap transition-colors outline-none focus-visible:ring-2 focus-visible:ring-ring/50",
                                    isActive
                                        ? "bg-primary/10 text-primary font-semibold"
                                        : "text-muted-foreground hover:bg-muted/50 hover:text-foreground"
                                )}
                            >
                                <span
                                    className={cn(
                                        "flex size-5 shrink-0 items-center justify-center rounded-md border transition-colors",
                                        isActive
                                            ? "border-primary/50 bg-primary/20 text-primary"
                                            : "border-border/60 bg-muted/40 text-muted-foreground group-hover:border-primary/40 group-hover:text-foreground"
                                    )}
                                >
                                    <Icon className="size-3" />
                                </span>
                                <span className="min-w-0 truncate xl:flex-1">{section.label}</span>
                            </button>
                        )
                    })}
                </nav>
            </div>
        </aside>
    )
})

function SettingsLeaveGuard({ dirty, saving }: { dirty: boolean; saving: boolean }) {
    const { t } = useTranslation()
    const blocker = useBlocker(({ currentLocation, nextLocation }) =>
        dirty && currentLocation.pathname !== nextLocation.pathname,
    )

    useEffect(() => {
        if (!dirty) return
        const warn = (event: BeforeUnloadEvent) => {
            event.preventDefault()
            event.returnValue = true
        }
        window.addEventListener("beforeunload", warn)
        return () => window.removeEventListener("beforeunload", warn)
    }, [dirty])

    useEffect(() => {
        if (!dirty && blocker.state === "blocked") blocker.proceed()
    }, [dirty, blocker])

    if (blocker.state !== "blocked" || saving || !dirty) return null
    return (
        <AlertDialog open onOpenChange={open => { if (!open) blocker.reset() }}>
            <AlertDialogContent>
                <AlertDialogHeader>
                    <AlertDialogTitle>{t("systemSettings.global.leave.title")}</AlertDialogTitle>
                    <AlertDialogDescription>{t("systemSettings.global.leave.description")}</AlertDialogDescription>
                </AlertDialogHeader>
                <AlertDialogFooter>
                    <AlertDialogCancel>{t("systemSettings.global.leave.stay")}</AlertDialogCancel>
                    <Button variant="destructive" onClick={blocker.proceed}>
                        {t("systemSettings.global.leave.discard")}
                    </Button>
                </AlertDialogFooter>
            </AlertDialogContent>
        </AlertDialog>
    )
}
export function SystemSettingsPage() {
    const { t } = useTranslation()
    const { data: settings, isError, refetch } = useSettings()
    const { data: securityKeys } = useSecurityKeys()
    const updateSetting = useUpdateSetting()
    const cleanupReleaseHistory = useCleanupReleaseHistory()
    const cleanupSnapshotHistory = useCleanupSnapshotHistory()
    const rotateJwtSecret = useRotateJwtSecret()
    const rotateEncryptionKey = useRotateEncryptionKey()
    const [jwtDialogOpen, setJwtDialogOpen] = useState(false)
    const [encryptionDialogOpen, setEncryptionDialogOpen] = useState(false)
    const saved = useMemo(() => savedSettings(settings ?? []), [settings])
    const [drafts, setDrafts] = useState<Record<string, string>>({})
    const [invalidField, setInvalidField] = useState<string | null>(null)
    const settingValue = (key: string) => drafts[key] ?? saved[key]
    const editSetting = (key: string, value: string) => {
        if (invalidField === key) setInvalidField(null)
        setDrafts(current => {
            const next = { ...current }
            if (value === saved[key]) delete next[key]
            else next[key] = value
            return next
        })
    }
    const setMetricsToken = useSetMetricsToken()
    const [metricsTokenDraft, setMetricsTokenDraft] = useState("")
    const [revokeMetricsToken, setRevokeMetricsToken] = useState(false)
    const [savingGlobal, setSavingGlobal] = useState(false)
    const formDisabled = !settings || isError || savingGlobal
    const [metricsTokenError, setMetricsTokenError] = useState<string | null>(null)

    const backupRetention = settingValue(SYSTEM_BACKUP_RETENTION_SETTING_KEY)
    const backupIntervalHours = settingValue(SYSTEM_BACKUP_INTERVAL_HOURS_SETTING_KEY)
    const isValidBackupRetention = validInteger(backupRetention, MIN_BACKUP_RETENTION, MAX_BACKUP_RETENTION)
    const isValidBackupIntervalHours = validInteger(backupIntervalHours, MIN_BACKUP_INTERVAL_HOURS, MAX_BACKUP_INTERVAL_HOURS)
    const readinessValue = (field: typeof READINESS_FIELDS[number]) => settingValue(`system.${field.key}`)
    const stableKey = "system.readiness_stable_seconds"
    const timeoutKey = "system.readiness_timeout_seconds"
    const validStability = Number(settingValue(stableKey)) < Number(settingValue(timeoutKey))
    const validReadiness = validStability && READINESS_FIELDS.every(field =>
        !(`system.${field.key}` in drafts) || validInteger(readinessValue(field), field.min, field.max),
    )
    const retryCount = settingValue(RETRY_COUNT_SETTING)
    const validRetryCount = !(RETRY_COUNT_SETTING in drafts) || validInteger(retryCount, 0, 10)
    const currentTimezone = saved[SYSTEM_TIMEZONE_SETTING_KEY]
    const timezone = settingValue(SYSTEM_TIMEZONE_SETTING_KEY)
    const logLevel = settingValue(SYSTEM_LOG_LEVEL_SETTING_KEY)
    const baseUrl = settingValue(SYSTEM_BASE_URL_SETTING_KEY)
    const invalidBaseUrl = SYSTEM_BASE_URL_SETTING_KEY in drafts && normalizeBaseUrl(baseUrl) === null
    const hasUnsavedChanges = revokeMetricsToken || !!metricsTokenDraft || invalidBaseUrl ||
        Object.entries(drafts).some(([key, value]) => normalizeSetting(key, value) !== normalizeSetting(key, saved[key]))
    const sourceRedirectsEnabled = settingValue(SYSTEM_SOURCE_REDIRECTS_ENABLED_SETTING_KEY) === "true"
    const releaseHistoryCountValue = settingValue(SYSTEM_RELEASE_HISTORY_RETENTION_COUNT_SETTING_KEY)
    const snapshotHistoryCountValue = settingValue(SYSTEM_EXECUTOR_SNAPSHOT_RETENTION_COUNT_SETTING_KEY)
    const timezoneOptions = useMemo(() => {
        const options = new Set(getSupportedTimezones())
        options.add(currentTimezone)
        options.add("UTC")
        return [...options].sort((left, right) => left.localeCompare(right))
    }, [currentTimezone])

    const handleSaveGlobalSettings = async () => {
        if (formDisabled) return
        if (!isValidBackupRetention) return void toast.error(t("systemSettings.global.backupRetention.invalid"))
        if (!isValidBackupIntervalHours) return void toast.error(t("systemSettings.global.backupInterval.invalid"))
        if (!validReadiness) return void toast.error(t(validStability ? "readiness.invalid" : "readiness.invalidStability"))
        if (!validRetryCount) return void toast.error(t("tasks.retryInvalid"))
        if (!validInteger(releaseHistoryCountValue, MIN_RELEASE_HISTORY_COUNT, MAX_RELEASE_HISTORY_COUNT)) {
            return void toast.error(t("systemSettings.global.releaseHistoryCount.invalid"))
        }
        if (!validInteger(snapshotHistoryCountValue, MIN_EXECUTOR_SNAPSHOT_HISTORY_COUNT, MAX_EXECUTOR_SNAPSHOT_HISTORY_COUNT)) {
            return void toast.error(t("systemSettings.global.snapshotHistoryCount.invalid"))
        }
        if (invalidBaseUrl) {
            return void toast.error(t("systemSettings.global.baseUrl.invalid"))
        }
        if (Object.keys(drafts).some(key => key in INSTANCE_POLICY_INTEGER_BOUNDS && !isValidPolicyInteger(key, drafts[key]))) {
            return void toast.error(t("systemSettings.global.policies.invalid"))
        }

        const token = revokeMetricsToken ? "" : metricsTokenDraft
        const remaining = { ...drafts }
        setSavingGlobal(true)
        try {
            // Check lists first and serialize backup changes under their shared operation lock.
            const keys = new Set([
                ...LIST_SETTINGS, SYSTEM_BACKUP_RETENTION_SETTING_KEY, SYSTEM_BACKUP_INTERVAL_HOURS_SETTING_KEY,
                // Keep the pair valid even when only the first write succeeds.
                Number(settingValue(timeoutKey)) > Number(saved[timeoutKey] ?? 600) ? timeoutKey : stableKey,
                ...Object.keys(drafts),
            ])
            for (const key of keys) {
                if (!(key in drafts)) continue
                const value = normalizeSetting(key, drafts[key])
                if (value !== normalizeSetting(key, saved[key])) {
                    try {
                        await updateSetting.mutateAsync({ key, value })
                    } catch (error) {
                        const status = (error as { response?: { status?: number } })?.response?.status
                        if (status !== 400 || (!LIST_SETTINGS.includes(key) && key !== SYSTEM_BASE_URL_SETTING_KEY)) throw error
                        setInvalidField(key)
                        return
                    }
                }
                delete remaining[key]
            }
            setInvalidField(null)
            if (token || revokeMetricsToken) {
                try {
                    await setMetricsToken.mutateAsync(token)
                } catch {
                    const message = t("systemSettings.global.inbound.metricsToken.saveFailed")
                    setMetricsTokenError(message)
                    toast.error(message)
                    return
                }
                setMetricsTokenDraft("")
                setRevokeMetricsToken(false)
                setMetricsTokenError(null)
            }
            toast.success(t("common.saved"))
        } catch (error) {
            console.error("Failed to save global settings", error)
            toast.error(t("common.unexpectedError"))
        } finally {
            setDrafts(remaining)
            setSavingGlobal(false)
        }
    }


    const handleCleanupReleaseHistory = async () => {
        try {
            const result = await cleanupReleaseHistory.mutateAsync()
            toast.success(
                t("systemSettings.global.releaseHistoryCount.cleanupSuccess", {
                    count: result.tracker_release_history_deleted,
                }),
            )
        } catch (error) {
            console.error("Failed to clean release history", error)
            toast.error(t("common.unexpectedError"))
        }
    }

    const handleCleanupSnapshotHistory = async () => {
        try {
            const result = await cleanupSnapshotHistory.mutateAsync()
            toast.success(
                t("systemSettings.global.snapshotHistoryCount.cleanupSuccess", {
                    count: result.snapshots_deleted,
                }),
            )
        } catch (error) {
            console.error("Failed to clean snapshot history", error)
            toast.error(t("common.unexpectedError"))
        }
    }

    const handleRotateJwtSecret = async (payload: { generate: boolean; value?: string | null }) => {
        try {
            const result = await rotateJwtSecret.mutateAsync(payload)
            toast.success(t("systemSettings.securityKeys.jwt.rotated", { count: result.invalidated_sessions }))
            setJwtDialogOpen(false)
            clearAuthStorage()
            window.location.href = appPath("/login")
        } catch (error) {
            console.error("Failed to rotate JWT secret", error)
            toast.error(t("common.unexpectedError"))
        }
    }

    const handleRotateEncryptionKey = async (payload: { generate: boolean; value?: string | null }) => {
        try {
            const result = await rotateEncryptionKey.mutateAsync(payload)
            toast.success(t("systemSettings.securityKeys.encryption.rotated", { count: result.plaintext_reencrypted }))
            setEncryptionDialogOpen(false)
        } catch (error) {
            console.error("Failed to rotate encryption key", error)
            toast.error(t("common.unexpectedError"))
        }
    }

    const inventory = securityKeys?.encryption_key.inventory
    const encryptedInventoryDetails = inventory
        ? [
            {
                label: t("systemSettings.securityKeys.summary.credentialsToken"),
                value: inventory.credentials_token,
            },
            {
                label: t("systemSettings.securityKeys.summary.credentialsSecrets"),
                value: inventory.credentials_secrets,
            },
            {
                label: t("systemSettings.securityKeys.summary.oidcSecrets"),
                value: inventory.oauth_provider_client_secret,
            },
            {
                label: t("systemSettings.securityKeys.summary.runtimeSecrets"),
                value: inventory.deployment_environment_secrets,
            },
        ]
        : []
    const undecryptableCount = securityKeys?.encryption_key.undecryptable_count ?? 0
    const hasUndecryptableValues = undecryptableCount > 0

    const scrollContainerRef = useRef<HTMLDivElement>(null)

    const timelineSections = useMemo<SettingsSection[]>(
        () => [
            {
                id: "section-basic",
                icon: Globe,
                label: t("systemSettings.global.sections.basic.title"),
            },
            {
                id: "section-queue",
                icon: Activity,
                label: t("systemSettings.global.sections.queue.title"),
            },
            {
                id: "section-fetch-readiness",
                icon: Zap,
                label: t("systemSettings.global.sections.fetchAndReadiness.title"),
            },
            {
                id: "section-inbound",
                icon: Network,
                label: t("systemSettings.global.sections.inbound.title"),
            },
            {
                id: "section-storage-retention",
                icon: Archive,
                label: t("systemSettings.global.sections.storageAndRetention.title"),
            },
            {
                id: "section-security",
                icon: KeyRound,
                label: t("systemSettings.securityKeys.title"),
            },
            {
                id: "section-oidc",
                icon: Link2,
                label: t("systemSettings.tabs.oidc"),
            },
            {
                id: "section-backups",
                icon: Database,
                label: t("title", { ns: "backups", defaultValue: "实例备份" }),
            },
        ],
        [t],
    )

    return (
        <div className="grid h-full min-h-0 grid-cols-[minmax(0,1fr)_auto] grid-rows-[auto_minmax(0,1fr)] gap-x-2 gap-y-3 xl:grid-cols-[16rem_minmax(0,1fr)] xl:grid-rows-[minmax(0,1fr)_auto] xl:gap-x-6">
            <SettingsLeaveGuard dirty={hasUnsavedChanges} saving={savingGlobal} />
            <SettingsSectionNav sections={timelineSections} scrollRootRef={scrollContainerRef} />
            <div className="mr-1 self-center justify-self-end rounded-xl border border-border/60 bg-card p-1 shadow-sm xl:col-start-2 xl:row-start-2 xl:p-2">
                <Button type="button" onClick={handleSaveGlobalSettings} disabled={formDisabled}>
                    <Save aria-hidden="true" />
                    {t("common.save")}
                </Button>
            </div>

            {/* 右侧：锚定配置内容区域 */}
            <div
                ref={scrollContainerRef}
                className="@container relative col-span-2 flex min-h-0 min-w-0 flex-col gap-6 overflow-y-auto pr-1 pb-10 xl:col-span-1 xl:col-start-2 xl:row-start-1"
            >
                {isError && <QueryErrorState compact onRetry={() => void refetch()} />}
                {/* Section 1: 基础运行环境 */}
                <fieldset disabled={formDisabled} id="section-basic" className="min-w-0 scroll-mt-6">
                    <Card className="border-border/60 bg-card/80 shadow-xs">
                        <CardHeader className="border-b border-border/40 pb-4">
                            <CardTitle className="flex items-center gap-2 text-base font-semibold">
                                <Globe className="h-4 w-4 text-primary" />
                                {t("systemSettings.global.sections.basic.title")}
                            </CardTitle>
                        </CardHeader>
                        <CardContent className="pt-2">
                            <div className="divide-y divide-border/60">
                                <BaseUrlSettingItem
                                    baseUrl={baseUrl}
                                    invalid={invalidBaseUrl || invalidField === SYSTEM_BASE_URL_SETTING_KEY}
                                    onBaseUrlChange={value => editSetting(SYSTEM_BASE_URL_SETTING_KEY, value)}
                                />
                                <TimezoneSettingItem
                                    timezone={timezone}
                                    timezoneOptions={timezoneOptions}
                                    onTimezoneChange={value => editSetting(SYSTEM_TIMEZONE_SETTING_KEY, value)}
                                />
                                <LogLevelSettingItem
                                    logLevel={logLevel}
                                    onLogLevelChange={value => editSetting(SYSTEM_LOG_LEVEL_SETTING_KEY, value)}
                                />
                            </div>
                        </CardContent>
                    </Card>
                </fieldset>

                {/* Section 2: 并发与调度 */}
                <fieldset disabled={formDisabled} id="section-queue" className="min-w-0 scroll-mt-6">
                    <Card className="border-border/60 bg-card/80 shadow-xs">
                        <CardHeader className="border-b border-border/40 pb-4">
                            <CardTitle className="flex items-center gap-2 text-base font-semibold">
                                <Activity className="h-4 w-4 text-primary" />
                                {t("systemSettings.global.sections.queue.title")}
                            </CardTitle>
                        </CardHeader>
                        <CardContent className="pt-2">
                            <div className="divide-y divide-border/60">
                                <PolicyIntegerSettingItem
                                    settingKey={INSTANCE_POLICY_SETTING_KEYS.mutationConcurrency}
                                    copyPath="queue.mutationConcurrency"
                                    id="system-mutation-concurrency"
                                    icon={Layers}
                                    value={settingValue(INSTANCE_POLICY_SETTING_KEYS.mutationConcurrency)}
                                    onChange={(value) => editSetting(INSTANCE_POLICY_SETTING_KEYS.mutationConcurrency, value)}
                                />
                                <PolicyIntegerSettingItem
                                    settingKey={INSTANCE_POLICY_SETTING_KEYS.workerPollSeconds}
                                    copyPath="queue.workerPollSeconds"
                                    id="system-worker-poll-seconds"
                                    icon={Clock3}
                                    value={settingValue(INSTANCE_POLICY_SETTING_KEYS.workerPollSeconds)}
                                    onChange={(value) => editSetting(INSTANCE_POLICY_SETTING_KEYS.workerPollSeconds, value)}
                                />
                            </div>
                        </CardContent>
                    </Card>
                </fieldset>

                {/* Section 3: 版本抓取与就绪策略 */}
                <fieldset disabled={formDisabled} id="section-fetch-readiness" className="min-w-0 scroll-mt-6">
                    <Card className="border-border/60 bg-card/80 shadow-xs">
                        <CardHeader className="border-b border-border/40 pb-4">
                            <CardTitle className="flex items-center gap-2 text-base font-semibold">
                                <Zap className="h-4 w-4 text-primary" />
                                {t("systemSettings.global.sections.fetchAndReadiness.title")}
                            </CardTitle>
                        </CardHeader>
                        <CardContent className="pt-2">
                            <div className="divide-y divide-border/60">
                                <PolicySwitchSettingItem
                                    copyPath="sourceRedirects"
                                    id="source-redirects-enabled"
                                    icon={Zap}
                                    checked={sourceRedirectsEnabled}
                                    onChange={checked => editSetting(SYSTEM_SOURCE_REDIRECTS_ENABLED_SETTING_KEY, String(checked))}
                                    hint={sourceRedirectsEnabled ? undefined : t("systemSettings.global.sourceRedirects.disabledHint")}
                                />
                                <PolicySettingRow icon={Regex} title={t("ruleTemplates.title")} description={t("ruleTemplates.hint")}>
                                    <RuleTemplateManagerButton />
                                </PolicySettingRow>
                                <FetchRetryCountSettingItem
                                    retryCount={retryCount}
                                    validRetryCount={validRetryCount}
                                    onRetryCountChange={value => editSetting(RETRY_COUNT_SETTING, value)}
                                />
                                <ReadinessDefaultsSettingItem
                                    readinessValue={readinessValue}
                                    validReadiness={validReadiness}
                                    onReadinessChange={(key, value) => editSetting(`system.${key}`, value)}
                                />
                                <PolicyIntegerSettingItem
                                    settingKey={INSTANCE_POLICY_SETTING_KEYS.readinessPullGraceSeconds}
                                    copyPath="pullGrace"
                                    id="system-readiness-pull-grace"
                                    icon={Clock3}
                                    value={settingValue(INSTANCE_POLICY_SETTING_KEYS.readinessPullGraceSeconds)}
                                    onChange={(value) => editSetting(INSTANCE_POLICY_SETTING_KEYS.readinessPullGraceSeconds, value)}
                                />
                                <PolicyIntegerSettingItem
                                    settingKey={INSTANCE_POLICY_SETTING_KEYS.runtimeHealthIntervalSeconds}
                                    copyPath="runtimeHealth"
                                    id="system-runtime-health-interval"
                                    icon={Activity}
                                    value={settingValue(INSTANCE_POLICY_SETTING_KEYS.runtimeHealthIntervalSeconds)}
                                    onChange={(value) => editSetting(INSTANCE_POLICY_SETTING_KEYS.runtimeHealthIntervalSeconds, value)}
                                />
                            </div>
                        </CardContent>
                    </Card>
                </fieldset>

                {/* Section 4: 网络配置 */}
                <fieldset disabled={formDisabled} id="section-inbound" className="min-w-0 scroll-mt-6">
                    <Card className="border-border/60 bg-card/80 shadow-xs">
                        <CardHeader className="border-b border-border/40 pb-4">
                            <CardTitle className="flex items-center gap-2 text-base font-semibold">
                                <Network className="h-4 w-4 text-primary" />
                                {t("systemSettings.global.sections.inbound.title")}
                            </CardTitle>
                        </CardHeader>
                        <CardContent className="pt-2">
                            <div className="divide-y divide-border/60">
                                <PolicyListSettingItem
                                    copyPath="inbound.forwardedAllowIps"
                                    id="system-forwarded-allow-ips"
                                    icon={Network}
                                    value={settingValue(INSTANCE_POLICY_SETTING_KEYS.forwardedAllowIps)}
                                    invalid={invalidField === INSTANCE_POLICY_SETTING_KEYS.forwardedAllowIps}
                                    onChange={(value) => editSetting(INSTANCE_POLICY_SETTING_KEYS.forwardedAllowIps, value)}
                                />
                                <PolicyListSettingItem
                                    copyPath="inbound.corsOrigins"
                                    id="system-cors-origins"
                                    icon={Globe}
                                    value={settingValue(INSTANCE_POLICY_SETTING_KEYS.corsOrigins)}
                                    invalid={invalidField === INSTANCE_POLICY_SETTING_KEYS.corsOrigins}
                                    onChange={(value) => editSetting(INSTANCE_POLICY_SETTING_KEYS.corsOrigins, value)}
                                />
                                <PolicyListSettingItem
                                    copyPath="fakeIp"
                                    id="system-fake-ip-cidrs"
                                    icon={Network}
                                    value={settingValue(FAKE_IP_SETTING)}
                                    invalid={invalidField === FAKE_IP_SETTING}
                                    onChange={value => editSetting(FAKE_IP_SETTING, value)}
                                />
                                <MetricsTokenSettingItem
                                    draft={metricsTokenDraft}
                                    error={metricsTokenError}
                                    isPending={savingGlobal}
                                    revoke={revokeMetricsToken}
                                    onDraftChange={value => { setMetricsTokenDraft(value); setMetricsTokenError(null) }}
                                    onRevokeChange={value => { setRevokeMetricsToken(value); setMetricsTokenError(null) }}
                                />
                            </div>
                        </CardContent>
                    </Card>
                </fieldset>

                {/* Section 5: 存储与历史保留 */}
                <fieldset disabled={formDisabled} id="section-storage-retention" className="min-w-0 scroll-mt-6">
                    <Card className="border-border/60 bg-card/80 shadow-xs">
                        <CardHeader className="border-b border-border/40 pb-4">
                            <CardTitle className="flex items-center gap-2 text-base font-semibold">
                                <Archive className="h-4 w-4 text-primary" />
                                {t("systemSettings.global.sections.storageAndRetention.title")}
                            </CardTitle>
                        </CardHeader>
                        <CardContent className="pt-4">
                            <div className="space-y-6">
                                {/* 子组 1：业务数据历史 */}
                                <div>
                                    <div className="border-b border-border/40 pb-2">
                                        <h4 className="text-xs font-medium uppercase tracking-wider text-muted-foreground">
                                            {t("systemSettings.global.sections.storageAndRetention.operationalGroup")}
                                        </h4>
                                    </div>
                                    <div className="divide-y divide-border/60">
                                        <ReleaseHistoryCountSettingItem
                                            countDraft={releaseHistoryCountValue}
                                            cleanupPending={cleanupReleaseHistory.isPending}
                                            onCountDraftChange={value => editSetting(SYSTEM_RELEASE_HISTORY_RETENTION_COUNT_SETTING_KEY, value)}
                                            onCleanup={handleCleanupReleaseHistory}
                                        />
                                        <SnapshotHistoryCountSettingItem
                                            countDraft={snapshotHistoryCountValue}
                                            cleanupPending={cleanupSnapshotHistory.isPending}
                                            onCountDraftChange={value => editSetting(SYSTEM_EXECUTOR_SNAPSHOT_RETENTION_COUNT_SETTING_KEY, value)}
                                            onCleanup={handleCleanupSnapshotHistory}
                                        />
                                    </div>
                                </div>

                                {/* 子组 2：系统全量灾备策略 */}
                                <div>
                                    <div className="border-b border-border/40 pb-2">
                                        <h4 className="text-xs font-medium uppercase tracking-wider text-muted-foreground">
                                            {t("systemSettings.global.sections.storageAndRetention.backupGroup")}
                                        </h4>
                                    </div>
                                    <div className="divide-y divide-border/60">
                                        <BackupRetentionSettingItem
                                            retentionDraft={backupRetention}
                                            onRetentionDraftChange={value => editSetting(SYSTEM_BACKUP_RETENTION_SETTING_KEY, value)}
                                            isValid={isValidBackupRetention}
                                        />
                                        <BackupIntervalSettingItem
                                            intervalDraft={backupIntervalHours}
                                            onIntervalDraftChange={value => editSetting(SYSTEM_BACKUP_INTERVAL_HOURS_SETTING_KEY, value)}
                                            isValid={isValidBackupIntervalHours}
                                        />
                                        <PolicySwitchSettingItem
                                            copyPath="onlineRestore"
                                            id="system-online-restore"
                                            icon={RotateCcw}
                                            checked={settingValue(INSTANCE_POLICY_SETTING_KEYS.onlineRestore) === "true"}
                                            onChange={(checked) => editSetting(INSTANCE_POLICY_SETTING_KEYS.onlineRestore, checked ? "true" : "false")}
                                        />
                                        <PolicySwitchSettingItem
                                            copyPath="preMigrationBackup"
                                            id="system-pre-migration-backup"
                                            icon={Database}
                                            checked={settingValue(INSTANCE_POLICY_SETTING_KEYS.preMigrationBackup) === "true"}
                                            onChange={(checked) => editSetting(INSTANCE_POLICY_SETTING_KEYS.preMigrationBackup, checked ? "true" : "false")}
                                        />
                                    </div>
                                </div>
                            </div>
                        </CardContent>
                    </Card>
                </fieldset>


                {/* Section 6: 安全密钥 */}
                <div id="section-security" className="scroll-mt-6">
                    <Card className="border-border/60 bg-card/80 shadow-xs">
                        <CardHeader>
                            <CardTitle className="flex items-center gap-2">
                                <KeyRound className="h-5 w-5 text-primary" />
                                {t("systemSettings.securityKeys.title")}
                            </CardTitle>
                            <CardDescription>{t("systemSettings.securityKeys.description")}</CardDescription>
                        </CardHeader>
                        <CardContent className="space-y-4">
                            {hasUndecryptableValues ? (
                                <div className="flex gap-3 rounded-lg border border-destructive/40 bg-destructive/10 p-3 text-sm text-destructive">
                                    <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0" />
                                    <span>
                                        {t("systemSettings.securityKeys.blocked", { count: undecryptableCount })}
                                    </span>
                                </div>
                            ) : null}
                            <div className="divide-y divide-border/60">
                                <SecurityKeyRow
                                    title={t("systemSettings.securityKeys.jwt.title")}
                                    description={t("systemSettings.securityKeys.jwt.description")}
                                    fingerprint={securityKeys?.jwt_secret.fingerprint}
                                    details={[
                                        {
                                            label: t("systemSettings.securityKeys.summary.activeSessions"),
                                            value: securityKeys?.jwt_secret.active_sessions ?? 0,
                                        },
                                    ]}
                                    rotateLabel={t("systemSettings.securityKeys.rotate")}
                                    onRotate={() => setJwtDialogOpen(true)}
                                />
                                <SecurityKeyRow
                                    title={t("systemSettings.securityKeys.encryption.title")}
                                    description={t("systemSettings.securityKeys.encryption.description")}
                                    fingerprint={securityKeys?.encryption_key.fingerprint}
                                    details={[
                                        ...encryptedInventoryDetails,
                                        {
                                            label: t("systemSettings.securityKeys.summary.undecryptable"),
                                            value: undecryptableCount,
                                        },
                                    ]}
                                    rotateLabel={t("systemSettings.securityKeys.rotate")}
                                    disabled={hasUndecryptableValues}
                                    onRotate={() => setEncryptionDialogOpen(true)}
                                />
                            </div>
                        </CardContent>
                    </Card>
                </div>

                {/* Section 7: OIDC 身份提供商 */}
                <div id="section-oidc" className="scroll-mt-6">
                    <Card className="border-border/60 bg-card/80 shadow-xs">
                        <CardHeader className="border-b border-border/40 pb-4">
                            <CardTitle className="flex items-center gap-2 text-base font-semibold">
                                <Link2 className="h-4 w-4 text-primary" />
                                {t("systemSettings.oidc.title")}
                            </CardTitle>
                        </CardHeader>
                        <CardContent className="p-6">
                            <MemoOIDCProvidersManagement />
                        </CardContent>
                    </Card>
                </div>

                {/* Section 8: 系统全量灾备还原 */}
                <div id="section-backups" className="scroll-mt-6">
                    <SafeBackupSettings />
                </div>

                <div data-settings-scroll-end aria-hidden="true" className="h-px shrink-0" />
            </div>

            <RotateSecurityKeyDialog
                open={jwtDialogOpen}
                onOpenChange={setJwtDialogOpen}
                title={t("systemSettings.securityKeys.jwt.rotateTitle")}
                description={t("systemSettings.securityKeys.jwt.rotateDescription")}
                warning={t("systemSettings.securityKeys.jwt.warning")}
                manualLabel={t("systemSettings.securityKeys.jwt.manualLabel")}
                isPending={rotateJwtSecret.isPending}
                onSubmit={handleRotateJwtSecret}
            />
            <RotateSecurityKeyDialog
                open={encryptionDialogOpen}
                onOpenChange={setEncryptionDialogOpen}
                title={t("systemSettings.securityKeys.encryption.rotateTitle")}
                description={t("systemSettings.securityKeys.encryption.rotateDescription")}
                warning={t("systemSettings.securityKeys.encryption.warning")}
                manualLabel={t("systemSettings.securityKeys.encryption.manualLabel")}
                isPending={rotateEncryptionKey.isPending}
                onSubmit={handleRotateEncryptionKey}
            />
        </div>
    )
}
