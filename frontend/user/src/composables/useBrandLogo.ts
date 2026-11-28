import { computed } from 'vue'
import { useAppStore } from '../stores/app'
import { getImageUrl } from '../utils/image'
import { useTheme } from '../utils/theme'

/**
 * 内置品牌图标：浅色主题用黑笔画，深色主题用白笔画（均为透明背景 PNG）。
 * 后台配置了 `brand.site_logo` 时一律使用自定义图标，不再按主题切换。
 */
const DEFAULT_BRAND_LOGO: Record<'light' | 'dark', string> = {
    light: '/logo-light.png',
    dark: '/logo-dark.png',
}

export const useBrandLogo = () => {
    const appStore = useAppStore()
    const { theme } = useTheme()

    return computed(() => {
        const raw = String(appStore.config?.brand?.site_logo || '').trim()
        return raw ? getImageUrl(raw) : DEFAULT_BRAND_LOGO[theme.value]
    })
}
