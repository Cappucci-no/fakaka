<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute } from 'vue-router'
import { RouterLink } from 'vue-router'
import { cardPoolAPI, type CardPoolEvent } from '@/api/cardPool'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'
import { notifyError } from '@/utils/notify'

const { t } = useI18n()
const route = useRoute()

const loading = ref(true)
const auditEvents = ref<CardPoolEvent[]>([])
const filter = ref('')
const limit = ref('300')

const errorMessage = (error: unknown) => (error instanceof Error ? error.message : String(error))

const formatTime = (value: string) => {
  if (!value) return '-'
  const date = new Date(value)
  return Number.isNaN(date.getTime()) ? value : date.toLocaleString()
}

const filtered = () => {
  const query = filter.value.trim().toLowerCase()
  if (!query) return auditEvents.value
  return auditEvents.value.filter((event) =>
    [event.card_id, event.number_masked, event.label, event.action, event.note]
      .join(' ')
      .toLowerCase()
      .includes(query),
  )
}

const load = async () => {
  loading.value = true
  try {
    const response = await cardPoolAPI.events({ limit: Number(limit.value) || 300 })
    const payload = response.data as { data?: { events?: CardPoolEvent[] } }
    auditEvents.value = payload.data?.events ?? []
  } catch (error) {
    auditEvents.value = []
    notifyError(errorMessage(error))
  } finally {
    loading.value = false
  }
}

onMounted(() => {
  const card = route.query.card
  if (typeof card === 'string' && card.trim()) {
    filter.value = card.trim()
  }
  load()
})
</script>

<template>
  <div class="space-y-6">
    <div class="space-y-1">
      <div class="text-sm text-muted-foreground">
        <RouterLink to="/payment-cards" class="hover:underline">← {{ t('admin.paymentCards.actions.backToCards') }}</RouterLink>
      </div>
      <h1 class="text-2xl font-semibold">{{ t('admin.paymentCards.events.title') }}</h1>
      <p class="text-sm text-muted-foreground">{{ t('admin.paymentCards.events.hint') }}</p>
    </div>

    <div class="flex flex-wrap items-center gap-2">
      <Input v-model="filter" class="w-full sm:w-72" :placeholder="t('admin.paymentCards.events.filterPlaceholder')" />
      <Select v-model="limit" @update:model-value="load">
        <SelectTrigger class="w-36">
          <SelectValue />
        </SelectTrigger>
        <SelectContent>
          <SelectItem value="100">100</SelectItem>
          <SelectItem value="300">300</SelectItem>
          <SelectItem value="1000">1000</SelectItem>
        </SelectContent>
      </Select>
      <Button variant="outline" @click="load">{{ t('admin.common.refresh') }}</Button>
      <span class="text-xs text-muted-foreground">{{ filtered().length }} / {{ auditEvents.length }}</span>
    </div>

    <div class="rounded-lg border bg-card">
      <Table>
        <TableHeader>
          <TableRow>
            <TableHead>{{ t('admin.paymentCards.events.columns.at') }}</TableHead>
            <TableHead>{{ t('admin.paymentCards.events.columns.card') }}</TableHead>
            <TableHead>{{ t('admin.paymentCards.events.columns.action') }}</TableHead>
            <TableHead>{{ t('admin.paymentCards.events.columns.note') }}</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          <TableRow v-if="loading">
            <TableCell colspan="4" class="py-8 text-center text-sm text-muted-foreground">
              {{ t('admin.common.loading') }}
            </TableCell>
          </TableRow>
          <TableRow v-else-if="filtered().length === 0">
            <TableCell colspan="4" class="py-8 text-center text-sm text-muted-foreground">
              {{ t('admin.paymentCards.events.empty') }}
            </TableCell>
          </TableRow>
          <TableRow v-for="(event, index) in filtered()" :key="`${event.at}-${index}`">
            <TableCell class="whitespace-nowrap text-xs text-muted-foreground">{{ formatTime(event.at) }}</TableCell>
            <TableCell class="text-xs">
              <span class="font-mono">{{ event.number_masked || event.card_id || '-' }}</span>
            </TableCell>
            <TableCell class="text-xs">{{ event.action }}</TableCell>
            <TableCell class="text-xs text-muted-foreground">{{ event.note || '-' }}</TableCell>
          </TableRow>
        </TableBody>
      </Table>
    </div>
  </div>
</template>
