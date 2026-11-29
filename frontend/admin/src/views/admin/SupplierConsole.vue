<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { RouterLink } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { adminAPI } from '@/api/admin'
import type { AdminSiteConnection } from '@/api/types'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { notifyError, notifySuccess } from '@/utils/notify'
import { Copy, ExternalLink, RefreshCw, Search } from 'lucide-vue-next'

// 供货商工作台：把各家上游的商家后台收在一个页面里，省去翻收藏夹。
// 部分上游会带 X-Frame-Options / CSP 拒绝被嵌入，且浏览器不会给出可靠信号，
// 所以「在新窗口打开」是主操作，内嵌只是顺手的预览，不做自动降级判断。

const { t } = useI18n()

const SELECTED_STORAGE_KEY = 'admin_supplier_console_selected'

const loading = ref(true)
const connections = ref<AdminSiteConnection[]>([])
const keyword = ref('')
const selectedId = ref<number | null>(null)
const reloadKey = ref(0)

const filtered = computed(() => {
  const kw = keyword.value.trim().toLowerCase()
  if (!kw) return connections.value
  return connections.value.filter((conn) =>
    [conn.name, conn.base_url, conn.console_url ?? '']
      .some((field) => field.toLowerCase().includes(kw))
  )
})

const current = computed(
  () => connections.value.find((conn) => conn.id === selectedId.value) ?? null
)

const consoleURL = computed(() => current.value?.console_url?.trim() ?? '')

const readStoredSelection = () => {
  const raw = localStorage.getItem(SELECTED_STORAGE_KEY)
  const parsed = Number(raw)
  return Number.isFinite(parsed) && parsed > 0 ? parsed : null
}

const fetchConnections = async () => {
  loading.value = true
  try {
    // 供货商数量有限，一次取全，避免这页再实现一套分页交互。
    const res = await adminAPI.getSiteConnections({ page: 1, page_size: 100 })
    connections.value = res.data.data || []
    const exists = connections.value.some((conn) => conn.id === selectedId.value)
    if (!exists) {
      const stored = readStoredSelection()
      const fallback = connections.value.find((conn) => conn.id === stored) ?? connections.value[0]
      selectedId.value = fallback?.id ?? null
    }
  } catch (err: any) {
    connections.value = []
    notifyError(err?.response?.data?.message || err?.message || t('supplierConsole.loadFailed'))
  } finally {
    loading.value = false
  }
}

const selectConnection = (conn: AdminSiteConnection) => {
  selectedId.value = conn.id
}

const openInNewWindow = () => {
  if (!consoleURL.value) return
  window.open(consoleURL.value, '_blank', 'noopener,noreferrer')
}

const reloadFrame = () => {
  reloadKey.value += 1
}

const copyAddress = async () => {
  if (!consoleURL.value) return
  try {
    await navigator.clipboard.writeText(consoleURL.value)
    notifySuccess(t('supplierConsole.copied'))
  } catch {
    notifyError(t('supplierConsole.copyFailed'))
  }
}

watch(selectedId, (value) => {
  if (value) {
    localStorage.setItem(SELECTED_STORAGE_KEY, String(value))
  }
  reloadKey.value += 1
})

onMounted(fetchConnections)
</script>

