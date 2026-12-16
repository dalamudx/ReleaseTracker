import { expect, test } from "@playwright/test"

for (const width of [1280, 390]) {
    test(`clear finished tasks and consistent navigation at ${width}px`, async ({ page }) => {
        await page.setViewportSize({width, height: 900})
        await page.addInitScript(() => {
            document.cookie = "releasetracker-csrf=fixture-csrf; path=/"
            localStorage.setItem("language", "zh")
        })
        const errors: string[] = []
        page.on("pageerror", error => errors.push(error.message))
        const base = {kind: "fetch", attempts: 1, max_retries: 3, due_at: 1789705000, created_at: 1789704900, updated_at: 1789705000, error_code: null, result: {}, target: {}}
        const active = {...base, id: 21, state: "running", target_label: "active-job"}
        const attention = {...base, id: 22, state: "needs_attention", kind: "deploy", target_label: "protected-job"}
        const done = {...base, id: 20, state: "failed", target_label: "finished-job"}
        let cleared = false
        await page.route(url => new URL(url).pathname.startsWith("/api/"), async route => {
            const path = new URL(route.request().url()).pathname
            let data: unknown = {}
            if (path === "/api/auth/me") data = {id: 1, username: "e2e-admin", is_admin: true}
            if (path === "/api/tasks/clear") {cleared = true; data = {cleared: 1}}
            if (path === "/api/tasks") data = cleared ? [active, attention] : [done, active, attention]
            await route.fulfill({status: 200, contentType: "application/json", body: JSON.stringify(data)})
        })
        await page.goto("/tasks")
        await expect(page.locator('header [aria-current="page"]')).toHaveText("任务队列")
        if (width < 768) await page.locator('[data-sidebar="trigger"]').click()
        const sidebar = page.locator('[data-slot="sidebar"]')
        const taskLink = sidebar.getByRole("link", {name: "任务队列", exact: true})
        await expect(taskLink).toHaveAttribute("aria-current", "page")
        await expect(sidebar.getByRole("link", {name: "Webhook", exact: true})).toBeVisible()
        await taskLink.click()
        if (width < 768) await expect(page.locator('[data-mobile="true"]')).not.toBeVisible()
        await page.getByRole("button", {name: "清除已结束任务", exact: true}).click()
        await expect(page.getByRole("alertdialog")).toBeVisible()
        expect(cleared).toBe(false)
        await page.getByRole("button", {name: "取消", exact: true}).click()
        expect(cleared).toBe(false)
        await page.getByRole("button", {name: "清除已结束任务", exact: true}).click()
        await page.getByRole("button", {name: "确认清除", exact: true}).click()
        await expect(page.getByText("finished-job", {exact: true})).toHaveCount(0)
        await expect(page.getByText("active-job", {exact: true})).toBeVisible()
        await expect(page.getByText("protected-job", {exact: true})).toBeVisible()
        await page.getByRole("button", {name: "任务动态", exact: true}).click()
        const popover = page.locator('[data-slot="popover-content"]')
        await expect(popover.getByText("finished-job", {exact: true})).toHaveCount(0)
        await expect(popover.getByText("protected-job", {exact: true})).toBeVisible()
        await expect(popover.getByText("active-job", {exact: true})).toHaveCount(0)
        expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
        expect(errors).toEqual([])
    })

    test(`header task popover interaction at ${width}px`, async ({ page }) => {
        await page.setViewportSize({ width, height: 900 })
        await page.addInitScript(() => document.cookie = "releasetracker-csrf=fixture-csrf; path=/")
        const errors: string[] = []
        page.on("pageerror", error => errors.push(error.message))
        const task = { id: 18, kind: "deploy", state: "running", target_label: "header-smoke", attempts: 1, max_retries: 3, due_at: 1789705000, created_at: 1789704900, updated_at: 1789705000, error_code: null, result: {}, target: { tracker_name: "header-smoke" }, attempt_history: [], triggers: [{ trigger_mode: "webhook", created_at: 1789704900 }] }
        await page.route(url => new URL(url).pathname.startsWith("/api/"), async route => {
            const path = new URL(route.request().url()).pathname
            let data: unknown = {}
            if (path === "/api/auth/me") data = { id: 1, username: "e2e-admin", is_admin: true }
            if (path === "/api/tasks") data = [task]
            if (path === "/api/trackers") data = { items: [], total: 0 }
            if (path === "/api/releases/latest") data = []
            if (path === "/api/stats") data = { total_trackers: 0, total_releases: 0, recent_releases: 0, latest_update: null }
            await route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify(data) })
        })
        await page.goto("/")
        const bellBtn = page.getByRole("button", { name: /^(任务动态|Task notifications)$/ })
        await expect(bellBtn).toBeVisible()
        await bellBtn.click()
        await expect(page.getByText("header-smoke")).toBeVisible()
        await page.getByRole("link", { name: /^(查看全部任务|View all tasks)/ }).click()
        await expect(page).toHaveURL(/\/tasks$/)
        expect(errors).toEqual([])
    })

    test(`task queue receipt and cancellation at ${width}px`, async ({ page }) => {
        await page.setViewportSize({ width, height: 900 })
        await page.addInitScript(() => document.cookie = "releasetracker-csrf=fixture-csrf; path=/")
        const errors: string[] = []
        page.on("pageerror", error => errors.push(error.message))
        const task = { id: 17, kind: "fetch", state: "retry_wait", target_label: "queue-smoke", attempts: 1, max_retries: 3, due_at: 1789705000, created_at: 1789704900, updated_at: 1789705000, error_code: "upstream_timeout", result: { source_fetch_run_ids: { "2": 88 } }, target: { tracker_name: "queue-smoke" }, attempt_history: [], triggers: [{ trigger_mode: "webhook", created_at: 1789704900 }] }
        let cancelled = false
        await page.route(url => new URL(url).pathname.startsWith("/api/"), async route => {
            const path = new URL(route.request().url()).pathname
            let data: unknown = {}
            if (path === "/api/auth/me") data = { id: 1, username: "e2e-admin", is_admin: true }
            if (path === "/api/tasks") data = [task]
            if (path === "/api/tasks/17") data = task
            if (path === "/api/tasks/17/cancel") { task.state = "cancelled"; cancelled = true; data = { status: "cancelled" } }
            await route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify(data) })
        })
        await page.goto("/tasks")
        await expect(page.getByText("queue-smoke")).toBeVisible()
        await page.getByRole("button", { name: /17/ }).click()
        await page.locator("summary").filter({ hasText: /执行历程|Attempts/ }).click()
        await expect(page.getByText(/88/)).toBeVisible()
        await page.getByRole("button", { name: /^(Cancel|取消)$/ }).click()
        await expect.poll(() => cancelled).toBe(true)
        await expect(page.getByRole("button", { name: /^(Cancel|取消)$/ })).toHaveCount(0)
        expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true)
        expect(errors).toEqual([])
    })

    test(`fetch failure shows one reason and keeps technical details on demand at ${width}px`, async ({ page }) => {
        await page.setViewportSize({ width, height: 900 })
        await page.addInitScript(() => {
            document.cookie = "releasetracker-csrf=fixture-csrf; path=/"
            localStorage.setItem("language", "zh")
        })
        const message = "Could not resolve to a Repository with the name 'cli/cli1'."
        const code = "github_repository_not_found"
        const result = { source_fetch_run_ids: { "33": 262 }, source_failures: [
            { source_id: 33, source_key: "source-1", code, upstream: { status: 200, code: "NOT_FOUND", message } },
        ] }
        const task = { id: 231, kind: "fetch", state: "failed", target_label: "cli/cli1", attempts: 1, max_retries: 3,
            due_at: 1789705000, created_at: 1789704900, updated_at: 1789705000, error_code: code, result, target: {},
            attempt_history: [{ id: 1, attempt: 1, state: "failed", started_at: 1789704900, error_code: code, result }] }
        await page.route(url => url.pathname.startsWith("/api/"), async route => {
            const path = new URL(route.request().url()).pathname
            const json = path === "/api/auth/me" ? { id: 1, username: "admin", is_admin: true }
                : path === "/api/tasks" ? [task] : path === "/api/tasks/231" ? task : {}
            await route.fulfill({ json })
        })
        await page.goto("/tasks?task=231")
        await expect(page.getByText(message, { exact: true })).toBeVisible()
        await expect(page.getByText(/GitHub 找不到该仓库|github_repository_not_found|source-1/)).toHaveCount(0)
        const metadata = page.getByText(/HTTP 200 · NOT_FOUND/)
        await expect(metadata).toBeHidden()
        await page.locator("summary").filter({ hasText: "执行历程" }).click()
        await expect(metadata).toBeVisible()
        await expect(page.getByText(/抓取运行 #262/)).toBeVisible()
        await expect(page.getByText(message, { exact: true })).toHaveCount(1)
        expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
    })

    test(`rechecked deployment stays compact until expanded at ${width}px`, async ({ page }) => {
        await page.setViewportSize({ width, height: 900 })
        await page.addInitScript(() => {
            document.cookie = "releasetracker-csrf=fixture-csrf; path=/"
            localStorage.setItem("language", "zh")
        })
        const ready = {
            elapsed_seconds: 6,
            outcome: "healthy",
            services: [{ service: "jenkins-agent", status: "healthy", method: "runtime_state", message: "Running; no healthcheck configured" }],
        }
        const task = {
            id: 227,
            kind: "deploy",
            state: "succeeded",
            target_label: "demo-jenkins-agent-docker",
            attempts: 1,
            max_retries: 0,
            due_at: 1789705000,
            created_at: 1789704900,
            updated_at: 1789705000,
            error_code: null,
            message: "Deployment ready after recheck",
            result: {
                phase: "completed",
                run_id: 40,
                initial_readiness_failure: { elapsed_seconds: 30, outcome: "timeout" },
                health_check: ready,
                health_recheck: ready,
            },
            target: {},
            attempt_history: [{ id: 1, attempt: 1, state: "succeeded", started_at: 1789704902, finished_at: 1789705000 }],
            triggers: [{ trigger_mode: "manual", created_at: 1789704900 }],
        }
        await page.route(url => url.pathname.startsWith("/api/"), async route => {
            const path = new URL(route.request().url()).pathname
            const json = path === "/api/auth/me" ? { id: 1, username: "admin", is_admin: true }
                : path === "/api/tasks" ? [task] : path === "/api/tasks/227" ? task : {}
            await route.fulfill({ json })
        })
        await page.goto("/tasks")
        await expect(page.getByText("demo-jenkins-agent-docker")).toBeVisible()
        await expect(page.getByTestId("task-summary-attempts")).toHaveCount(0)
        await expect(page.getByTestId("task-summary-note")).toHaveText("初次检查：等待超时 · 最近核验：已就绪")
        await expect(page.getByText("jenkins-agent", { exact: true })).toHaveCount(0)
        await expect(page.getByText("未配置健康检查")).toHaveCount(0)
        await expect(page.getByText("就绪等待 30 秒")).toHaveCount(0)
        await page.getByRole("button", { name: /227/ }).click()
        await expect(page.getByTestId("task-summary-note")).toHaveCount(0)
        await expect(page.getByText("最近核验: 已就绪")).toBeVisible()
        await expect(page.getByText("初次检查: 等待超时")).toBeVisible()
        await expect(page.getByText("jenkins-agent", { exact: true })).toBeVisible()
        await expect(page.getByText("未配置健康检查")).toBeVisible()
        await expect(page.getByText("就绪等待 30 秒")).toBeVisible()
        const execution = page.getByRole("heading", { name: "执行信息" })
        await expect(execution).toBeVisible()
        await expect(page.getByText("#40", { exact: true })).toBeVisible()
        const left = (await execution.boundingBox())!
        const right = (await page.getByText("最近核验: 已就绪").boundingBox())!
        if (width >= 1000) {
            expect(Math.abs(left.y - right.y)).toBeLessThan(8)
            expect(right.x - left.x).toBeGreaterThan(300)
        } else {
            expect(right.y).toBeLessThan(left.y)
        }
        const history = page.locator("details").filter({ hasText: "执行历程" })
        await expect(page.getByText("Deployment ready after recheck", { exact: true })).toHaveCount(0)
        await expect(history.locator("ol")).toBeHidden()
        await history.locator("summary").click()
        await expect(history.locator("ol")).toBeVisible()
        expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
    })

    test(`review and approve a deployment plan at ${width}px`, async ({ page }) => {
        await page.setViewportSize({ width, height: 900 })
        await page.addInitScript(() => {
            document.cookie = "releasetracker-csrf=fixture-csrf; path=/"
            localStorage.setItem("language", "zh")
        })
        const errors: string[] = []
        page.on("pageerror", error => errors.push(error.message))
        const task = {
            id: 42,
            kind: "deploy",
            state: "queued",
            approval_pending: true,
            target_label: "sample-api deployment",
            attempts: 0,
            max_retries: 3,
            due_at: 1789705000,
            created_at: 1789704900,
            updated_at: 1789705000,
            error_code: null,
            message: null,
            result: {},
            target: { executor_id: 7 },
            attempt_history: [],
            triggers: [{ trigger_mode: "manual", created_at: 1789704900 }],
        }
        const plan = {
            id: 77,
            task_id: 42,
            fingerprint: "sample-plan-fingerprint",
            state: "pending",
            reason: "marker_missing",
            expires_at: 1789706800,
            summary: {
                target_label: "sample-api deployment",
                identity_key: "sample-runtime/sample-api",
                configuration_fingerprint: "sample-config-fingerprint",
                recovery_scope: "container_config",
                includes_application_data: false,
                automatic_rollback: false,
                source_count: 1,
                configuration_diff: { scope: "container_config", lines: [{ operation: "+", path: "image", value: `nginx@sha256:${"a".repeat(64)}`, redacted: false }], truncated: false },
            },
        }
        let approvalRequest: Record<string, unknown> | null = null
        await page.route(url => new URL(url).pathname.startsWith("/api/"), async route => {
            const path = new URL(route.request().url()).pathname
            let data: unknown = {}
            if (path === "/api/auth/me") data = { id: 1, username: "e2e-admin", is_admin: true }
            if (path === "/api/tasks") data = [task]
            if (path === "/api/tasks/42") data = task
            if (path === "/api/tasks/42/deployment-plan") data = plan
            if (path === "/api/tasks/42/approve") {
                approvalRequest = route.request().postDataJSON() as Record<string, unknown>
                task.approval_pending = false
                data = { task_id: 42, plan_id: 77, status: "queued" }
            }
            await route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify(data) })
        })
        await page.goto("/tasks")
        await expect(page.getByText("sample-api deployment", { exact: true })).toBeVisible()
        await page.getByRole("button", { name: "任务 #42 详情", exact: true }).click()
        await expect(page.getByRole("heading", { name: "缺少纳管标记" })).toBeVisible()
        const execution = (await page.getByRole("heading", { name: "执行信息" }).boundingBox())!
        const approval = (await page.getByRole("heading", { name: "缺少纳管标记" }).boundingBox())!
        const diff = (await page.getByTestId("deployment-configuration-diff").boundingBox())!
        expect(diff.y).toBeGreaterThan(Math.max(execution.y, approval.y))
        expect(diff.width).toBeGreaterThanOrEqual(execution.width)
        if (width >= 1000) expect(approval.x).toBeGreaterThan(execution.x + execution.width)
        else expect(approval.y).toBeLessThan(execution.y)
        await expect(page.getByText("恢复范围：容器配置。", { exact: true })).toBeVisible()
        await expect(page.getByText("不含应用数据，不自动回滚。", { exact: true })).toBeVisible()
        const identity = page.getByText("运行时身份：sample-runtime/sample-api", { exact: true })
        await expect(identity).toBeHidden()
        await page.getByText("计划详情", { exact: true }).click()
        await expect(identity).toBeVisible()
        await page.getByRole("button", { name: "确认并继续部署", exact: true }).click()
        await expect.poll(() => approvalRequest).toMatchObject({
            plan_id: 77,
            fingerprint: "sample-plan-fingerprint",
            plan_reviewed: true,
        })
        await expect(page.getByRole("heading", { name: "缺少纳管标记" })).toHaveCount(0)
        expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true)
        expect(errors).toEqual([])
    })

    test(`surfaces stale and ownership-conflict approval responses at ${width}px`, async ({ page }) => {
        await page.setViewportSize({ width, height: 900 })
        await page.addInitScript(() => {
            document.cookie = "releasetracker-csrf=fixture-csrf; path=/"
            localStorage.setItem("language", "zh")
        })
        const tasks = [
            { id: 43, kind: "deploy", state: "queued", approval_pending: true, target_label: "conflict-target", attempts: 0, max_retries: 3, due_at: 1789705000, created_at: 1789704900, updated_at: 1789705000, error_code: null, message: null, result: {}, target: {}, attempt_history: [], triggers: [] },
            { id: 44, kind: "deploy", state: "queued", approval_pending: true, target_label: "expired-target", attempts: 0, max_retries: 3, due_at: 1789705000, created_at: 1789704900, updated_at: 1789705000, error_code: null, message: null, result: {}, target: {}, attempt_history: [], triggers: [] },
        ]
        const plans = {
            43: { id: 78, task_id: 43, fingerprint: "conflict-fingerprint", state: "pending", reason: "marker_missing", expires_at: 1789706800, summary: { target_label: "conflict-target", identity_key: "runtime/conflict", recovery_scope: "container_config" } },
            44: { id: 79, task_id: 44, fingerprint: "expired-fingerprint", state: "pending", reason: "marker_missing", expires_at: 1789706800, summary: { target_label: "expired-target", identity_key: "runtime/expired", recovery_scope: "container_config" } },
        }
        const errors: string[] = []
        page.on("pageerror", error => errors.push(error.message))
        await page.route(url => new URL(url).pathname.startsWith("/api/"), async route => {
            const path = new URL(route.request().url()).pathname
            let data: unknown = {}
            let status = 200
            if (path === "/api/auth/me") data = { id: 1, username: "e2e-admin", is_admin: true }
            if (path === "/api/tasks") data = tasks
            if (path === "/api/tasks/43") data = tasks[0]
            if (path === "/api/tasks/44") data = tasks[1]
            if (path === "/api/tasks/43/deployment-plan") data = plans[43]
            if (path === "/api/tasks/44/deployment-plan") data = plans[44]
            if (path === "/api/tasks/43/approve") { status = 409; data = { detail: "target_already_owned" } }
            if (path === "/api/tasks/44/approve") { status = 409; data = { detail: "approval_stale_or_blocked" } }
            await route.fulfill({ status, contentType: "application/json", body: JSON.stringify(data) })
        })
        await page.goto("/tasks")
        await page.getByRole("button", { name: "任务 #43 详情", exact: true }).click()
        await page.getByRole("button", { name: "确认并继续部署", exact: true }).click()
        await expect(page.getByRole("alert").filter({ hasText: "目标已被其他执行器占用。" })).toBeVisible()
        await page.getByRole("button", { name: "任务 #43 详情", exact: true }).click()
        await page.getByRole("button", { name: "任务 #44 详情", exact: true }).click()
        await page.getByRole("button", { name: "确认并继续部署", exact: true }).click()
        await expect(page.getByRole("alert").filter({ hasText: "计划已失效，请刷新后重新审批。" })).toBeVisible()
        expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true)
        expect(errors).toEqual([])
    })
}
