import { fileURLToPath } from 'node:url'
import { defineConfig } from 'vitepress'
import { groups, route, siteUrl } from '../navigation.ts'

const repo = 'https://github.com/dalamudx/ReleaseTracker'
const base = new URL(siteUrl).pathname

function sidebar(language: 'zh' | 'en') {
  const prefix = language === 'zh' ? '/' : '/en/'
  return groups.map(group => ({
    text: group[language],
    items: group.pages.map(([page, zh, en]) => ({
      text: language === 'zh' ? zh : en,
      link: `${prefix}${page}/`,
    })),
  }))
}

export default defineConfig({
  title: 'ReleaseTracker',
  base,
  srcDir: '../../docs',
  outDir: '../../site',
  rewrites: route,
  ignoreDeadLinks: 'localhostLinks',
  vite: {
    publicDir: 'assets',
    // Markdown sources live outside the workflow's node_modules tree.
    resolve: { alias: { vue: fileURLToPath(new URL('../node_modules/vue', import.meta.url)) } },
  },
  head: [['link', { rel: 'icon', href: `${base}release-tracker.svg` }]],
  locales: {
    root: {
      label: '简体中文', lang: 'zh-CN',
      description: '跨平台容器服务的版本追踪与受控更新',
      themeConfig: {
        sidebar: sidebar('zh'),
        editLink: { pattern: `${repo}/edit/main/docs/:path`, text: '在 GitHub 上编辑此页' },
        docFooter: { prev: '上一页', next: '下一页' },
        outline: { label: '本页目录', level: [2, 3] },
        sidebarMenuLabel: '菜单', returnToTopLabel: '返回顶部',
        darkModeSwitchLabel: '外观', langMenuLabel: '切换语言',
      },
    },
    en: {
      label: 'English', lang: 'en',
      description: 'Release tracking and controlled updates for container services across platforms.',
      themeConfig: {
        sidebar: sidebar('en'),
        editLink: { pattern: `${repo}/edit/main/docs/:path` },
        outline: [2, 3],
      },
    },
  },
  themeConfig: {
    logo: '/release-tracker.svg',
    i18nRouting: true,
    socialLinks: [{ icon: 'github', link: repo }],
    search: {
      provider: 'local',
      options: {
        locales: { root: { translations: {
          button: { buttonText: '搜索文档', buttonAriaLabel: '搜索文档' },
          modal: { noResultsText: '未找到结果', resetButtonTitle: '清空搜索',
            footer: { selectText: '选择', navigateText: '切换', closeText: '关闭' } },
        } } },
      },
    },
  },
  markdown: {
    // Keep published numeric and underscore-prefixed fragments intact.
    anchor: { slugify: text => text.trim().toLowerCase().replace(/[^\p{L}\p{N}_-]+/gu, '-') },
    config(md) {
      // Non-home pages gain one path component when rewritten to directory URLs.
      md.core.ruler.after('inline', 'wiki-links', state => {
        const prefix = /^(en\/)?index\.md$/.test(state.env.relativePath) ? '' : '../'
        for (const block of state.tokens) {
          for (const token of block.children ?? []) {
            if (token.type !== 'link_open') continue
            const href = token.attrGet('href') ?? ''
            if (/^(?![\w+-]+:|\/)[^?#]+\.md(?:[?#]|$)/.test(href)) {
              const target = href.replace(/(^|\/)index\.md(?=[?#]|$)/, '$1./').replace(/\.md(?=[?#]|$)/, '/')
              token.attrSet('href', prefix + target)
            }
          }
        }
      })
    },
  },
})
