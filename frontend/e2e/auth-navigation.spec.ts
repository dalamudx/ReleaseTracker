import { expect, test, type Page } from "@playwright/test"

type ApiRequest = {
    method: string
    path: string
    body: string | null
}

const e2eUser = {
    id: 1,
    username: "e2e-admin",
    email: "e2e@example.test",
    is_admin: true,
}

async function installApiFixture(page: Page, latestReleases: unknown[] = [], setupRequired = false) {
    const requests: ApiRequest[] = []

    await page.route(requestUrl => new URL(requestUrl).pathname.startsWith("/api/"), async route => {
        const request = route.request()
        const url = new URL(request.url())
        const path = url.pathname
        requests.push({
            method: request.method(),
            path,
            body: request.postData(),
        })

        const fulfill = (json: unknown) => route.fulfill({
            status: 200,
            contentType: "application/json",
            body: JSON.stringify(json),
        })

        if (path === "/api/auth/setup/status") {
            return fulfill({ required: setupRequired, expired: false })
        }
        if (path === "/api/auth/browser/login" || path === "/api/auth/setup") {
            return route.fulfill({
                status: 200,
                contentType: "application/json",
                headers: { "set-cookie": "releasetracker-csrf=fixture-csrf; Path=/; SameSite=Lax" },
                body: JSON.stringify({ user: e2eUser }),
            })
        }

        if (path === "/api/auth/me") {
            return fulfill(e2eUser)
        }

        if (path === "/api/auth/oidc/config") {
            return fulfill({ enabled: false })
        }

        if (path === "/api/trackers") {
            return fulfill({ items: [], total: 0 })
        }

        if (path === "/api/releases/latest") {
            return fulfill(latestReleases)
        }

        if (path === "/api/tasks") {
            return fulfill([])
        }

        return fulfill({})
    })

    return requests
}

test("renders lazy release notes from the production bundle", async ({ page }) => {
    const pageErrors: string[] = []
    page.on("pageerror", error => pageErrors.push(error.message))
    await page.addInitScript(() => {
        document.cookie = "releasetracker-csrf=fixture-csrf; path=/"
    })
    await installApiFixture(page, [{
        tracker_release_history_id: 101,
        identity_key: "release:1.2.3",
        digest: "sha256:e2e",
        tracker_name: "production-markdown",
        tracker_type: "gitea",
        name: "Release 1.2.3",
        tag_name: "v1.2.3",
        version: "1.2.3",
        published_at: "2026-09-16T12:00:00Z",
        projected_at: "2026-09-16T12:00:01Z",
        url: "https://git.example.test/acme/project/releases/tag/v1.2.3",
        prerelease: false,
        body: "## Production Markdown\n\n- lazy chunk loaded\n- **rendered successfully**\n\n| Architecture | Windows | Linux | macOS | Android | iOS |\n|---|---|---|---|---|---|\n| AArch64 | Portable | AppImage | DMG | APK | IPA |",
        primary_source: {
            source_key: "repo",
            source_type: "gitea",
            source_release_history_id: 202,
        },
    }])

    await page.goto("/")
    await page.getByRole("button", { name: /View Release Notes|查看发布说明/ }).click()

    await expect(page.getByRole("dialog")).toBeVisible()
    await expect(page.getByRole("heading", { name: "Production Markdown" })).toBeVisible()
    await expect(page.getByText("rendered successfully")).toBeVisible()
    await page.setViewportSize({ width: 390, height: 844 })
    const table = page.getByRole("dialog").getByRole("table")
    await expect(table).toBeVisible()
    expect(await table.evaluate(el => el.parentElement!.scrollWidth > el.parentElement!.clientWidth)).toBe(true)
    expect(await page.locator(".markdown-content").evaluate(el => el.parentElement!.scrollWidth <= el.parentElement!.clientWidth)).toBe(true)
    expect(pageErrors).toEqual([])
})

