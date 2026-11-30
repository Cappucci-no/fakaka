<template>
  <!-- 首页展示型卡片：上半部整宽渲染商品图（卡面视觉全部由图片自带），下半部标题 + 价格 + 库存 -->
  <div
    class="hcard group relative flex cursor-pointer flex-col overflow-hidden rounded-md bg-card transition-[transform,box-shadow] duration-300"
    :class="soldOut && 'opacity-60'"
    @click="$emit('click', product.slug)"
  >
    <!-- 图片区：商品图自带完整卡面设计（胶囊 / 银行卡 / 大字 / 按钮），保持原比例完整显示 -->
    <div class="relative w-full bg-white">
      <img
        v-if="displayImageSrc"
        :src="displayImageSrc"
        :alt="title"
        loading="lazy"
        class="aspect-square w-full object-contain"
        @error="handleImageError"
      />
      <!-- 无图 / 加载失败占位 -->
      <div v-else class="flex aspect-square w-full items-center justify-center bg-muted">
        <span class="text-3xl font-bold text-muted-foreground/40">{{ monogram }}</span>
      </div>
    </div>

    <!-- 信息区：完整标题 + 售价 + 库存徽章 -->
    <div class="flex min-h-16 flex-col justify-end gap-2 px-4 pb-1.5">
      <p class="truncate text-[13px] font-medium text-muted-foreground mt-4">{{ title }}</p>
      <div class="flex items-center justify-between gap-2 my-3">
        <span
          class="flex items-baseline gap-1 whitespace-nowrap"
          :aria-label="price.aria"
        >
          <b
            v-if="price.discounted"
            class="text-[11px] font-normal leading-tight text-muted-foreground line-through"
          >{{ formatPrice(product.price_amount, siteCurrency) }}</b>
          <b class="text-[16px] font-extrabold leading-tight tracking-tight" :class="price.class">{{ formatPrice(price.amount, '') }}</b>
        </span>
        <span class="shrink-0 rounded-[6px] px-2.5 py-1 text-xs font-semibold" :class="stockBadge.class">{{ stockBadge.label }}</span>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { getFirstImageUrl } from '../utils/image'
import { useLocalized, useProductLabels } from '../composables/useProduct'

const props = defineProps<{
  product: any
}>()

defineEmits<{
  click: [slug: string]
}>()

const { t } = useI18n()
const { getLocalizedText, siteCurrency, formatPrice } = useLocalized()
const { getStockStatusLabel, isSoldOut, hasPromotionPrice, getPromotionPriceAmount, getCardExclusivePrice } = useProductLabels()
const exclusivePrice = computed(() => getCardExclusivePrice(props.product))

const title = computed(() => getLocalizedText(props.product.title))
const soldOut = computed(() => isSoldOut(props.product))

const price = computed(() => {
  const p = props.product
  if (exclusivePrice.value !== null) {
    return { amount: exclusivePrice.value, discounted: true, class: 'text-amber-600 dark:text-amber-300', aria: undefined }
  }
  if (hasPromotionPrice(p)) {
    const amount = getPromotionPriceAmount(p)
    return { amount, discounted: true, class: 'theme-price-promotion', aria: t('products.promotionPriceAria', { price: formatPrice(amount, siteCurrency.value) }) }
  }
  return { amount: p.price_amount, discounted: false, class: soldOut.value ? 'text-muted-foreground' : '', aria: t('products.priceAria', { price: formatPrice(p.price_amount, siteCurrency.value) }) }
})

// 库存徽章：充足 / 一般 / 少量 = 绿橙分层，售罄 = 灰
const stockBadge = computed(() => {
  if (soldOut.value) return { label: t('products.stockStatus.outOfStock'), class: 'bg-muted text-muted-foreground' }
  const status = props.product?.stock_status
  if (status === 'low_stock') return { label: getStockStatusLabel(props.product), class: 'bg-warning-soft text-warning' }
  if (status === 'out_of_stock') return { label: t('products.stockStatus.outOfStock'), class: 'bg-muted text-muted-foreground' }
  return { label: getStockStatusLabel(props.product), class: 'bg-success-soft text-success' }
})

// 无图时用标题首字占位
const monogram = computed(() => Array.from(title.value.trim())[0] ?? '')

const imageErrored = ref(false)
const displayImageSrc = computed(() => (imageErrored.value ? '' : getFirstImageUrl(props.product?.images) ?? ''))

watch(() => props.product?.images, () => {
  imageErrored.value = false
})

const handleImageError = () => {
  imageErrored.value = true
}
</script>

<style scoped>
.hcard {
  transition: transform 250ms var(--ui-ease-out), box-shadow 250ms;
}

@media (hover: hover) {
  .hcard:hover {
    transform: translateY(-3px);
    box-shadow: 0 2px 4px rgba(0, 0, 0, 0.05), 0 24px 44px -18px rgba(0, 0, 0, 0.26);
  }
  .dark .hcard:hover {
    box-shadow: 0 0 0 1px rgba(255, 255, 255, 0.16), 0 24px 44px -18px rgba(0, 0, 0, 0.8);
  }
}

@media (prefers-reduced-motion: reduce) {
  .hcard {
    transition: none;
  }
}
</style>
