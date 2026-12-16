import { expect, test } from "@playwright/test"

for (const width of [390, 1280]) {
    test(`task type and state filters default to all at ${width}px`, async ({ page }, testInfo) => {
        await page.setViewportSize({ width, height: 900 })
        await page.addInitScript(() => { localStorage.setItem("language", "zh"); document.cookie = "releasetracker-csrf=fixture; path=/" })
        const states = ["queued", "awaiting_approval", "running", "retry_wait", "succeeded", "no_change", "skipped", "cancelled", "superseded", "failed", "needs_attention"]
        const base = { kind: "fetch", attempts: 0, max_retries: 3, due_at: 1789705000, created_at: 1789704900, updated_at: 1789705000, error_code: null, result: {}, target: {} }
        const rows = states.map((state, i) => ({ ...base, kind: i % 2 ? "deploy" : "fetch", id: 100 + i, state, target_label: `sample-${state}` }))
        const groups: Record<string, string[]> = {
            processing: states.slice(0, 4), completed: states.slice(4, 9), failed: states.slice(9),
            running: ["running"], approval: ["awaiting_approval"], unresolved: ["failed"], attention: ["needs_attention"],
        }
        const requests: string[] = []
        await page.route(url => url.pathname.startsWith("/api/"), async route => {
            const url = new URL(route.request().url())
            let data: unknown = []
            const headers: Record<string, string> = {}
            if (url.pathname === "/api/auth/me") data = { id: 1, username: "fixture", is_admin: true }
            if (url.pathname === "/api/tasks") {
                const category = url.searchParams.get("category")
                if (category) requests.push(category)
                const kind = url.searchParams.get("kind")
                const filtered = rows.filter(row => (!category || groups[category].includes(row.state)) && (!kind || row.kind === kind))
                const offset = Number(url.searchParams.get("offset") ?? 0)
                data = filtered.slice(offset, offset + Number(url.searchParams.get("limit") ?? 50))
                headers["X-Total-Count"] = String(filtered.length)
            }
            await route.fulfill({ contentType: "application/json", headers, body: JSON.stringify(data) })
        })
        await page.goto("/tasks")
        const filter = page.getByRole("combobox", { name: "筛选任务", exact: true })
        await expect(filter).toHaveText("全部状态")
        const kind = page.getByRole("combobox", { name: "筛选任务类型" })
        await expect(kind).toHaveText("全部类型")
        await expect(page.getByText("sample-awaiting_approval", { exact: true })).toBeVisible()
        await expect(page.getByText("sample-failed", { exact: true })).toBeVisible()
        await kind.click()
        await page.getByRole("option", { name: "版本更新", exact: true }).click()
        await expect(page.getByText("sample-queued", { exact: true })).toHaveCount(0)
        await filter.click()
        await page.getByRole("option", { name: "处理中", exact: true }).click()
        await expect(page.getByText("sample-retry_wait", { exact: true })).toBeVisible()
        await expect(page.getByText("sample-failed", { exact: true })).toHaveCount(0)
        await kind.click()
        await page.getByRole("option", { name: "全部类型", exact: true }).click()
        await filter.click()
        await expect(page.getByRole("option")).toHaveText(["全部状态", "处理中", "已完成", "失败", "执行中", "待审批", "未解决的失败", "需人工处理"])
        await page.getByRole("option", { name: "失败", exact: true }).click()
        await expect(page.getByText("sample-needs_attention", { exact: true })).toBeVisible()
        await expect(page.getByText("sample-queued", { exact: true })).toHaveCount(0)
        await filter.click()
        await page.getByRole("option", { name: "已完成", exact: true }).click()
        await expect(page.getByText("sample-cancelled", { exact: true })).toBeVisible()
        await expect(page.getByText("sample-superseded", { exact: true })).toBeVisible()
        await filter.click()
        await page.getByRole("option", { name: "待审批", exact: true }).click()
        await expect(page.getByText("sample-awaiting_approval", { exact: true })).toBeVisible()
        await expect(page.getByTestId("task-summary")).toHaveCount(1)
        expect(requests).toEqual(expect.arrayContaining(["processing", "failed", "completed", "approval"]))
        await filter.click()
        const allRequest = page.waitForRequest(request => {
            const url = new URL(request.url())
            return url.pathname === "/api/tasks" && url.searchParams.get("include_total") === "true" && !url.searchParams.has("category")
        })
        await page.getByRole("option", { name: "全部状态", exact: true }).click()
        await allRequest
        await expect(page.getByText("sample-queued", { exact: true })).toBeVisible()
        await expect(page.getByText("sample-succeeded", { exact: true })).toBeVisible()
        await expect(page.getByText("sample-failed", { exact: true })).toBeVisible()
        await expect(page.getByTestId("task-summary")).toHaveCount(states.length)
        expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
        await page.screenshot({ path: testInfo.outputPath("task-categories.png") })
        await page.reload()
        await expect(filter).toHaveText("全部状态")

        let note: string | undefined
        const failure = { ...rows[9], failure_status: "processing", cleared_at: 1789705100 }
        await page.route("**/api/tasks**", async route => {
            const request = route.request()
            const url = new URL(request.url())
            if (url.pathname === `/api/tasks/${failure.id}/resolve-failure`) {
                expect(request.method()).toBe("POST")
                note = request.postDataJSON().note
                return route.fulfill({ json: { status: "resolved" } })
            }
            if (url.pathname === `/api/tasks/${failure.id}`) return route.fulfill({ json: failure })
            const items = url.searchParams.get("category") === "unresolved" && note === undefined ? [failure] : []
            return route.fulfill({ headers: { "X-Total-Count": String(items.length) }, json: items })
        })
        await page.goto("/tasks?category=unresolved")
        await expect(page.getByTestId("task-summary-state")).toContainText("处理中")
        await expect(page.getByRole("button", { name: "清除已结束任务" })).toHaveCount(0)
        await page.getByRole("button", { name: `任务 #${failure.id} 详情` }).click()
        await page.getByRole("button", { name: "标记为已解决" }).click()
        const dialog = page.getByRole("alertdialog")
        await expect(dialog.getByRole("button", { name: "取消" })).toBeFocused()
        await dialog.getByLabel("处理备注", { exact: false }).fill("  已核实服务正常  ")
        await expect(dialog).toBeInViewport({ ratio: 1 })
        expect(await dialog.evaluate(node => node.scrollWidth <= node.clientWidth)).toBe(true)
        await dialog.getByRole("button", { name: "标记为已解决" }).click()
        await expect(page.getByText("没有未解决的失败")).toBeVisible()
        expect(note).toBe("已核实服务正常")
    })
}

