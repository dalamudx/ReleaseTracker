import {expect, test} from "@playwright/test"

for (const width of [1280, 1920, 390]) {
    for (const language of ["zh", "en"]) {
        test(`compact task summaries ${width}px ${language}`, async ({page}, testInfo) => {
            await page.setViewportSize({width, height: 900})
            await page.addInitScript(language => {
                document.cookie = "releasetracker-csrf=fixture-csrf; path=/"
                localStorage.setItem("language", language)
            }, language)
            const initial = ["retry_wait", "needs_attention", "succeeded"].map((state, i) => ({
                id: 17 + i, state, kind: i === 0 ? "fetch" : "deploy",
                target_label: i === 0 ? "affine-production-container-with-a-very-long-target-name" : `project-${i}`,
                attempts: i === 0 ? 2 : 1, max_retries: i === 0 ? 3 : 0, due_at: 1789705000, created_at: 1789704900, updated_at: 1789705000,
                error_code: i === 0 ? "upstream_timeout" : null, message: i === 0 ? "Registry request timed out" : i === 2 ? "Deployment ready" : null,
                target: {},
                version_changes: i === 2 ? [{ from_version: "registry.test:5000/project:2.7.3", to_version: "registry.test:5000/project:2.7.4" }] : undefined,
                result: i === 2 ? { phase: "completed", run_id: 479, health_check: { outcome: "healthy", update_duration_seconds: 1, elapsed_seconds: 87.5,
                    services: [{ service: "web", status: "healthy", method: "kubernetes_rollout" }] } } : {},
                triggers: [{ trigger_mode: "automatic" }], attempt_history: [{ id: 1, attempt: 1, state, started_at: 1789704902 }],
            }))
            const tasks = [...initial, { ...initial[1], id: 20, state: "queued", attempts: 0, target_label: "agent", error_code: "admission_evidence_unavailable",
                result: { admission_evidence_failures: 9, admission_reason: "ssh_authentication_or_connection_failed" } }]
            const errors: string[] = []
            page.on("pageerror", error => errors.push(error.message))
            await page.route(url => new URL(url).pathname.startsWith("/api/"), async route => {
                const path = new URL(route.request().url()).pathname
                const data = path === "/api/auth/me" ? {id: 1, username: "admin", is_admin: true} : path === "/api/tasks" ? tasks : tasks.find(task => path === `/api/tasks/${task.id}`) ?? {}
                await route.fulfill({status: 200, contentType: "application/json", body: JSON.stringify(data)})
            })
            await page.goto("/tasks")
            const rows = page.getByTestId("task-summary")
            await expect(rows).toHaveCount(4)
            const change = rows.nth(2).getByText("2.7.3 → 2.7.4", {exact: true})
            await expect(change).toBeVisible()
            expect(await change.evaluate(el => el.scrollWidth <= el.clientWidth + 1)).toBe(true)
            const check = rows.last().getByTestId("task-summary-time")
            await expect(check).toContainText(language === "zh" ? "下次检查" : "Next check")
            expect(await check.locator("time").evaluate(el => el.scrollWidth <= el.clientWidth + 1)).toBe(true)
            await expect(page.getByTestId("task-summary-note").last()).toContainText(/9 .*SSH/)
            await expect(page.getByTestId("task-summary-attempts")).toHaveCount(1)
            await expect(page.getByText("web", {exact: true})).toHaveCount(0)
            const placeholderFit = await page.locator("input[placeholder]").first().evaluate((input: HTMLInputElement) => {
                const style = getComputedStyle(input)
                const ctx = document.createElement("canvas").getContext("2d")!
                ctx.font = `${style.fontStyle} ${style.fontWeight} ${style.fontSize} ${style.fontFamily}`
                const available = input.clientWidth - parseFloat(style.paddingLeft) - parseFloat(style.paddingRight)
                return { text: input.placeholder, textWidth: ctx.measureText(input.placeholder).width, available }
            })
            expect(placeholderFit.text).not.toMatch(/\.\.\.|…/)
            expect(placeholderFit.textWidth).toBeLessThanOrEqual(placeholderFit.available)
            for (const row of await rows.all()) {
                await expect(row.getByRole("link")).toBeVisible()
                await expect(row.getByRole("button")).toBeVisible()
                const metrics = await row.evaluate(element => {
                    const selectors = ['a', '[data-testid="task-summary-state"]', '[data-testid="task-summary-time"]', 'button']
                    const boxes = selectors.map(selector => element.querySelector(selector)!.getBoundingClientRect())
                    return {height: element.getBoundingClientRect().height, centers: boxes.map(box => box.y + box.height / 2), boxes: boxes.map(box => ({left: box.left, right: box.right})), overflow: element.scrollWidth > element.clientWidth + 1}
                })
                expect(metrics.overflow).toBe(false)
                if (width >= 1280) {
                    expect(metrics.height).toBeLessThanOrEqual(36)
                    expect(Math.max(...metrics.centers) - Math.min(...metrics.centers)).toBeLessThan(2)
                    for (let i = 1; i < metrics.boxes.length; i++) expect(metrics.boxes[i].left).toBeGreaterThanOrEqual(metrics.boxes[i-1].right)
                }
            }
            expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
            await page.screenshot({path: testInfo.outputPath(`rt-tasks-${width}-${language}.png`)})
            await expect(page.getByTestId("task-summary-note").first()).toHaveText("Registry request timed out")
            await rows.nth(2).getByRole("button").click()
            await expect(page.getByText("registry.test:5000/project:2.7.3", {exact: true})).toBeVisible()
            await expect(page.getByText("registry.test:5000/project:2.7.4", {exact: true})).toBeVisible()
            await expect(page.getByText("#479", {exact: true})).toBeVisible()
            await expect(page.getByText("Deployment ready", {exact: true})).toHaveCount(0)
            const update = await page.getByText(language === "zh" ? "更新耗时 1 秒" : "Update 1s", {exact: true}).boundingBox()
            const wait = await page.getByText(language === "zh" ? "就绪等待 88 秒" : "Readiness 88s", {exact: true}).boundingBox()
            expect(update!.y).toBe(wait!.y)
            await expect(page.locator("details summary")).not.toContainText("(1)")
            expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
            await rows.first().getByRole("button").click()
            await expect(page.getByText("Registry request timed out", {exact: true})).toHaveCount(1)
            await expect(page.getByText("Registry request timed out", {exact: true})).toBeVisible()
            expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
            expect(errors).toEqual([])
        })
    }
}
