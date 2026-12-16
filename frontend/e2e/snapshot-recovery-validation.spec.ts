import { expect, test } from "@playwright/test"

for (const language of ["zh", "en"]) for (const width of [1280, 390]) {
  test(`snapshot recovery configuration validation ${language} ${width}`, async ({ page }) => {
    await page.setViewportSize({ width, height: 1100 })
    await page.addInitScript(language => {
      document.cookie = "releasetracker-csrf=fixture-csrf; path=/"
      localStorage.setItem("language", language)
    }, language)
    const executor = {
      id: 1, name: "isolated-nginx-fixture", deployment_environment_type: "docker", deployment_environment_id: 1,
      tracker_name: "isolated-source", enabled: true, update_mode: "manual",
      image_selection_mode: "replace_tag_on_current_image", image_reference_mode: "tag",
      target_ref: { mode: "container", container_name: "isolated-nginx" },
      status: { last_result: "success", last_version: "nginx:1.27" },
    }
    let previewValid = false
    let previewRequests = 0
    const mutations: string[] = []
    const errors: string[] = []
    page.on("pageerror", error => errors.push(error.message))
    await page.route(url => url.pathname.startsWith("/api/"), route => {
      const path = new URL(route.request().url()).pathname
      const send = (data: unknown) => route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify(data) })
      if (path === "/api/auth/me") return send({ id: 1, username: "fixture-admin", is_admin: true })
      if (path === "/api/tasks" || path === "/api/settings") return send([])
      if (path === "/api/executors") return send({ items: [executor], total: 1 })
      if (path === "/api/executors/1") return send({ ...executor, latest_run: null })
      if (path === "/api/executors/1/snapshots") return send({ items: [{
        id: 42, executor_id: 1, run_id: null, deployment_environment_type: "docker", trigger: "manual",
        image_at_capture: "nginx:1.26", created_at: "2026-09-19T00:00:00Z",
        unredacted_persisted: true, integrity_status: "verified", locked: false, schema_version: 1,
      }], total: 1, page: 1, page_size: 10, snapshot_retention_cap: 10, latest_snapshot_id: 42 })
      if (path === "/api/executors/1/rollback/preview") {
        previewRequests++
        expect(route.request().method()).toBe("POST")
        expect(route.request().postDataJSON()).toEqual({ snapshot_id: 42, include_diff: true })
        return send({ snapshot_id: 42, image_at_capture: "nginx:1.26", mutation_performed: false,
          integrity_status: previewValid ? "verified" : "invalid", snapshot_valid: previewValid,
          validation_error: previewValid ? null : "snapshot.create_config must be a non-empty dict",
          configuration_diff: previewValid ? { scope: "container_configuration", truncated: false, current_missing: false, review_fingerprint: "reviewed-runtime-state", lines: [
            { operation: "-", path: "/create_config/image", value: '"nginx:1.27"', redacted: false },
            { operation: "+", path: "/create_config/image", value: '"nginx:1.26"', redacted: false },
            { operation: "-", path: "/create_config/environment/PASSWORD", value: "***REDACTED***", redacted: true },
            { operation: "+", path: "/create_config/environment/PASSWORD", value: "***REDACTED***", redacted: true },
          ] } : null })
      }
      if (route.request().method() !== "GET") mutations.push(path)
      return send({ items: [], total: 0 })
    })
    await page.goto("/executors")
    const row = page.getByTestId("executor-row")
    await row.getByRole("button", { name: language === "zh" ? "查看执行历史" : "View execution history", exact: true }).click()
    await page.getByRole("tab", { name: language === "zh" ? "快照" : "Snapshots", exact: true }).click()
    const item = page.getByTestId("executor-snapshot-item")
    await expect(item.getByText(language === "zh" ? "存储数据校验通过" : "Stored data verified", { exact: true })).toBeVisible()
    await expect(page.getByText(/分享前|before sharing/i)).toHaveCount(0)
    await item.getByRole("button", { name: language === "zh" ? "回滚" : "Rollback", exact: true }).click()
    const dialog = page.getByRole("alertdialog")
    await expect(dialog.getByRole("alert")).toContainText("snapshot.create_config")
    await dialog.getByLabel(language === "zh" ? "输入执行器名称以确认" : "Type the executor name to confirm").fill(executor.name)
    const confirm = page.getByTestId("executor-rollback-confirm")
    await expect(confirm).toBeDisabled()
    await expect(dialog).toContainText(language === "zh" ? "仅恢复受支持的配置项" : "supported by snapshot recovery")
    previewValid = true
    await dialog.getByRole("button", { name: language === "zh" ? "重新校验" : "Recheck snapshot", exact: true }).click()
    await expect(confirm).toBeEnabled()
    const diff = page.getByTestId("recovery-configuration-diff")
    await expect(diff).toContainText("nginx:1.27")
    await expect(diff).toContainText("nginx:1.26")
    await expect(diff).toContainText(language === "zh" ? "敏感值已隐藏" : "Sensitive value hidden")
    await expect(diff.locator("li")).toHaveCount(4)
    await expect(diff.locator("li").first()).toContainText("-")
    await expect(diff.locator("li").nth(1)).toContainText("+")
    await expect(dialog).toContainText(language === "zh" ? "以上配置差异" : "configuration changes above")
    expect(await dialog.evaluate(element => element.scrollWidth <= element.clientWidth)).toBe(true)
    expect(previewRequests).toBe(2)
    expect(mutations).toEqual([])
    expect(errors).toEqual([])
    await dialog.getByRole("button", { name: language === "zh" ? "取消" : "Cancel", exact: true }).click()
    await expect(dialog).not.toBeVisible()
  })
}

