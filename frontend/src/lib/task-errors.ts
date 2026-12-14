import type { TFunction } from "i18next"

/** Localized task reason; unknown future codes never surface as raw keys. */
export function taskErrorLabel(t: TFunction, code: string): string {
    const fallback = /^upstream_http_5\d\d$/.test(code) ? "upstream_http_5xx"
        : /^upstream_http_\d{3}$/.test(code) ? "upstream_http_error" : "other"
    return t(`tasks.errors.${code}`, { defaultValue: t(`tasks.errors.${fallback}`) })
}