for (const language of ["zh", "en"]) for (const width of [320, 1280]) {
    test(`backup import and retry ${language} at ${width}px`, async ({ page }, testInfo) => {
        await page.setViewportSize({ width, height: 900 })
        await page.addInitScript(language => { localStorage.setItem("language", language); document.cookie = "releasetracker-csrf=fixture; path=/" }, language)
        const name = "releasetracker-1791000000000000000-deadbeef.zip"
        const items: Array<{ name: string; size: number; created_at: number }> = []
        let uploads = 0, restores = 0
        const errors: string[] = []
        page.on("pageerror", error => errors.push(error.message))
        await page.route(url => url.pathname.startsWith("/api/"), async route => {
            const req = route.request(), path = new URL(req.url()).pathname
            const send = (data: unknown, status = 200) => route.fulfill({ status, contentType: "application/json", body: JSON.stringify(data) })
            if (path === "/api/auth/me") return send({ id: 1, username: "fixture", is_admin: true })
            if (path === "/api/settings/security-keys") return send({ jwt_secret: { configured: true, fingerprint: "fixture", active_sessions: 1 }, encryption_key: { configured: true, fingerprint: "fixture", undecryptable_count: 0, inventory: { credentials_token: 0, credentials_secrets: 0, oauth_provider_client_secret: 0, deployment_environment_secrets: 0 } } })
            if (path === "/api/backups") return send({ items, interval_hours: 0, retention: 7, running: false, online_restore_available: true })
            if (path === "/api/backups/import") {
                expect(req.headers()["content-type"]).toBe("application/zip")
                expect(req.postDataBuffer()?.toString()).toBe("isolated-upload")
                uploads++
                if (uploads === 1) return send({ detail: "backup_newer_version", app_version: "2.0.0" }, 400)
                const item = { name, size: 15, created_at: 1791000000, app_version: "1.1.16", compatibility: "upgrade" }
                items.push(item)
                return send(item, 201)
            }
            if (path.endsWith("/restore-plan")) return send({ id: "plan", name, fingerprint: "fixture", expires_at: Date.now() / 1000 + 600, created_at: 1791000000, app_version: "1.1.16", compatibility: "upgrade", mutation_performed: false })
            if (path.endsWith("/restore")) restores++
            return send([])
        })
        await page.goto("/settings")
        await page.getByRole("main").getByRole("navigation").getByRole("button", { name: language === "zh" ? "实例备份" : "Instance backups", exact: true }).click()
        const label = language === "zh" ? "在线导入" : "Online import"
        const fileLabel = language === "zh" ? "备份 ZIP 文件" : "Backup ZIP file"
        const upload = page.getByRole("button", { name: label, exact: true })
        await expect(upload).toBeDisabled()
        await page.getByLabel(fileLabel, { exact: true }).setInputFiles({ name: "local.zip", mimeType: "application/zip", buffer: Buffer.from("isolated-upload") })
        const selected = page.getByText("local.zip", { exact: true })
        await expect(selected).toBeVisible()
        const verticalGap = await selected.evaluate(filename => {
            const submit = filename.closest("form")!.querySelector('button[type="submit"]')!
            return submit.getBoundingClientRect().top - filename.getBoundingClientRect().bottom
        })
        expect(verticalGap).toBeGreaterThanOrEqual(0)
        await upload.click()
        await expect(page.getByRole("alert")).toContainText(language === "zh" ? "请先升级" : "Upgrade ReleaseTracker")
        await expect(page.getByRole("alert")).toContainText("2.0.0")
        await upload.click()
        await expect(page.getByText(name, { exact: true })).toBeVisible()
        await expect(upload).toBeDisabled()
        expect(uploads).toBe(2)
        expect(restores).toBe(0)
        const restoreLabel = language === "zh" ? "在线恢复" : "Restore online"
        await expect(page.getByRole("button", { name: `${restoreLabel} ${name}`, exact: true })).toBeEnabled()
        await expect(page.getByText("ReleaseTracker 1.1.16", { exact: true })).toBeVisible()
        await expect(page.getByText(language === "zh" ? "恢复时自动迁移" : "Auto-migrate on restore")).toBeVisible()
        await expect(page.locator("form").getByRole("status")).toContainText("1.1.16")
        expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
        expect(errors).toEqual([])
        await page.getByLabel(fileLabel, { exact: true }).scrollIntoViewIfNeeded()
        await page.screenshot({ path: testInfo.outputPath("backup-import.png") })
        await page.getByRole("button", { name: `${restoreLabel} ${name}`, exact: true }).click()
        await expect(page.getByRole("alertdialog")).toContainText("1.1.16")
        await expect(page.getByRole("alertdialog")).toContainText(language === "zh" ? "已在副本上完成迁移" : "A copy was migrated and verified")
        expect(restores).toBe(0)
    })
}