for (const scope of ["container_images", "workload_spec", "ssh_services"]) {
  test(`manual snapshot and reviewed ${scope} recovery`, async ({ page }) => {
    const ssh = scope === "ssh_services"
    const name = "isolated-snapshot-proxy"
    const note = "Maintenance window · 变更前"
    const snapshot = {
      id: 43, trigger: "manual", created_at: "2026-09-19T00:00:00Z", integrity_status: "verified", locked: false,
      recovery_scope: ssh ? "ssh_services" : "workload_spec", note, services: { proxy: "nginx:1.26" },
      image_digests: { proxy: `sha256:${"a".repeat(64)}` }, recovery_task_id: 52,
    }
    const executor = {
      id: 1, name, deployment_environment_type: ssh ? "ssh" : "kubernetes", deployment_environment_id: 1,
      tracker_name: "isolated-source", enabled: true, update_mode: "manual",
      target_ref: ssh ? { mode: "ssh_compose", project: "proxy", working_dir: "/test" }
        : { mode: "kubernetes_workload", namespace: "test", kind: "Deployment", name: "proxy" },
    }
    const writes: unknown[] = []
    const previews: unknown[] = []
    await page.setViewportSize({ width: scope === "workload_spec" ? 390 : 1280, height: 900 })
    await page.addInitScript(() => {
      document.cookie = "releasetracker-csrf=fixture-csrf; path=/"
      localStorage.setItem("language", "en")
    })
    await page.route(url => url.pathname.startsWith("/api/"), route => {
      const request = route.request()
      const path = new URL(request.url()).pathname
      const send = (json: unknown) => route.fulfill({ json })
      if (path === "/api/auth/me") return send({ id: 1, username: "fixture-admin", is_admin: true })
      if (path === "/api/tasks" || path === "/api/settings") return send([])
      if (path === "/api/executors") return send({ items: [executor], total: 1 })
      if (path === "/api/executors/1") return send({ ...executor, latest_run: null })
      if (path === "/api/executors/1/rollback/preview") {
        const body = request.postDataJSON()
        previews.push(body)
        const reviewed = body.recovery_scope ?? "ssh_services"
        return send({ snapshot_id: 43, mutation_performed: false, integrity_status: "verified", snapshot_valid: true,
          configuration_diff: { scope: reviewed, truncated: false, current_missing: false, review_fingerprint: `review-${reviewed}`, lines: [] } })
      }
      if (request.method() !== "GET") writes.push([request.method(), path, request.postDataJSON()])
      if (path === "/api/executors/1/snapshots") {
        if (request.method() === "POST") return send({ id: 43 })
        return send({ items: writes.length ? [snapshot] : [], total: writes.length ? 1 : 0, page: 1, page_size: 10 })
      }
      if (path === "/api/executors/1/snapshots/43") return send({ ...snapshot, snapshot_data: { password: "HIDDEN_FIXTURE" } })
      if (path === "/api/executors/1/rollback") return send({ task_id: 53, status: "queued" })
      return send({ items: [], total: 0 })
    })
    await page.goto("/executors")
    await page.getByTestId("executor-row").getByRole("button", { name: "View execution history" }).click()
    await page.getByRole("tab", { name: "Snapshots" }).click()
    await page.getByRole("button", { name: "Create snapshot" }).click()
    const create = page.getByRole("dialog", { name: "Create snapshot" })
    await create.getByLabel("Note (optional)").fill(note)
    await create.getByRole("button", { name: "Create snapshot" }).click()
    const row = page.getByTestId("executor-snapshot-item")
    await expect(row).toContainText(note)
    await expect(row.getByRole("link")).toHaveAttribute("href", "/tasks?task=52")
    await expect(row.getByTestId("executor-snapshot-delete")).toBeDisabled()
    await row.getByRole("button", { name: "Details" }).click()
    const detail = page.getByRole("dialog", { name: /Snapshot details/ })
    await expect(detail).toContainText(snapshot.image_digests.proxy)
    await expect(detail).not.toContainText("HIDDEN_FIXTURE")
    expect(await detail.evaluate(element => element.scrollWidth <= element.clientWidth)).toBe(true)
    await page.keyboard.press("Escape")
    await row.getByTestId("executor-snapshot-rollback").click()
    const dialog = page.getByRole("alertdialog")
    const input = dialog.getByLabel("Type the executor name to confirm")
    const submit = dialog.getByTestId("executor-rollback-confirm")
    await input.fill(name)
    await expect(submit).toBeEnabled()
    if (scope === "workload_spec") {
      await dialog.getByRole("radio", { name: "Workload spec" }).click()
      await expect(input).toHaveValue("")
      await input.fill(name)
    }
    expect(await dialog.evaluate(element => element.scrollWidth <= element.clientWidth)).toBe(true)
    await submit.click()
    await expect(dialog).not.toBeVisible()
    const base = { snapshot_id: 43, include_diff: true }
    expect(previews).toEqual(ssh ? [base] : [
      { ...base, recovery_scope: "container_images" },
      ...(scope === "workload_spec" ? [{ ...base, recovery_scope: scope }] : []),
    ])
    expect(writes).toEqual([
      ["POST", "/api/executors/1/snapshots", { note }],
      ["POST", "/api/executors/1/rollback", { snapshot_id: 43, review_fingerprint: `review-${scope}`, ...(!ssh && { recovery_scope: scope }) }],
    ])
  })
}
