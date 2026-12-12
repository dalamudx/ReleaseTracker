export const siteUrl = 'https://dalamudx.github.io/ReleaseTracker/'

export const groups = [
  {
    zh: '开始使用', en: 'Getting started',
    pages: [
      ['getting-started/installation', '安装与首次运行', 'Installation and first run'],
    ],
  },
  {
    zh: '配置与使用', en: 'Usage guides',
    pages: [
      ['guides/trackers', '追踪器与版本规则', 'Trackers and version rules'],
      ['guides/runtime-connections', '凭证与运行时连接', 'Credentials and runtimes'],
      ['guides/executors', '执行器与更新策略', 'Executors and update policies'],
      ['guides/health-and-rollback', '健康检查与回滚', 'Health checks and rollback'],
      ['guides/notifications', '消息通知', 'Notifications'],
    ],
  },
  {
    zh: '部署与运维', en: 'Operations',
    pages: [
      ['operations/reverse-proxy', '反向代理与子路径', 'Reverse proxy and sub-paths'],
      ['operations/accounts-and-oidc', '管理员与 OIDC', 'Administrator and OIDC'],
      ['operations/backup-and-upgrade', '备份、升级与密钥', 'Backups, upgrades, and keys'],
      ['operations/go-cutover-and-rollback', '从 1.1.19 升级到 Go', 'Upgrade from 1.1.19 to Go'],
    ],
  },
  {
    zh: '参考', en: 'Reference',
    pages: [
      ['reference/settings', '系统设置', 'System settings'],
      ['reference/support', '支持范围', 'Support matrix'],
      ['reference/troubleshooting', '故障排查', 'Troubleshooting'],
    ],
  },
] as const

export const sources = ['index.md', ...groups.flatMap(group => group.pages.map(([page]) => `${page}.md`))]

// Preserve the published directory URLs, including the /en/ language prefix.
export function route(file: string): string {
  const prefix = file.endsWith('.en.md') ? 'en/' : ''
  const page = file.replace(/(?:\.en)?\.md$/, '')
  return prefix + (page === 'index' ? '' : `${page}/`) + 'index.md'
}
