import { expect, test } from '@playwright/test'

for (const [lang, width] of [['zh', 390], ['en', 1280]] as const) {
    test(`choose a credential or search an instance without silently enabling authentication: ${lang}`, async ({ page }) => {
        const zh = lang === 'zh'
        const instance = 'https://git.example.org:8443/team'
        const items = [
            { id: 1, type: 'gitlab', name: 'Team reader', instance },
            { id: 2, type: 'gitlab', name: 'Other reader', instance: 'https://other.example.org' },
        ]
        await page.setViewportSize({ width, height: 840 })
        await page.addInitScript(language => {
            document.cookie = 'releasetracker-csrf=fixture; path=/'
            localStorage.setItem('language', language)
        }, lang)
        await page.route(url => url.pathname.startsWith('/api/'), route => {
            const path = new URL(route.request().url()).pathname
            const json = path === '/api/auth/me' ? { id: 1, username: 'demo', is_admin: true }
                : path === '/api/credentials/repositories' ? { items, addresses: [{ type: 'gitlab', address: instance, count: 3 }] }
                : path === '/api/trackers' ? { items: [], total: 0 } : []
            return route.fulfill({ json })
        })
        await page.goto('/trackers')
        await page.getByRole('button', { name: zh ? '添加追踪器' : 'Add Tracker', exact: true }).first().click()
        const box = (name: string) => page.getByRole('combobox', { name, exact: true })
        await box(zh ? '来源类型' : 'Source type').click()
        await page.getByRole('option', { name: 'GitLab', exact: true }).click()
        const address = box(zh ? '实例 URL' : 'Instance URL')
        const credential = box(zh ? '凭证' : 'Credential')
        const project = page.getByLabel(zh ? '项目 ID/路径' : 'Project ID/Path')
        await credential.click()
        await page.getByRole('option', { name: /Team reader/ }).click()
        await expect(address).toHaveValue(instance)
        await project.fill(`${instance}/group/project.git`)
        await project.blur()
        await expect(project).toHaveValue('group/project')
        await expect(credential).toContainText('Team reader')
        await address.fill('https://gitlab.com')
        await address.press('Tab')
        await expect(credential).not.toContainText('Team reader')
        await address.fill('team reader')
        await expect(page.getByRole('option')).toHaveCount(1)
        await address.press('ArrowDown')
        await address.press('Enter')
        await expect(address).toHaveValue(instance)
        await expect(credential).not.toContainText('Team reader')
        await credential.click()
        await expect(page.getByRole('option', { name: /Team reader/ })).toBeVisible()
        await expect(page.getByRole('option', { name: /Other reader/ })).toHaveCount(0)
    })
}
