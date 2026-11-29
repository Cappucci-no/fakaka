<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { adminAPI } from '@/api/admin'
import type { AdminProductSource, AdminSiteConnection } from '@/api/types'
import IdCell from '@/components/IdCell.vue'
import { Button } from '@/components/ui/button'
import { Dialog, DialogScrollContent, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'

type UpstreamOption = { id: number; label: string }

const props = defineProps<{
  modelValue: boolean
  productId: number | null
  productTitle: string
  siteCurrency: string
}>()

const emit = defineEmits<{ (e: 'update:modelValue', value: boolean): void }>()

const { t } = useI18n()

const rows = ref<AdminProductSource[]>([])
const connections = ref<AdminSiteConnection[]>([])
const upstreamOptions = ref<UpstreamOption[]>([])
const upstreamTotal = ref(0)
const loading = ref(false)
const busy = ref(false)
const error = ref('')

const addConnectionId = ref('')
const addUpstreamProductId = ref('')

const visible = computed({
  get: () => props.modelValue,
  set: (value: boolean) => emit('update:modelValue', value),
})

const truncated = computed(() => upstreamTotal.value > upstreamOptions.value.length)

const connectionOf = (connectionId: number) => connections.value.find((item) => item.id === connectionId)

// 货源成本按本地币种折算：上游单价 × 该供货商汇率，取各 SKU 最低值。
const sourceCost = (row: AdminProductSource) => {
  const rate = row.connection?.exchange_rate || connectionOf(row.connection_id)?.exchange_rate || 1
  const prices = row.sku_mappings.map((sku) => Number(sku.upstream_price) * rate).filter((price) => price > 0)
  return prices.length ? Math.min(...prices) : 0
}

const sourceStock = (row: AdminProductSource) => {
  const skus = row.sku_mappings.filter((sku) => sku.upstream_is_active && sku.upstream_stock !== 0)
  if (skus.some((sku) => sku.upstream_stock < 0)) return -1
  return skus.reduce((total, sku) => total + sku.upstream_stock, 0)
}

const formatCost = (row: AdminProductSource) => `${sourceCost(row).toFixed(2)} ${props.siteCurrency}`
const formatStock = (stock: number) => (stock < 0 ? t('admin.productSources.unlimited') : String(stock))

const load = async () => {
  if (!props.productId) return
  loading.value = true
  error.value = ''
  try {
    const res = await adminAPI.getProductSources(props.productId)
    rows.value = (res.data.data as AdminProductSource[]) || []
  } catch (e) {
    error.value = (e as Error).message
  } finally {
    loading.value = false
  }
}

const loadConnections = async () => {
  if (connections.value.length) return
  try {
    const res = await adminAPI.getSiteConnections({ page: 1, page_size: 100 })
    connections.value = (res.data.data as AdminSiteConnection[]) || []
  } catch {
    connections.value = []
  }
}

const loadUpstreamOptions = async (connectionId: string) => {
  upstreamOptions.value = []
  upstreamTotal.value = 0
  addUpstreamProductId.value = ''
  if (!connectionId) return
  try {
    const res = await adminAPI.getUpstreamProducts({ connection_id: connectionId, page: 1, page_size: 50 })
    const data = res.data.data as { items?: Array<Record<string, any>>; total?: number } | undefined
    upstreamTotal.value = data?.total || 0
    upstreamOptions.value = (data?.items || []).map((item) => ({
      id: Number(item.id),
      label: `#${item.id} ${item.title?.['zh-CN'] || item.slug || ''}`.trim(),
    }))
  } catch {
    upstreamOptions.value = []
  }
}

// 上下移动后按 10 的步长重排优先级，只提交变化的两条。
const move = async (index: number, direction: -1 | 1) => {
  const target = index + direction
  const current = rows.value[index]
  const swapWith = rows.value[target]
  if (!current || !swapWith || busy.value) return
  const next = [...rows.value]
  next[index] = swapWith
  next[target] = current
  busy.value = true
  error.value = ''
  try {
    await Promise.all([
      adminAPI.updateProductMappingPriority(swapWith.id, (index + 1) * 10),
      adminAPI.updateProductMappingPriority(current.id, (target + 1) * 10),
    ])
    rows.value = next.map((row, position) => ({ ...row, priority: (position + 1) * 10 }))
  } catch (e) {
    error.value = (e as Error).message
    await load()
  } finally {
    busy.value = false
  }
}

const toggleActive = async (row: AdminProductSource) => {
  busy.value = true
  error.value = ''
  try {
    await adminAPI.updateProductMappingStatus(row.id, { is_active: !row.is_active })
    row.is_active = !row.is_active
  } catch (e) {
    error.value = (e as Error).message
  } finally {
    busy.value = false
  }
}

const sync = async (row: AdminProductSource) => {
  busy.value = true
  error.value = ''
  try {
    await adminAPI.syncProductMapping(row.id)
    await load()
  } catch (e) {
    error.value = (e as Error).message
  } finally {
    busy.value = false
  }
}

const detach = async (row: AdminProductSource) => {
  if (!window.confirm(t('admin.productSources.confirmDetach'))) return
  busy.value = true
  error.value = ''
  try {
    await adminAPI.deleteProductMapping(row.id)
    await load()
  } catch (e) {
    error.value = (e as Error).message
  } finally {
    busy.value = false
  }
}

const attach = async () => {
  if (!props.productId || !addConnectionId.value || !addUpstreamProductId.value) return
  busy.value = true
  error.value = ''
  try {
    await adminAPI.attachProductSource({
      connection_id: Number(addConnectionId.value),
      upstream_product_id: Number(addUpstreamProductId.value),
      local_product_id: props.productId,
    })
    addUpstreamProductId.value = ''
    await load()
  } catch (e) {
    error.value = (e as Error).message
  } finally {
    busy.value = false
  }
}

watch(addConnectionId, (connectionId) => loadUpstreamOptions(connectionId))

watch(
  () => props.modelValue,
  (open) => {
    if (!open) return
    error.value = ''
    addConnectionId.value = ''
    addUpstreamProductId.value = ''
    upstreamOptions.value = []
    upstreamTotal.value = 0
    loadConnections()
    load()
  },
)
</script>

<template>
  <Dialog v-model:open="visible">
    <DialogScrollContent class="max-w-4xl">
      <DialogHeader>
        <DialogTitle>{{ t('admin.productSources.title') }}</DialogTitle>
        <p class="text-sm text-muted-foreground">{{ productTitle }}</p>
      </DialogHeader>

      <div v-if="error" class="rounded-lg border border-destructive/40 bg-destructive/5 px-3 py-2 text-sm text-destructive">
        {{ error }}
      </div>

      <div class="overflow-x-auto rounded-xl border border-border">
        <table class="w-full text-sm">
          <thead class="bg-muted/40 text-xs text-muted-foreground">
            <tr>
              <th class="px-3 py-2 text-left">{{ t('admin.productSources.columns.priority') }}</th>
              <th class="px-3 py-2 text-left">{{ t('admin.productSources.columns.connection') }}</th>
              <th class="px-3 py-2 text-left">{{ t('admin.productSources.columns.upstream') }}</th>
              <th class="px-3 py-2 text-right">{{ t('admin.productSources.columns.cost') }}</th>
              <th class="px-3 py-2 text-right">{{ t('admin.productSources.columns.stock') }}</th>
              <th class="px-3 py-2 text-left">{{ t('admin.productSources.columns.status') }}</th>
              <th class="px-3 py-2 text-right">{{ t('admin.productSources.columns.actions') }}</th>
            </tr>
          </thead>
          <tbody class="divide-y divide-border">
            <tr v-if="loading">
              <td colspan="7" class="px-3 py-6 text-center text-muted-foreground">{{ t('admin.common.loading') }}</td>
            </tr>
            <tr v-else-if="rows.length === 0">
              <td colspan="7" class="px-3 py-6 text-center text-muted-foreground">{{ t('admin.productSources.empty') }}</td>
            </tr>
            <tr v-for="(row, index) in rows" :key="row.id" class="align-middle">
              <td class="whitespace-nowrap px-3 py-2">
                <div class="flex items-center gap-1">
                  <span class="w-8 font-mono text-xs">{{ row.priority }}</span>
                  <Button size="sm" variant="ghost" :disabled="index === 0 || busy" @click="move(index, -1)">↑</Button>
                  <Button size="sm" variant="ghost" :disabled="index === rows.length - 1 || busy" @click="move(index, 1)">↓</Button>
                </div>
              </td>
              <td class="px-3 py-2">
                <div class="font-medium">{{ row.connection?.name || `#${row.connection_id}` }}</div>
                <div class="text-xs text-muted-foreground">{{ row.connection?.base_url }}</div>
              </td>
              <td class="px-3 py-2">
                <IdCell :value="row.upstream_product_id" />
                <div v-if="row.upstream_status && row.upstream_status !== 'active'" class="text-xs text-amber-600">
                  {{ t(`admin.productSources.upstreamStatus.${row.upstream_status}`) }}
                </div>
              </td>
              <td class="whitespace-nowrap px-3 py-2 text-right font-mono">{{ formatCost(row) }}</td>
              <td class="px-3 py-2 text-right font-mono">{{ formatStock(sourceStock(row)) }}</td>
              <td class="px-3 py-2">
                <button
                  class="whitespace-nowrap rounded-full border px-2 py-0.5 text-xs"
                  :class="row.is_active ? 'border-emerald-200 bg-emerald-50 text-emerald-700' : 'border-border bg-muted/30 text-muted-foreground'"
                  :disabled="busy"
                  @click="toggleActive(row)"
                >
                  {{ row.is_active ? t('admin.productSources.enabled') : t('admin.productSources.disabled') }}
                </button>
              </td>
              <td class="px-3 py-2">
                <div class="flex justify-end gap-1">
                  <Button size="sm" variant="outline" :disabled="busy" @click="sync(row)">{{ t('admin.productSources.sync') }}</Button>
                  <Button size="sm" variant="destructive" :disabled="busy" @click="detach(row)">{{ t('admin.productSources.detach') }}</Button>
                </div>
              </td>
            </tr>
          </tbody>
        </table>
      </div>

      <div class="rounded-xl border border-dashed border-border p-4">
        <div class="mb-3 text-sm font-medium">{{ t('admin.productSources.addTitle') }}</div>
        <div class="flex flex-wrap items-end gap-3">
          <div class="min-w-[200px] flex-1">
            <Select v-model="addConnectionId">
              <SelectTrigger>
                <SelectValue :placeholder="t('admin.productSources.selectConnection')" />
              </SelectTrigger>
              <SelectContent>
                <SelectItem v-for="conn in connections" :key="conn.id" :value="String(conn.id)">
                  {{ conn.name }}
                </SelectItem>
              </SelectContent>
            </Select>
          </div>
          <div class="min-w-[260px] flex-[2]">
            <Select v-model="addUpstreamProductId" :disabled="!addConnectionId">
              <SelectTrigger>
                <SelectValue :placeholder="t('admin.productSources.selectUpstream')" />
              </SelectTrigger>
              <SelectContent>
                <SelectItem v-for="item in upstreamOptions" :key="item.id" :value="String(item.id)">
                  {{ item.label }}
                </SelectItem>
              </SelectContent>
            </Select>
          </div>
          <Button :disabled="!addConnectionId || !addUpstreamProductId || busy" @click="attach">
            {{ t('admin.productSources.add') }}
          </Button>
        </div>
        <p class="mt-2 text-xs text-muted-foreground">
          {{ t('admin.productSources.addHint') }}
          <span v-if="truncated">（{{ upstreamOptions.length }} / {{ upstreamTotal }}）</span>
        </p>
      </div>
    </DialogScrollContent>
  </Dialog>
</template>