test("crops a local avatar and updates only changed account fields", async ({ page }) => {
    await page.addInitScript(() => {
        document.cookie = "releasetracker-csrf=fixture-csrf; path=/"
        localStorage.setItem("language", "en")
    })
    await installApiFixture(page)
    const changes: { email?: string; avatar_png?: string }[] = []
    await page.route("**/api/auth/me", async route => {
        if (route.request().method() !== "PATCH") return route.fallback()
        const change = route.request().postDataJSON()
        changes.push(change)
        await route.fulfill({ json: {
            email: changes[0].email,
            avatar_url: change.avatar_png ? `data:image/png;base64,${change.avatar_png}` : null,
        } })
    })
    await page.goto("/")
    const nav = page.locator('[data-sidebar="menu-button"]').filter({ hasText: e2eUser.username })
    const open = async () => {
        await nav.click()
        await page.getByRole("menuitem", { name: "User Settings" }).click()
    }
    await open()
    const save = page.getByRole("button", { name: "Save changes" })
    await expect(save).toBeDisabled()
    await expect(page.locator("#account-username")).not.toBeEditable()
    const email = page.locator("#account-email")
    await email.fill("draft@example.test")
    await page.getByRole("button", { name: "Cancel" }).click()
    await expect(email).not.toBeAttached()
    await open()
    await expect(email).toHaveValue(e2eUser.email)
    const png = await page.evaluate(() => {
        const canvas = document.createElement("canvas")
        canvas.width = 256
        canvas.height = 128
        canvas.getContext("2d")!.fillRect(0, 0, 128, 128)
        return canvas.toDataURL().split(",")[1]
    })
    const form = page.locator('form:has(#account-email)')
    await form.locator('input[type="file"]').setInputFiles({ name: "image.png", mimeType: "image/png", buffer: Buffer.from(png, "base64") })
    const preview = form.locator("canvas")
    const crop = () => preview.evaluate((canvas: HTMLCanvasElement) => canvas.toDataURL().split(",")[1])
    const initial = await crop()
    await preview.press("ArrowRight")
    await expect.poll(crop).not.toBe(initial)
    const moved = await crop()
    await email.fill("changed@example.test")
    await save.click()
    await expect(nav).toContainText("changed@example.test")
    await expect(nav.locator("img")).toHaveJSProperty("naturalWidth", 128)
    expect(changes).toEqual([{ email: "changed@example.test", avatar_png: moved }])
    await open()
    await page.getByRole("button", { name: "Remove avatar" }).click()
    await save.click()
    await expect(nav.locator("img")).toHaveCount(0)
    expect(changes[1]).toEqual({ avatar_png: "" })
})

test("sets up admin without registration, provider discovery or a second login", async ({ page }) => {
    const requests = await installApiFixture(page, [], true)
    await page.goto("/login")
    await page.locator("#setup_code").fill("RT-ABCD-EFGH-JKLM-NPQR")
    await expect(page.locator("#username")).toHaveCount(0)
    await page.locator("#password").fill("new-admin-password")
    await page.locator("#confirm").fill("wrong-password")
    await page.locator('button[type="submit"]').click()
    await expect(page.getByRole("alert")).toBeVisible()
    expect(requests.some(r => r.method === "POST")).toBe(false)
    await page.locator("#confirm").fill("new-admin-password")
    await page.locator('button[type="submit"]').click()
    await expect(page).toHaveURL(/\/$/)
    await expect(page.getByRole("main").last()).toBeVisible()
    expect(requests.filter(r => r.path === "/api/auth/setup")).toHaveLength(1)
    expect(requests.some(r => r.path === "/api/auth/browser/login" || r.path.startsWith("/api/auth/oidc/"))).toBe(false)
})

test("redirects anonymous tracker visits to the login form", async ({ page }) => {
    await installApiFixture(page)

    await page.goto("/trackers")

    await expect(page).toHaveURL(/\/login$/)
    await expect(page.locator("#username")).toBeVisible()
    await expect(page.locator("#password")).toBeVisible()
})

test("logs in through the form and restores the protected tracker route", async ({ page }) => {
    const requests = await installApiFixture(page)

    await page.goto("/trackers")
    await expect(page).toHaveURL(/\/login$/)

    await page.locator("#username").fill(e2eUser.username)
    await page.locator("#password").fill("e2e-password")
    await page.locator('button[type="submit"]').click()

    await expect(page).toHaveURL(/\/trackers$/)
    await expect(page.locator("#username")).toHaveCount(0)
    await expect(page.getByRole("main").last()).toBeVisible()
    await expect.poll(() => requests.some(request => request.path === "/api/trackers")).toBe(true)

    await expect(page.evaluate(() => localStorage.getItem("token"))).resolves.toBeNull()
    await expect(page.evaluate(() => localStorage.getItem("refresh_token"))).resolves.toBeNull()
    await expect(page.evaluate(() => document.cookie)).resolves.toContain("releasetracker-csrf=")

    const loginRequest = requests.find(request => request.path === "/api/auth/browser/login")
    expect(loginRequest?.method).toBe("POST")
    expect(JSON.parse(loginRequest?.body ?? "{}"))
        .toEqual({ username: e2eUser.username, password: "e2e-password" })
})
