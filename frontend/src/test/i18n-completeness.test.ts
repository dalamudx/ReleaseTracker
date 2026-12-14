// @vitest-environment node
import { describe, expect, it } from "vitest"
import en from "@/i18n/locales/en.json"
import zh from "@/i18n/locales/zh.json"
import settingsEn from "@/i18n/locales/system-settings.en.json"
import settingsZh from "@/i18n/locales/system-settings.zh.json"
import securityEn from "@/i18n/locales/security-keys.en.json"
import securityZh from "@/i18n/locales/security-keys.zh.json"
import backupsEn from "@/i18n/locales/backups.en.json"
import backupsZh from "@/i18n/locales/backups.zh.json"

function flatten(value: unknown, prefix = ""): string[] {
    if (!value || typeof value !== "object" || Array.isArray(value)) return [prefix]
    return Object.entries(value).flatMap(([key, child]) =>
        flatten(child, prefix ? `${prefix}.${key}` : key),
    )
}

const requiredDynamicKeys = [
    "history.filters.allTrackers", "history.filters.allChannelTypes", "history.filters.reset",
    "credentials.table.references", "credentials.filters.allCategories",
    "credentials.filters.categoryTracker", "credentials.filters.categoryRuntime", "credentials.filters.categorySsh",
    ...[
        "container_configuration", "compose_configuration", "stack_configuration", "workload_spec",
        "container_images", "helm_configuration", "ssh_files", "ssh_services",
    ].flatMap(scope => [`executors.snapshots.scopes.${scope}`, `executors.rollback.dialog.scopes.${scope}`]),
    ...["invalid", "legacy_unverified", "missing_evidence", "busy"].map(reason => `executors.snapshots.blockers.${reason}`),
    ...["fetch", "deploy", "recover"].map((value) => `tasks.kind.${value}`),
    ...[
        "queued", "running", "retry_wait", "succeeded", "no_change", "skipped",
        "failed", "cancelled", "superseded", "needs_attention", "interrupted",
    ].map((value) => `tasks.state.${value}`),
    ...["manual", "automatic", "scheduled", "webhook", "bootstrap"].map(
        (value) => `tasks.trigger.${value}`,
    ),
    ...[
        "pending", "healthy", "unhealthy", "timeout", "unknown", "unsupported",
        "superseded", "not_checked",
    ].map((value) => `readiness.outcome.${value}`),
    ...["compose", "env_file", "process_environment", "default_or_unresolved", "unresolved"].map(
        (value) => `ssh.source_${value}`,
    ),
]

function valueAt(resource: Record<string, unknown>, path: string): unknown {
    return path.split(".").reduce<unknown>((value, key) =>
        value && typeof value === "object" ? (value as Record<string, unknown>)[key] : undefined,
    resource)
}

describe("i18n resource completeness", () => {
    it.each([
        ["main", en, zh],
        ["settings", settingsEn, settingsZh],
        ["security", securityEn, securityZh],
        ["backups", backupsEn, backupsZh],
    ])("keeps English and Chinese keys in parity for %s", (_name, english, chinese) => {
        expect(flatten(english).sort()).toEqual(flatten(chinese).sort())
    })

    it.each(requiredDynamicKeys)("translates dynamic key %s", (key) => {
        expect(valueAt(en, key)).toEqual(expect.any(String))
        expect(valueAt(zh, key)).toEqual(expect.any(String))
        expect(valueAt(en, key)).not.toBe(key)
        expect(valueAt(zh, key)).not.toBe(key)
    })
})
