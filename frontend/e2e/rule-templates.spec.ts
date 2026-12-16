import { expect, test } from '@playwright/test'

for (const [language, width] of [['zh', 390], ['en', 1280]] as const) {
    test(`apply a single regex on either side without overwriting the other: ${language} ${width}`, async ({ page }) => {
        const zh = language === 'zh'
        await page.setViewportSize({ width, height: 840 })
        await page.addInitScript(lang => {
            document.cookie = 'releasetracker-csrf=fixture; path=/'
            localStorage.setItem('language', lang)
        }, language)
        const channel = { name: 'stable', release_channel_key: 'stable', type: 'release', enabled: true, include_pattern: '^v', exclude_pattern: 'beta' }
        const source = { id: 1, source_key: 'repo', source_type: 'github', enabled: true, source_config: { repo: 'example/demo' }, release_channels: [channel] }
        const tracker = { id: 1, name: 'demo', enabled: true, sources: [source], primary_changelog_source_key: 'repo', status: { source_types: ['github'] } }
        const templates: unknown[] = []
        const writes: string[] = []
        await page.route(url => url.pathname.startsWith('/api/'), async route => {
            const req = route.request()
            const path = new URL(req.url()).pathname
            if (req.method() !== 'GET') {
                writes.push(path)
                if (path === '/api/rule-templates') {
                    templates.push({ ...req.postDataJSON(), id: 1 })
                    return route.fulfill({ json: templates[0] })
                }
            }
            const json = path === '/api/auth/me' ? { id: 1, username: 'demo', is_admin: true }
                : path === '/api/trackers' ? { items: [tracker], total: 1 }
                : path === '/api/rule-templates' ? { items: templates }
                : path.endsWith('/current') ? { status: tracker.status, matrix: { rows: [], columns: [] } }
                : path === '/api/trackers/demo' || path.endsWith('/config') ? tracker
                : path === '/api/credentials' || path.endsWith('/history') ? { items: [], total: 0 } : []
            await route.fulfill({ json })
        })
        await page.goto('/trackers')
        await page.locator('tr[role=button]').getByRole('button', { name: zh ? '操作' : 'Actions' }).click()
        await page.getByRole('menuitem', { name: zh ? '编辑' : 'Edit' }).click()
        const channelHeader = page.getByRole('button', { name: zh ? /^正式版 ·/ : /^Stable ·/ })
        await channelHeader.click()
        const include = page.getByRole('textbox', { name: zh ? '包含正则' : 'Include regex' })
        const exclude = page.getByRole('textbox', { name: zh ? '排除正则' : 'Exclude regex' })
        const choose = page.getByRole('button', { name: zh ? /选择模板/ : /Choose template/ })
        const search = page.getByRole('searchbox')
        await expect(include).toHaveValue('^v')
        const left = (await include.boundingBox())!
        const right = (await exclude.boundingBox())!
        expect(right.width).toBeCloseTo(left.width, 0)
        if (width < 640) {
            expect(left.width).toBeGreaterThan(width - 140)
            expect(right.y).toBeGreaterThan(left.y + left.height)
        } else {
            expect(left.width).toBeGreaterThan(300)
            expect(right.x).toBeGreaterThan(left.x + left.width)
            expect(right.y).toBeCloseTo(left.y, 0)
        }
        await choose.first().click()
        const options = page.locator('button[data-template]')
        await options.first().hover()
        await expect(options.last()).not.toBeInViewport()
        await page.mouse.wheel(0, 1600)
        await expect(options.last()).toBeInViewport()
        await search.fill('alpine')
        await search.press('ArrowDown')
        await page.keyboard.press('Enter')
        await expect(include).toHaveValue('-alpine$')
        await expect(exclude).toHaveValue('beta')
        await page.getByRole('button', { name: zh ? '撤销' : 'Undo' }).click()
        await expect(include).toHaveValue('^v')
        await page.getByRole('button', { name: zh ? /另存为模板/ : /Save as template/ }).last().click()
        await page.getByRole('textbox', { name: zh ? '模板名称' : 'Template name' }).fill('Beta filter')
        await page.getByRole('button', { name: zh ? '保存' : 'Save', exact: true }).last().click()
        await expect(choose.first()).toBeVisible()
        expect(templates).toEqual([{ id: 1, name: 'Beta filter', description: '', pattern: 'beta', samples: [] }])
        await choose.first().click()
        await search.fill('Beta filter')
        await search.press('Enter')
        await expect(include).toHaveValue('beta')
        await expect(exclude).toHaveValue('beta')
        await expect(search).toHaveCount(0)
        await choose.last().click()
        await expect(page.getByRole('button', { name: /Beta filter/ })).toHaveAttribute('aria-pressed', 'true')
        await page.keyboard.press('Escape')
        await expect(search).toHaveCount(0)
        await page.getByRole('button', { name: zh ? /清空/ : /Clear/ }).last().click()
        await expect(exclude).toHaveValue('')
        await expect(include).toHaveValue('beta')
        await channelHeader.click()
        await expect(page.getByText(zh ? '包含 Beta filter' : 'Include Beta filter', { exact: true })).toBeVisible()
        await channelHeader.click()
        await include.fill('^(?P<version>\\d+)\\.v[\\w_]+-(?P<revision>\\d+)$')
        await channelHeader.click()
        await expect(page.getByText(zh ? /包含 构建号与修订号/ : /Include Build and revision/)).toBeVisible()
        expect(writes).toEqual(['/api/rule-templates'])
    })
}
