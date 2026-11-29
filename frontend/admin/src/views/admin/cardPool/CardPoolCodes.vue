<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'
import { cardPoolAPI, type CardPoolChargeCode } from '@/api/cardPool'
import { Button } from '@/components/ui/button'
import { Badge } from '@/components/ui/badge'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'
import { confirmAction } from '@/utils/confirm'
import { notifyError, notifySuccess } from '@/utils/notify'

const { t } = useI18n()

const errorMessage = (error: unknown) => (error instanceof Error ? error.message : String(error))

const loading = ref(true)
const issuing = ref(false)
const count = ref(5)
const note = ref('')
const issuedCodes = ref<string[]>([])
const codes = ref<CardPoolChargeCode[]>([])

const formatTime = (value: string) => {
  if (!value) return '-'
  const date = new Date(value)
  return Number.isNaN(date.getTime()) ? value : date.toLocaleString()
}

const load = async () => {
  loading.value = true
  try {
    const response = await cardPoolAPI.listChargeCodes({ page: 1, page_size: 50 })
    const payload = response.data as { data?: CardPoolChargeCode[] }
    codes.value = Array.isArray(payload.data) ? payload.data : []
  } catch (error) {
    notifyError(errorMessage(error))
  } finally {
    loading.value = false
  }
}

const issue = async () => {
  issuing.value = true
  try {
    const response = await cardPoolAPI.issueChargeCodes({ count: count.value, note: note.value.trim() })
    const payload = response.data as { data: { codes: string[] } }
    issuedCodes.value = payload.data?.codes ?? []
    notifySuccess(t('admin.paymentCards.codes.issued'))
    await load()
  } catch (error) {
    notifyError(errorMessage(error))
  } finally {
    issuing.value = false
  }
}

const copyIssued = async () => {
  try {
    await navigator.clipboard.writeText(issuedCodes.value.join('\n'))
    notifySuccess(t('admin.paymentCards.codes.copied'))
  } catch (error) {
    notifyError(errorMessage(error))
  }
}

const voidCode = async (code: CardPoolChargeCode) => {
  const confirmed = await confirmAction(t('admin.paymentCards.codes.confirmVoid'))
  if (!confirmed) return
  try {
    await cardPoolAPI.voidChargeCode(code.id)
    notifySuccess(t('admin.paymentCards.codes.voided'))
    await load()
  } catch (error) {
    notifyError(errorMessage(error))
  }
}

onMounted(load)
</script>

<template>
  <div class="space-y-6">
    <div class="space-y-1">
      <div class="text-sm text-muted-foreground">
        <RouterLink to="/payment-cards" class="hover:underline">← {{ t('admin.paymentCards.actions.backToCards') }}</RouterLink>
      </div>
      <h1 class="text-2xl font-semibold">{{ t('admin.paymentCards.codes.title') }}</h1>
      <p class="text-sm text-muted-foreground">{{ t('admin.paymentCards.codes.hint') }}</p>
    </div>

    <div class="rounded-lg border bg-card p-4">
      <div class="grid gap-4 sm:grid-cols-[160px_1fr_auto] sm:items-end">
        <div class="space-y-2">
          <Label for="code-count">{{ t('admin.paymentCards.codes.count') }}</Label>
          <Input id="code-count" v-model.number="count" type="number" min="1" max="500" />
        </div>
        <div class="space-y-2">
          <Label for="code-note">{{ t('admin.paymentCards.codes.note') }}</Label>
          <Input id="code-note" v-model="note" :placeholder="t('admin.paymentCards.codes.notePlaceholder')" />
        </div>
        <Button :disabled="issuing" @click="issue">
          {{ issuing ? t('admin.common.submitting') : t('admin.paymentCards.codes.issue') }}
        </Button>
      </div>

      <div v-if="issuedCodes.length" class="mt-4 space-y-2 rounded-md border p-3">
        <div class="flex items-center justify-between">
          <p class="text-sm font-medium">{{ t('admin.paymentCards.codes.issuedTitle') }}</p>
          <Button variant="ghost" size="sm" @click="copyIssued">{{ t('admin.paymentCards.codes.copyAll') }}</Button>
        </div>
        <pre class="max-h-40 overflow-auto rounded bg-muted p-2 font-mono text-xs">{{ issuedCodes.join('\n') }}</pre>
      </div>
    </div>

    <div class="rounded-lg border bg-card">
      <Table>
        <TableHeader>
          <TableRow>
            <TableHead>{{ t('admin.paymentCards.codes.columns.mask') }}</TableHead>
            <TableHead>{{ t('admin.paymentCards.codes.columns.status') }}</TableHead>
            <TableHead>{{ t('admin.paymentCards.codes.columns.attempts') }}</TableHead>
            <TableHead>{{ t('admin.paymentCards.codes.columns.created') }}</TableHead>
            <TableHead class="text-right">{{ t('admin.paymentCards.columns.actions') }}</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          <TableRow v-if="loading">
            <TableCell colspan="5" class="py-8 text-center text-sm text-muted-foreground">
              {{ t('admin.common.loading') }}
            </TableCell>
          </TableRow>
          <TableRow v-else-if="codes.length === 0">
            <TableCell colspan="5" class="py-8 text-center text-sm text-muted-foreground">
              {{ t('admin.paymentCards.codes.empty') }}
            </TableCell>
          </TableRow>
          <TableRow v-for="code in codes" :key="code.id">
            <TableCell class="font-mono text-xs">{{ code.code_mask }}</TableCell>
            <TableCell>
              <Badge :variant="code.status === 'used' ? 'secondary' : code.status === 'failed' ? 'destructive' : 'outline'">
                {{ code.status }}
              </Badge>
            </TableCell>
            <TableCell class="text-xs">{{ code.attempts }}</TableCell>
            <TableCell class="text-xs text-muted-foreground">{{ formatTime(code.created_at) }}</TableCell>
            <TableCell class="text-right">
              <Button
                v-if="code.status === 'unused' || code.status === 'reserved'"
                variant="ghost"
                size="sm"
                class="text-destructive"
                @click="voidCode(code)"
              >
                {{ t('admin.paymentCards.codes.void') }}
              </Button>
            </TableCell>
          </TableRow>
        </TableBody>
      </Table>
    </div>
  </div>
</template>
