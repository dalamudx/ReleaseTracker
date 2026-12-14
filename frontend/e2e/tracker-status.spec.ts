import { expect, test } from "@playwright/test"

for (const language of ["zh", "en"]) for (const width of [390, 1280]) {
    test(`tracker status and scoped errors: ${language} ${width}`, async ({ page, context }) => {
        const zh = language === "zh"
        await context.grantPermissions(["clipboard-read", "clipboard-write"])
        await page.setViewportSize({ width, height: 860 })
        await page.addInitScript(lang => {
            document.cookie = "releasetracker-csrf=fixture; path=/"
            localStorage.setItem("language", lang)
        }, language)
        const lastCheck = "2026-09-12T12:00:00Z"
        const sources = ["image", "github", "mirror"].map((source_key, id) => ({
            id: id + 1, source_key, source_type: "github", enabled: true, source_config: { repo: "example/demo" }, release_channels: [],
        }))
        let submitted = false
        await page.route(url => url.pathname.startsWith("/api/"), async route => {
            const path = new URL(route.request().url()).pathname
            const items = ["fresh", "broken", "paused", "working", "retry", "ok"].map((name, i) => {
                const error = [1, 2, 4].includes(i) ? "upstream_timeout" : null
                const state = i === 1 && submitted ? "queued" : i === 3 ? "running" : i === 4 ? "retry_wait" : null
                return { name, enabled: i !== 2, sources, primary_changelog_source_key: "image", status: {
                    last_check: i ? lastCheck : null, last_version: i ? "1.28.3" : null, error,
                    enabled_source_count: 3, source_count: 3, source_types: ["github"],
                    active_checks: state ? [{ task_id: submitted && i === 1 ? 43 : 42, state, source_ids: [1, 2], error }] : [],
                    source_checks: error ? [
                        { source_id: 1, last_check: lastCheck },
                        { source_id: 2, last_check: lastCheck, error, task_id: 42 },
                        { source_id: 3, last_check: lastCheck, error: "github_repository_not_found", upstream: {
                            status: 200, code: "NOT_FOUND", message: "Could not resolve to a Repository with the name 'cli/cli1'.",
                        } },
                    ] : [],
                } }
            })
            const tracker = items.find(item => item.name === path.split("/")[3])
            if (path === "/api/trackers/broken/check") {
                submitted = true
                return route.fulfill({ json: { task_id: 43, status: "queued" } })
            }
            const json = path === "/api/auth/me" ? { id: 1, username: "demo", is_admin: true }
                : path === "/api/trackers" ? { items, total: items.length }
                : path.endsWith("/current") ? { status: tracker?.status, matrix: { rows: [], columns: [] } }
                : path.endsWith("/history") ? { items: [], total: 0 } : tracker ?? []
            await route.fulfill({ json })
        })
        await page.goto("/trackers")
        const rows = page.locator("tr[role=button]")
        const states = zh ? ["待检查", "异常", "已禁用", "检查中", "重试中", "正常"] : ["Unchecked", "Error", "Disabled", "Checking", "Retrying", "Healthy"]
        for (const [index, label] of states.entries()) {
            const cell = rows.nth(index).locator("td").nth(1)
            await expect(cell).toHaveText(label)
            expect(await cell.evaluate(el => el.scrollWidth <= el.clientWidth)).toBeTruthy()
        }
        await expect(rows.nth(2).getByRole("button", { name: zh ? "检查" : "Check", exact: true })).toBeDisabled()
        const row = rows.nth(1)
        const help = row.getByRole("button", { name: /broken/ })
        await help.click()
        const dialog = page.getByRole("dialog")
        await expect(dialog).toContainText(zh ? "上游请求超时" : "timed out")
        await expect(dialog).not.toContainText(zh ? "GitHub 找不到该仓库" : "GitHub could not find the repository")
        await expect(dialog).not.toContainText(/HTTP 200|NOT_FOUND|github_repository_not_found|upstream_timeout|2026-09-12/)
        await expect(dialog.getByText("mirror", { exact: true })).toBeVisible()
        const message = "Could not resolve to a Repository with the name 'cli/cli1'."
        await expect(dialog.getByRole("heading", { name: zh ? "错误" : "Error", exact: true })).toBeVisible()
        await expect(dialog.getByText(message, { exact: true })).toBeVisible()
        await expect(dialog.getByRole("link")).toHaveAttribute("href", "/tasks?task=42")
        const copy = dialog.getByRole("button", { name: zh ? "复制错误信息" : "Copy error message" })
        await copy.first().click()
        expect(await page.evaluate(() => navigator.clipboard.readText())).toBe(zh ? "上游请求超时" : "Upstream request timed out")
        await copy.last().click()
        expect(await page.evaluate(() => navigator.clipboard.readText())).toBe(message)
        await page.keyboard.press("Escape")
        await expect(help).toBeFocused()
        await expect(row).toHaveAttribute("aria-pressed", "false")
        await rows.nth(4).getByRole("button", { name: /retry/ }).click()
        await expect(dialog).toContainText(zh ? "上游请求超时" : "timed out")
        await expect(dialog).not.toContainText("cli/cli1")
        await expect(dialog.getByRole("button", { name: zh ? "重新检查" : "Check again" })).toHaveCount(0)
        await page.keyboard.press("Escape")
        await rows.nth(4).getByText("retry", { exact: true }).click()
        const detail = page.locator("#tracker-detail-pane")
        await expect(detail).toContainText(states[5])
        await expect(detail.getByRole("button", { name: /image/ })).toHaveCount(0)
        await expect(detail.getByRole("button", { name: /github/ })).toBeVisible()
        if (width < 1024) await detail.getByRole("button", { name: zh ? "返回追踪器列表" : "Back to tracker list" }).click()
        await row.getByText("broken", { exact: true }).click()
        await expect(detail).toContainText(zh ? "最近检查" : "Last checked")
        await expect(detail).toContainText(states[5])
        await detail.getByRole("button", { name: /mirror/ }).click()
        await expect(dialog).toContainText(message)
        await expect(dialog).not.toContainText(/mirror|NOT_FOUND|github_repository_not_found|HTTP 200/)
        await page.keyboard.press("Escape")
        await expect(dialog).toHaveCount(0)
        await detail.getByRole("button", { name: /github/ }).click()
        await expect(dialog).toContainText(zh ? "上游请求超时" : "timed out")
        await expect(dialog).not.toContainText("cli/cli1")
        await page.keyboard.press("Escape")
        await expect(dialog).toHaveCount(0)
        await detail.getByRole("button", { name: zh ? "检查" : "Check", exact: true }).click()
        await expect(detail).toContainText(zh ? "排队中" : "Queued")
        await expect(detail.getByRole("button", { name: zh ? "检查" : "Check", exact: true })).toBeDisabled()
        expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBeTruthy()
    })
}
