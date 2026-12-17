import { fireEvent, render, screen, waitFor } from "@testing-library/react"
import { beforeEach, describe, expect, it, vi } from "vitest"

import type { SettingItem } from "@/api/types"
import settingsEnglish from "@/i18n/locales/system-settings.en.json"
import settingsChinese from "@/i18n/locales/system-settings.zh.json"

const { metricsTokenState, setMetricsTokenMock, settingsState, updateSettingMock } = vi.hoisted(() => ({
    metricsTokenState: { configured: false, token: "" },
    setMetricsTokenMock: vi.fn(),
    settingsState: { items: [] as SettingItem[] | undefined, isError: false, refetch: vi.fn() },
    updateSettingMock: vi.fn(),
}))

vi.mock("react-router", async importOriginal => ({
    ...await importOriginal<typeof import("react-router")>(),
    useBlocker: () => ({ state: "unblocked" }),
}))

function warnsOnUnload() {
    return !window.dispatchEvent(new Event("beforeunload", { cancelable: true }))
}
vi.mock("react-i18next", async (importOriginal) => ({
    ...await importOriginal<typeof import("react-i18next")>(),
    ...await import("./i18n-mock"),
}))

vi.mock("sonner", () => ({
    toast: {
        error: vi.fn(),
        success: vi.fn(),
    },
}))

vi.mock("@/api/client", () => ({
    clearAuthStorage: vi.fn(),
}))

vi.mock("@/components/admin/OIDCProvidersManagement", () => ({
    OIDCProvidersManagement: () => null,
}))

vi.mock("@/hooks/queries", () => ({
    useCleanupReleaseHistory: () => ({ isPending: false, mutateAsync: vi.fn() }),
    useCleanupSnapshotHistory: () => ({ isPending: false, mutateAsync: vi.fn() }),
    useMetricsTokenStatus: () => ({ data: metricsTokenState }),
    useRotateEncryptionKey: () => ({ isPending: false, mutateAsync: vi.fn() }),
    useRotateJwtSecret: () => ({ isPending: false, mutateAsync: vi.fn() }),
    useSecurityKeys: () => ({
        data: {
            encryption_key: {
                fingerprint: "enc-fp",
                inventory: {
                    credentials_token: 0,
                    credentials_secrets: 0,
                    oauth_provider_client_secret: 0,
                    deployment_environment_secrets: 0,
                },
                undecryptable_count: 0,
            },
            jwt_secret: { active_sessions: 0, fingerprint: "jwt-fp" },
        },
    }),
    useSetMetricsToken: () => ({ isPending: false, mutateAsync: setMetricsTokenMock }),
    useSettings: () => ({ data: settingsState.items, isError: settingsState.isError, refetch: settingsState.refetch }),
    useUpdateSetting: () => ({ isPending: false, mutateAsync: updateSettingMock }),
}))

import { SYSTEM_SOURCE_REDIRECTS_ENABLED_SETTING_KEY, SystemSettingsPage } from "@/pages/SystemSettings"

const label = (path: string) => `systemSettings.global.${path}.label`
const metricsToken = "systemSettings.global.inbound.metricsToken"

function renderPage(settings: SettingItem[] = []) {
    settingsState.items = settings
    return render(<SystemSettingsPage />)
}