<template>
  <div class="space-y-5">
    <div class="flex flex-col gap-2">
      <h1 class="text-2xl font-semibold">{{ t('supplierConsole.title') }}</h1>
      <p class="text-sm text-muted-foreground">{{ t('supplierConsole.subtitle') }}</p>
    </div>

    <div class="flex flex-col gap-4 lg:flex-row">
      <aside class="w-full shrink-0 lg:w-64">
        <div class="relative">
          <Search class="pointer-events-none absolute left-3 top-1/2 h-4 w-4 -translate-y-1/2 text-muted-foreground" />
          <Input v-model="keyword" class="pl-9" :placeholder="t('supplierConsole.searchPlaceholder')" />
        </div>

        <div class="mt-3 max-h-[320px] overflow-y-auto rounded-xl border border-border bg-card lg:max-h-[calc(100vh-260px)]">
          <div v-if="loading" class="px-4 py-6 text-center text-sm text-muted-foreground">
            {{ t('admin.common.loading') }}
          </div>
          <div v-else-if="filtered.length === 0" class="px-4 py-6 text-center text-sm text-muted-foreground">
            {{ t('supplierConsole.empty') }}
          </div>
          <button
            v-for="conn in filtered"
            :key="conn.id"
            type="button"
            class="flex w-full flex-col gap-1 border-b border-border px-4 py-3 text-left last:border-b-0 hover:bg-muted/40"
            :class="conn.id === selectedId ? 'bg-muted/60' : ''"
            @click="selectConnection(conn)"
          >
            <span class="flex items-center gap-2 text-sm font-medium text-foreground">
              <span
                class="h-1.5 w-1.5 shrink-0 rounded-full"
                :class="conn.status === 'active' ? 'bg-emerald-500' : 'bg-zinc-400'"
              />
              <span class="truncate">{{ conn.name }}</span>
            </span>
            <span class="truncate text-xs text-muted-foreground">
              {{ conn.console_url || t('supplierConsole.noConsoleUrlShort') }}
            </span>
          </button>
        </div>
      </aside>

      <section class="flex min-w-0 flex-1 flex-col overflow-hidden rounded-xl border border-border bg-card">
        <div v-if="!current" class="px-6 py-16 text-center text-sm text-muted-foreground">
          {{ t('supplierConsole.empty') }}
        </div>

        <template v-else>
          <div class="flex flex-wrap items-center gap-2 border-b border-border px-4 py-3">
            <div class="min-w-0 flex-1">
              <div class="flex items-center gap-2">
                <span class="truncate text-sm font-medium text-foreground">{{ current.name }}</span>
                <span class="rounded-full border border-border px-2 py-0.5 text-[11px] text-muted-foreground">
                  {{ current.protocol || '-' }}
                </span>
              </div>
              <p class="mt-0.5 truncate text-xs text-muted-foreground" :title="consoleURL">
                {{ consoleURL || t('supplierConsole.noConsoleUrlShort') }}
              </p>
            </div>
            <div class="flex flex-wrap items-center gap-2">
              <Button size="sm" variant="outline" :disabled="!consoleURL" @click="copyAddress">
                <Copy class="mr-1.5 h-3.5 w-3.5" />
                {{ t('supplierConsole.copyUrl') }}
              </Button>
              <Button size="sm" variant="outline" :disabled="!consoleURL" @click="reloadFrame">
                <RefreshCw class="mr-1.5 h-3.5 w-3.5" />
                {{ t('supplierConsole.reload') }}
              </Button>
              <Button size="sm" :disabled="!consoleURL" @click="openInNewWindow">
                <ExternalLink class="mr-1.5 h-3.5 w-3.5" />
                {{ t('supplierConsole.openInNewWindow') }}
              </Button>
            </div>
          </div>

          <div v-if="!consoleURL" class="flex flex-col items-center gap-3 px-6 py-16 text-center">
            <p class="text-sm text-muted-foreground">{{ t('supplierConsole.noConsoleUrl') }}</p>
            <p class="text-xs text-muted-foreground">{{ t('supplierConsole.noConsoleUrlHint') }}</p>
            <RouterLink to="/site-connections">
              <Button size="sm" variant="outline">{{ t('supplierConsole.configure') }}</Button>
            </RouterLink>
          </div>

          <template v-else>
            <p class="border-b border-border bg-muted/30 px-4 py-2 text-[11px] text-muted-foreground">
              {{ t('supplierConsole.embedHint') }}
            </p>
            <iframe
              :key="reloadKey"
              :src="consoleURL"
              class="h-[calc(100vh-320px)] min-h-[420px] w-full border-0 bg-white"
              referrerpolicy="no-referrer"
              allow="clipboard-read; clipboard-write; fullscreen"
            />
          </template>
        </template>
      </section>
    </div>
  </div>
</template>
