import { expect, test } from "@playwright/test"

for (const width of [1280, 390]) test(`explicit read-only recheck keeps original outcome at ${width}px`, async ({ page }, testInfo) => {
  await page.setViewportSize({ width, height: 900 })
  await page.addInitScript(() => { document.cookie = "releasetracker-csrf=fixture-csrf; path=/"; localStorage.setItem("language", localStorage.getItem("language") ?? "en") })
  const errors: string[] = []
  page.on("pageerror", error => errors.push(error.message))
  const writes: string[] = []
  let latest: { outcome: string; services?: { service: string; status: string; method: string; message: string }[] } | undefined
  const task = () => ({ id: 71, kind: "deploy", state: "failed", target_label: "service-a", attempts: 1, max_retries: 0, due_at: 1789705000, created_at: 1789704900, updated_at: 1789705000, result: { phase: "completed", health_check: { outcome: "timeout" } }, target: {}, attempt_history: [], triggers: [] })
  const executor = { id: 1, name: "service-a executor", deployment_environment_type: "docker", enabled: true, update_mode: "manual", target_ref: { mode: "container", container_name: "service-a" }, status: { last_result: "failed" } }
  await page.route(url => url.pathname.startsWith("/api/"), async route => {
    const path = new URL(route.request().url()).pathname
    let data: unknown = { items: [], total: 0 }
    let status = 200
    if (route.request().method() !== "GET") writes.push(`${route.request().method()} ${path}`)
    if (path === "/api/auth/me") data = { id: 1, username: "fixture-admin", is_admin: true }
    if (path === "/api/tasks") data = latest ? [task(), { ...task(), id: 72, kind: "recover", state: "running", result: { phase: "health_checking", readiness_recheck: true, health_check: latest } }] : [task()]
    if (path === "/api/tasks/71") data = task()
    if (path === "/api/tasks/71/recheck") { latest = { outcome: "pending" }; status = 202; data = { task_id: 72, status: "queued" } }
    if (path === "/api/settings") data = []
    if (path === "/api/executors") data = { items: [executor], total: 1 }
    if (path === "/api/executors/1") data = executor
    if (path.endsWith("/history")) data = { items: [{ id: 101, executor_id: 1, status: latest?.outcome === "healthy" ? "success" : "failed", started_at: "2026-09-19T12:00:00Z", finished_at: "2026-09-19T12:00:12Z", from_version: "registry.example.test/team/service-a:1.2.0", to_version: "registry.example.test/team/service-a:1.2.0", diagnostics: { initial_readiness_failure: { outcome: "timeout" }, health_check: latest?.outcome === "healthy" ? latest : { outcome: "timeout" }, health_recheck: latest, health_rechecks: [latest] } }], total: 1 }
    await route.fulfill({ status, contentType: "application/json", body: JSON.stringify(data) })
  })
  await page.goto("/tasks")
  await page.getByRole("button", { name: /71/ }).click()
  expect(writes).toEqual([])
  await expect(page.getByText("Does not redeploy", { exact: true })).toBeVisible()
  await page.getByRole("button", { name: "Recheck readiness", exact: true }).click()
  await expect(page.getByText("Readiness recheck for “service-a” queued.", { exact: true })).toBeVisible()
  expect(writes).toEqual(["POST /api/tasks/71/recheck"])
  await expect(page.getByText("Latest readiness recheck: Waiting for readiness")).toBeVisible()
  await expect(page.getByTestId("task-summary-state")).toHaveText(["Failed", "Waiting for readiness"])
  await expect(page.getByText("Readiness: Timed out", { exact: true })).toBeVisible()
  // The original task remains unchanged; the backend deduplicates repeat requests.
  await expect(page.getByRole("button", { name: "Recheck readiness", exact: true })).toHaveCount(1)
  latest = { outcome: "healthy", services: [{ service: "jenkins-agent", status: "healthy", method: "runtime_state", message: "Running; no healthcheck configured" }] }
  await page.goto("/executors")
  await page.getByRole("button", { name: "View execution history", exact: true }).click()
  const dialog = page.getByRole("dialog")
  const row = dialog.getByTestId("executor-history-item")
  await expect(row.getByText("Success", { exact: true })).toBeVisible()
  await expect(row.getByText("Initial check: Timed out", { exact: true })).toBeVisible()
  await expect(row.getByText("Latest readiness recheck: Running", { exact: true })).toBeVisible()
  await expect(row.getByText("Does not redeploy")).toHaveCount(0)
  await expect(row.getByText("jenkins-agent")).toHaveCount(1)
  await expect(row.getByText("Running", { exact: true })).toBeVisible()
  await expect(row.getByText("No health check configured")).toBeVisible()
  expect(await row.evaluate(el => el.scrollWidth <= el.clientWidth + 1)).toBe(true)
  expect(await dialog.evaluate(el => el.scrollWidth <= el.clientWidth + 1)).toBe(true)
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
  await page.screenshot({ path: testInfo.outputPath("readiness-recheck.png") })
  await page.evaluate(() => localStorage.setItem("language", "zh"))
  await page.reload()
  await page.getByRole("button", { name: "查看执行历史", exact: true }).click()
  await expect(row.getByText("jenkins-agent")).toHaveCount(1)
  await expect(row.getByText("运行中", { exact: true })).toBeVisible()
  await expect(row.getByText("未配置健康检查")).toBeVisible()
  await expect(row).not.toContainText(/重新部署|Running|healthcheck|运行状态/)
  expect(await row.evaluate(el => el.scrollWidth <= el.clientWidth + 1)).toBe(true)
  await page.screenshot({ path: testInfo.outputPath("readiness-recheck-zh.png") })
  expect(writes).toEqual(["POST /api/tasks/71/recheck"])
  expect(errors).toEqual([])
})

for (const language of ["en", "zh"]) test(`incomplete Helm evidence is explained once in ${language}`, async ({ page }) => {
  await page.setViewportSize({ width: language === "zh" ? 390 : 1280, height: 900 })
  await page.addInitScript(() => { document.cookie = "releasetracker-csrf=fixture-csrf; path=/"; localStorage.setItem("language", localStorage.getItem("language") ?? "en") })
  await page.addInitScript(lang => localStorage.setItem("language", lang), language)
  const message = "Helm deployment evidence incomplete"
  const task = { id: 72, kind: "recover", state: "needs_attention", target_label: "chart", attempts: 1, max_retries: 0, due_at: 1789705000, created_at: 1789704900, updated_at: 1789705000, error_code: "readiness_unsupported", message, result: { phase: "completed", readiness_recheck: true, health_check: { outcome: "unsupported", message, services: [] } }, target: {}, attempt_history: [], triggers: [] }
  await page.route(url => url.pathname.startsWith("/api/"), async route => {
    const path = new URL(route.request().url()).pathname
    expect(route.request().method()).toBe("GET")
    const json = path === "/api/auth/me" ? { id: 1, username: "fixture-admin", is_admin: true }
      : path === "/api/tasks" ? [task] : path === "/api/tasks/72" ? task : path === "/api/settings" ? [] : { items: [], total: 0 }
    await route.fulfill({ json })
  })
  await page.goto("/tasks")
  const reason = language === "zh" ? "请人工核对发布历史" : "Check the release history manually"
  await expect(page.getByTestId("task-summary-note")).toContainText(reason)
  await page.getByRole("button", { name: /72/ }).click()
  await expect(page.getByText(reason)).toBeVisible()
  await expect(page.getByText(message, { exact: true })).toHaveCount(0)
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
})
