import { expect, test } from "@playwright/test"

for (const language of ["zh", "en"]) for (const width of [1280, 390]) {
  test(`deployment environment dialog description create/edit ${language} ${width}`, async ({ page }) => {
    await page.setViewportSize({ width, height: 900 })
    await page.addInitScript(language => {
      document.cookie = "releasetracker-csrf=fixture-csrf; path=/"
      localStorage.setItem("language", language)
    }, language)
    const warnings: string[] = []
    const errors: string[] = []
    page.on("pageerror", error => errors.push(error.message))
    page.on("console", message => {
      if (message.type() === "warning" && /Missing.*Description/.test(message.text())) warnings.push(message.text())
    })
    await page.route(url => url.pathname.startsWith("/api/"), route => {
      const path = new URL(route.request().url()).pathname
      const send = (data: unknown) => route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify(data) })
      if (path === "/api/auth/me") return send({ id: 1, username: "fixture-admin", is_admin: true })
      if (path === "/api/deployment-environments") return send({ items: [{ id: 1, name: "description-probe-runtime", type: "portainer", enabled: true, config: { base_url: "https://runtime.test", endpoint_id: 1 }, secrets: {} }], total: 1 })
      if (path === "/api/tasks" || path === "/api/settings") return send([])
      return send({ items: [], total: 0 })
    })
    await page.goto("/deployment-environments")
    const description = language === "zh" ? "配置部署环境的连接和鉴权信息。" : "Configure how to connect and authenticate to this deployment environment."
    async function checkDescription(title: string) {
      const dialog = page.getByRole("dialog")
      await expect(dialog).toHaveAccessibleName(title)
      await expect(dialog).toHaveAccessibleDescription(description)
      const style = await dialog.locator('[data-slot="dialog-description"]').evaluate(node => {
        const computed = getComputedStyle(node)
        return { position: computed.position, width: computed.width, height: computed.height }
      })
      expect(style).toEqual({ position: "absolute", width: "1px", height: "1px" })
      await page.keyboard.press("Escape")
      await expect(dialog).not.toBeVisible()
    }
    await page.getByRole("button", { name: language === "zh" ? "添加部署环境" : "Add Deployment Environment", exact: true }).click()
    await checkDescription(language === "zh" ? "添加部署环境" : "Add Deployment Environment")
    await page.getByRole("row").filter({ hasText: "description-probe-runtime" }).getByRole("button").click()
    await page.getByRole("menuitem", { name: language === "zh" ? "编辑" : "Edit", exact: true }).click()
    await checkDescription(language === "zh" ? "编辑部署环境" : "Edit Deployment Environment")
    expect(warnings).toEqual([])
    expect(errors).toEqual([])
  })
}
