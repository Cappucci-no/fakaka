import { getImageUrl } from './image'

/**
 * 内置图标按主题成对提供（浅色主题黑笔画 / 深色主题白笔画），由 index.html 的
 * media 查询选中；后台配置了自定义 site_icon 时两端统一指向该图标。
 */
const SITE_ICON_LINK_IDS = { light: 'site-favicon-light', dark: 'site-favicon-dark' } as const
const DEFAULT_SITE_ICONS = { light: '/favicon-light.ico', dark: '/favicon-dark.ico' } as const

export function applySiteIcon(value: unknown) {
  const icon = String(value || '').trim()
  const custom = icon ? getImageUrl(icon) : ''
  for (const theme of ['light', 'dark'] as const) {
    const link = document.getElementById(SITE_ICON_LINK_IDS[theme]) as HTMLLinkElement | null
    if (link) {
      link.href = custom || DEFAULT_SITE_ICONS[theme]
    }
  }
}