describe("SystemSettingsPage instance policies", () => {
    beforeEach(() => {
        settingsState.isError = false
        settingsState.refetch.mockReset()
        settingsState.items = []
        metricsTokenState.configured = false
        metricsTokenState.token = ""
        setMetricsTokenMock.mockReset()
        setMetricsTokenMock.mockResolvedValue({ configured: true })
        updateSettingMock.mockReset()
        updateSettingMock.mockResolvedValue({})
    })

    it("blocks saves while loading or after a failed refresh, and keeps drafts through retry", async () => {
        settingsState.items = undefined
        const page = render(<SystemSettingsPage />)
        const save = screen.getByRole("button", { name: "common.save" })
        expect(save).toBeDisabled()
        settingsState.items = []
        page.rerender(<SystemSettingsPage />)
        fireEvent.click(screen.getByRole("switch", { name: label("onlineRestore") }))
        settingsState.isError = true
        page.rerender(<SystemSettingsPage />)
        expect(save).toBeDisabled()
        fireEvent.click(save)
        expect(updateSettingMock).not.toHaveBeenCalled()
        fireEvent.click(screen.getByRole("button", { name: "common.retry" }))
        expect(settingsState.refetch).toHaveBeenCalledOnce()
        settingsState.isError = false
        page.rerender(<SystemSettingsPage />)
        fireEvent.click(save)
        await waitFor(() => expect(save).toBeEnabled())
        expect(updateSettingMock.mock.calls).toEqual([[{ key: "system.online_restore", value: "false" }]])
    })
    it("loads persisted policies and falls back to the shared defaults", () => {
        renderPage([
            { key: "system.mutation_concurrency", value: "3" },
            { key: "system.runtime_health_interval_seconds", value: "600" },
            { key: "system.cors_origins", value: "https://app.example.com" },
            { key: "system.online_restore", value: "false" },
        ])

        expect(screen.getByLabelText(label("baseUrl"))).toHaveValue("")
        expect(screen.getByLabelText(label("queue.mutationConcurrency"))).toHaveValue(3)
        expect(screen.getByLabelText(label("queue.workerPollSeconds"))).toHaveValue(2)
        expect(screen.getByLabelText(label("pullGrace"))).toHaveValue(1800)
        expect(screen.getByLabelText(label("runtimeHealth"))).toHaveValue(600)
        expect(screen.getByText("https://app.example.com")).toBeInTheDocument()
        expect(screen.getByText("127.0.0.1")).toBeInTheDocument()
        expect(screen.getByRole("switch", { name: label("onlineRestore") })).not.toBeChecked()
        expect(screen.getByRole("switch", { name: label("preMigrationBackup") })).toBeChecked()
        expect(screen.getByText(`${metricsToken}.notConfigured`)).toBeInTheDocument()
        expect(screen.queryByRole("button", { name: `${metricsToken}.revoke` })).not.toBeInTheDocument()
    })

    it("names the stored address as the public base URL in both locales", () => {
        expect(settingsEnglish.global.baseUrl.title).toBe("Public Base URL")
        expect(settingsChinese.global.baseUrl.title).toBe("公开基础 URL")
        for (const copy of [settingsEnglish.global.baseUrl, settingsChinese.global.baseUrl]) {
            expect(JSON.stringify(copy)).not.toMatch(/frontend url|应用公开访问地址|http\(s\)/i)
            expect(copy.description).toContain("HTTPS")
            expect(copy.invalid).toContain("HTTPS")
        }
    })

    it("warns only about unsaved changes and removes the unload listener on unmount", () => {
        const page = renderPage([{ key: "system.base_url", value: "https://app.example" }])
        const url = screen.getByLabelText(label("baseUrl"))
        expect(warnsOnUnload()).toBe(false)
        fireEvent.change(url, { target: { value: "https://app.example/" } })
        expect(warnsOnUnload()).toBe(false)
        fireEvent.change(url, { target: { value: "invalid" } })
        expect(warnsOnUnload()).toBe(true)
        fireEvent.change(url, { target: { value: "https://app.example" } })
        expect(warnsOnUnload()).toBe(false)
        fireEvent.click(screen.getByRole("switch", { name: label("onlineRestore") }))
        expect(warnsOnUnload()).toBe(true)
        page.unmount()
        expect(warnsOnUnload()).toBe(false)
    })
    it("rejects unsafe or noncanonical public URLs before saving any changes", () => {
        renderPage()
        const url = screen.getByLabelText(label("baseUrl"))
        const save = screen.getByRole("button", { name: "common.save" })
        fireEvent.click(screen.getByRole("switch", { name: label("onlineRestore") }))
        for (const value of [
            "http://app.example", "https:///app.example", "///", "https://app.example:70000",
            "https://user@app.example", "https://@app.example", "https://app.example?", "https://app.example#",
            "https://app.example/a//b", "https://app.example/./b", "https://app.example/a/../b",
            "https://app.example/%2E", "https://app.example/a%2Fb", "https://app.example/%5c",
            "https://app.example/a\\b", "https://app.example/%zz",
        ]) {
            fireEvent.change(url, { target: { value } })
            fireEvent.click(save)
            expect(url, value).toHaveAttribute("aria-invalid", "true")
            expect(screen.getByRole("alert")).toHaveTextContent("systemSettings.global.baseUrl.invalid")
            expect(updateSettingMock).not.toHaveBeenCalled()
        }
    })

    it("normalizes the public HTTPS URL, skips equivalent changes and allows explicit clearing", async () => {
        const key = "system.base_url"
        const page = renderPage([{ key, value: "https://app.example/root" }])
        const url = screen.getByLabelText(label("baseUrl"))
        const save = screen.getByRole("button", { name: "common.save" })
        for (const value of [" HTTPS://APP.example:443/root/ ", "https://app.example:8443/new/", ""]) {
            fireEvent.change(url, { target: { value } })
            fireEvent.click(save)
            await waitFor(() => expect(save).toBeEnabled())
            settingsState.items = [{ key, value: "https://app.example/root" }]
            page.rerender(<SystemSettingsPage />)
            expect(url).toHaveValue("https://app.example/root")
        }
        expect(updateSettingMock.mock.calls).toEqual([
            [{ key, value: "https://app.example:8443/new" }],
            [{ key, value: "" }],
        ])
    })

    it("keeps a rejected public URL editable and clears the field error on correction", async () => {
        updateSettingMock.mockRejectedValueOnce({ response: { status: 400 } })
        renderPage()
        const url = screen.getByLabelText(label("baseUrl"))
        const save = screen.getByRole("button", { name: "common.save" })
        fireEvent.change(url, { target: { value: "https://rejected.example" } })
        fireEvent.click(save)
        expect(await screen.findByRole("alert")).toHaveTextContent("systemSettings.global.baseUrl.invalid")
        expect(url).toHaveValue("https://rejected.example")
        fireEvent.change(url, { target: { value: "https://app.example" } })
        expect(screen.queryByRole("alert")).not.toBeInTheDocument()
        fireEvent.click(save)
        await waitFor(() => expect(save).toBeEnabled())
        expect(updateSettingMock).toHaveBeenLastCalledWith({ key: "system.base_url", value: "https://app.example" })
    })

    it("saves only edited fields even when an unrelated stored URL is invalid", async () => {
        renderPage([{ key: "system.base_url", value: "http://legacy.example" }])
        fireEvent.click(screen.getByRole("switch", { name: label("onlineRestore") }))
        const save = screen.getByRole("button", { name: "common.save" })
        fireEvent.click(save)
        await waitFor(() => expect(save).toBeEnabled())
        expect(updateSettingMock.mock.calls).toEqual([[{ key: "system.online_restore", value: "false" }]])
    })

    it("keeps only the failed and pending edits for retry after a partial save", async () => {
        updateSettingMock.mockResolvedValueOnce({}).mockRejectedValueOnce({ response: { status: 400 } })
        const page = renderPage()
        const save = screen.getByRole("button", { name: "common.save" })
        for (const [field, value] of [["fakeIp", "198.18.0.0/24"], ["inbound.corsOrigins", "https://app.example"]]) {
            const input = screen.getByLabelText(label(field))
            fireEvent.change(input, { target: { value } })
            fireEvent.keyDown(input, { key: "Enter" })
        }
        fireEvent.click(screen.getByRole("switch", { name: label("onlineRestore") }))
        fireEvent.click(save)
        expect(await screen.findByRole("alert")).toHaveTextContent("systemSettings.global.inbound.corsOrigins.invalid")
        expect(warnsOnUnload()).toBe(true)
        settingsState.items = [{ key: "system.webhook_fake_ip_cidrs", value: "198.19.0.0/24" }]
        page.rerender(<SystemSettingsPage />)
        expect(screen.getByText("198.19.0.0/24")).toBeInTheDocument()
        expect(screen.getByText("https://app.example")).toBeInTheDocument()
        fireEvent.click(save)
        await waitFor(() => expect(save).toBeEnabled())
        expect(screen.queryByRole("alert")).not.toBeInTheDocument()
        expect(warnsOnUnload()).toBe(false)
        expect(updateSettingMock.mock.calls.map(([item]) => item.key)).toEqual([
            "system.webhook_fake_ip_cidrs", "system.cors_origins", "system.cors_origins", "system.online_restore",
        ])
    })

    it("saves numbers, switches and newline-delimited lists as canonical strings", async () => {
        renderPage()

        fireEvent.change(screen.getByLabelText(label("queue.mutationConcurrency")), { target: { value: "2" } })
        fireEvent.change(screen.getByLabelText(label("queue.workerPollSeconds")), { target: { value: "30" } })
        fireEvent.change(screen.getByLabelText(label("pullGrace")), { target: { value: "900" } })
        fireEvent.change(screen.getByLabelText(label("runtimeHealth")), { target: { value: "600" } })
        fireEvent.click(screen.getByRole("button", { name: "common.delete 127.0.0.1" }))
        const proxies = screen.getByLabelText(label("inbound.forwardedAllowIps"))
        fireEvent.paste(proxies, { clipboardData: { getData: () => " 10.0.0.0/8 \n\n192.168.0.0/16" } })
        const origin = screen.getByLabelText(label("inbound.corsOrigins"))
        for (const value of ["https://app.example.com", "https://app.example.com", "https://admin.example.com "]) {
            fireEvent.change(origin, { target: { value } })
            fireEvent.keyDown(origin, { key: "Enter" })
        }
        fireEvent.click(screen.getByRole("switch", { name: label("onlineRestore") }))
        fireEvent.click(screen.getByRole("switch", { name: label("preMigrationBackup") }))
        fireEvent.click(screen.getByRole("button", { name: "common.save" }))

        await waitFor(() => expect(updateSettingMock).toHaveBeenCalledWith({ key: "system.online_restore", value: "false" }))
        for (const [key, value] of Object.entries({
            "system.mutation_concurrency": "2",
            "system.worker_poll_seconds": "30",
            "system.readiness_pull_grace_seconds": "900",
            "system.runtime_health_interval_seconds": "600",
            "system.pre_migration_backup": "false",
            "system.forwarded_allow_ips": "10.0.0.0/8\n192.168.0.0/16",
            "system.cors_origins": "https://app.example.com\nhttps://admin.example.com",
        })) {
            expect(updateSettingMock).toHaveBeenCalledWith({ key, value })
        }
    })

    it("blocks saving out-of-range values and partially disabled inspections", () => {
        renderPage()

        fireEvent.change(screen.getByLabelText(label("queue.mutationConcurrency")), { target: { value: "4" } })
        fireEvent.click(screen.getByRole("button", { name: "common.save" }))
        expect(updateSettingMock).not.toHaveBeenCalled()
        expect(screen.getByRole("alert")).toHaveTextContent("systemSettings.global.policies.rangeInvalid")

        fireEvent.change(screen.getByLabelText(label("queue.mutationConcurrency")), { target: { value: "1" } })
        fireEvent.change(screen.getByLabelText(label("runtimeHealth")), { target: { value: "120" } })
        fireEvent.click(screen.getByRole("button", { name: "common.save" }))
        expect(updateSettingMock).not.toHaveBeenCalled()
        expect(screen.getByRole("alert")).toHaveTextContent("systemSettings.global.runtimeHealth.invalid")
    })

    it("surfaces a rejected proxy list and stops before the remaining saves", async () => {
        updateSettingMock.mockImplementation(async ({ key }: { key: string }) => {
            if (key === "system.forwarded_allow_ips") {
                throw Object.assign(new Error("invalid"), { response: { status: 400 } })
            }
            return {}
        })
        renderPage()

        const input = screen.getByLabelText(label("inbound.forwardedAllowIps"))
        fireEvent.change(input, { target: { value: "not-a-proxy" } })
        fireEvent.keyDown(input, { key: "Enter" })
        fireEvent.click(screen.getByRole("button", { name: "common.save" }))

        await waitFor(() =>
            expect(screen.getByRole("alert")).toHaveTextContent("systemSettings.global.inbound.forwardedAllowIps.invalid"),
        )
        expect(updateSettingMock).toHaveBeenCalledTimes(1)
    })

    it("shows a token save error without logging the submitted credential", async () => {
        setMetricsTokenMock.mockImplementationOnce(async (token: string) => { throw { config: { data: JSON.stringify({ token }) } } })
        renderPage()
        const logError = vi.spyOn(console, "error").mockImplementation(() => {})
        try {
            fireEvent.click(screen.getByRole("button", { name: `${metricsToken}.generate` }))
            fireEvent.click(screen.getByRole("button", { name: "common.save" }))
            expect(await screen.findByRole("alert")).toHaveTextContent(`${metricsToken}.saveFailed`)
            expect(logError).not.toHaveBeenCalled()
        } finally {
            logError.mockRestore()
        }
    })

    it("masks generated and saved tokens and stages replacement or revocation until saved", async () => {
        setMetricsTokenMock.mockImplementation(async (token: string) => {
            Object.assign(metricsTokenState, { configured: Boolean(token), token })
            return { configured: Boolean(token) }
        })
        const page = renderPage()
        expect(screen.queryByRole("button", { name: `${metricsToken}.revoke` })).not.toBeInTheDocument()

        const save = () => screen.getByRole("button", { name: "common.save" })
        const action = (name: string) => screen.getByRole("button", { name: `${metricsToken}.${name}` })
        fireEvent.click(action("generate"))
        const input = screen.getByLabelText<HTMLInputElement>(label("inbound.metricsToken"))
        expect(input).toHaveAttribute("readonly")
        expect(input).toHaveValue("")
        expect(screen.getByText(`${metricsToken}.pending`)).toBeVisible()
        fireEvent.click(action("show"))
        const firstToken = input.value
        fireEvent.click(action("regenerate"))
        expect(input).toHaveValue("")
        fireEvent.click(action("show"))
        const token = input.value
        expect(token).toMatch(/^[A-Za-z0-9_-]{16}$/)
        expect(token).not.toBe(firstToken)
        expect(setMetricsTokenMock).not.toHaveBeenCalled()
        fireEvent.click(save())

        await waitFor(() => expect(setMetricsTokenMock).toHaveBeenCalledWith(token))
        await waitFor(() => expect(input).toHaveValue(""))
        page.unmount()
        renderPage()
        const saved = screen.getByLabelText(label("inbound.metricsToken"))
        expect(saved).toHaveValue("")
        fireEvent.click(action("show"))
        expect(saved).toHaveValue(token)
        fireEvent.click(action("regenerate"))
        expect(saved).toHaveValue("")
        expect(screen.getByText(`${metricsToken}.replacing`)).toBeVisible()
        fireEvent.click(screen.getByRole("button", { name: "common.cancel" }))
        fireEvent.click(action("show"))
        expect(saved).toHaveValue(token)

        const revoke = screen.getByRole("button", { name: `${metricsToken}.revoke` })
        fireEvent.click(revoke)
        expect(screen.queryByLabelText(label("inbound.metricsToken"))).not.toBeInTheDocument()
        expect(screen.getByText(`${metricsToken}.revoking`)).toBeVisible()
        fireEvent.click(action("undoRevoke"))
        expect(screen.getByLabelText(label("inbound.metricsToken"))).toHaveValue("")
        fireEvent.click(save())
        await waitFor(() => expect(save()).toBeEnabled())
        expect(setMetricsTokenMock).toHaveBeenCalledTimes(1)

        fireEvent.click(revoke)
        expect(setMetricsTokenMock).toHaveBeenCalledTimes(1)
        fireEvent.click(save())
        await waitFor(() => expect(setMetricsTokenMock).toHaveBeenLastCalledWith(""))
        expect(updateSettingMock).not.toHaveBeenCalled()
    })

    it("adds, edits and removes fake-IP ranges before saving", async () => {
        const key = "system.webhook_fake_ip_cidrs"
        renderPage([{ key, value: "198.18.0.0/24\n198.19.0.0/24" }])
        const input = screen.getByLabelText(label("fakeIp"))
        expect(document.getElementById("section-inbound")).toContainElement(input)
        fireEvent.click(screen.getByRole("button", { name: "common.delete 198.19.0.0/24" }))
        fireEvent.change(input, { target: { value: "fd12::/48" } })
        fireEvent.click(screen.getAllByRole("button", { name: "common.add" }).find(button => !button.hasAttribute("disabled"))!)
        expect(updateSettingMock).not.toHaveBeenCalled()
        fireEvent.click(screen.getByRole("button", { name: "common.save" }))
        await waitFor(() => expect(updateSettingMock).toHaveBeenCalledWith({ key, value: "198.18.0.0/24\nfd12::/48" }))
    })

    it("loads backup options, rejects invalid input and saves dirty keys in order", async () => {
        renderPage([{ key: "system.backup_retention", value: "9" }, { key: "system.backup_interval_hours", value: "24" }])
        const retention = screen.getByLabelText(label("backupRetention"))
        const interval = screen.getByLabelText(label("backupInterval"))
        const save = screen.getByRole("button", { name: "common.save" })
        expect(retention).toHaveValue(9)
        fireEvent.change(interval, { target: { value: "8761" } })
        fireEvent.click(save)
        expect(updateSettingMock).not.toHaveBeenCalled()
        expect(screen.getByRole("alert")).toHaveTextContent("systemSettings.global.backupInterval.invalid")
        fireEvent.change(interval, { target: { value: "0" } })
        fireEvent.change(retention, { target: { value: "2" } })
        fireEvent.click(save)
        await waitFor(() => expect(save).toBeEnabled())
        expect(updateSettingMock.mock.calls).toEqual([
            [{ key: "system.backup_retention", value: "2" }],
            [{ key: "system.backup_interval_hours", value: "0" }],
        ])
    })

    it("loads, validates and saves system readiness defaults", async () => {
        const key = "system.readiness_timeout_seconds"
        const page = renderPage([{ key, value: "240" }])
        const timeout = screen.getByLabelText("readiness.readiness_timeout_seconds")
        const save = screen.getByRole("button", { name: "common.save" })
        expect(timeout).toHaveValue(240)
        expect(screen.getByLabelText("readiness.readiness_interval_seconds")).toHaveValue(5)
        fireEvent.change(timeout, { target: { value: "0" } })
        fireEvent.click(save)
        expect(updateSettingMock).not.toHaveBeenCalled()
        expect(screen.getByRole("alert")).toHaveTextContent("readiness.invalid")
        fireEvent.change(timeout, { target: { value: "300" } })
        fireEvent.click(save)
        await waitFor(() => expect(save).toBeEnabled())
        expect(updateSettingMock.mock.calls).toEqual([[{ key, value: "300" }]])

        settingsState.items = [{ key, value: "360" }]
        page.rerender(<SystemSettingsPage />)
        expect(timeout).toHaveValue(360)
        fireEvent.click(save)
        expect(updateSettingMock).toHaveBeenCalledTimes(1)
    })

    it("defaults source redirects to off and skips unchanged saves", async () => {
        renderPage()
        const toggle = screen.getByRole("switch", { name: label("sourceRedirects") })
        expect(toggle).not.toBeChecked()
        expect(screen.getByText("systemSettings.global.sourceRedirects.description")).toBeInTheDocument()
        const save = screen.getByRole("button", { name: "common.save" })
        fireEvent.click(save)
        await waitFor(() => expect(save).toBeEnabled())
        fireEvent.click(toggle)
        fireEvent.click(toggle)
        fireEvent.click(save)
        await waitFor(() => expect(save).toBeEnabled())
        expect(updateSettingMock).not.toHaveBeenCalled()
    })

    it("saves the canonical true value when enabling source redirects", async () => {
        const key = SYSTEM_SOURCE_REDIRECTS_ENABLED_SETTING_KEY
        renderPage([{ key, value: "false" }])
        fireEvent.click(screen.getByRole("switch", { name: label("sourceRedirects") }))
        fireEvent.click(screen.getByRole("button", { name: "common.save" }))
        await waitFor(() => expect(updateSettingMock).toHaveBeenCalledWith({ key, value: "true" }))
    })
})
