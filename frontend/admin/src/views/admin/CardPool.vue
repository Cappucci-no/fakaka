<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  cardPoolAPI,
  type CardPoolBilling,
  type CardPoolCard,
  type CardPoolPayload,
  type CardPoolPayResult,
  type CardPoolReveal,
} from '@/api/cardPool'
import { RouterLink, useRouter } from 'vue-router'
import { Button } from '@/components/ui/button'
import { Badge } from '@/components/ui/badge'
import { Dialog, DialogContent, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Input } from '@/components/ui/input'
import { Textarea } from '@/components/ui/textarea'
import { Label } from '@/components/ui/label'
import { confirmAction } from '@/utils/confirm'
import { notifyError, notifySuccess } from '@/utils/notify'

const { t } = useI18n()
const router = useRouter()

// 后端业务错误已被 client.ts 全局 toast 过，这里只兜住本地异常（例如剪贴板不可用）。
const errorMessage = (error: unknown) => (error instanceof Error ? error.message : String(error))

interface CardForm {
  label: string
  number: string
  expiry: string
  cvc: string
  holder: string
  status: string
  three_ds: string
  notes: string
  country: string
  state: string
  postal_code: string
  city: string
  line1: string
}

const createEmptyForm = (): CardForm => ({
  label: '',
  number: '',
  expiry: '',
  cvc: '',
  holder: '',
  status: 'active',
  three_ds: 'unknown',
  notes: '',
  country: 'US',
  state: '',
  postal_code: '',
  city: '',
  line1: '',
})

const loading = ref(true)
const saving = ref(false)
const cards = ref<CardPoolCard[]>([])
const total = ref(0)
const filterStatus = ref('all')
const searchQuery = ref('')

const formOpen = ref(false)
const editingId = ref('')
const form = reactive<CardForm>(createEmptyForm())

const revealOpen = ref(false)
const reveal = ref<CardPoolReveal | null>(null)

const resultOpen = ref(false)
const resultTarget = ref<CardPoolCard | null>(null)
const resultForm = reactive({ result: 'succeeded', three_ds: '', note: '' })


const payOpen = ref(false)
const payRunning = ref(false)
const payTarget = ref<CardPoolCard | null>(null)
const payResult = ref<CardPoolPayResult | null>(null)
const payForm = reactive({ credential: '', expect_amount: 98214 })

const statusOptions = computed(() => [
  { value: 'all', label: t('admin.paymentCards.filters.allStatus') },
  { value: 'active', label: t('admin.paymentCards.status.active') },
  { value: 'paused', label: t('admin.paymentCards.status.paused') },
  { value: 'dead', label: t('admin.paymentCards.status.dead') },
])

const resultOptions = computed(() => [
  { value: 'succeeded', label: 'succeeded' },
  { value: 'authentication_required', label: 'authentication_required' },
  { value: 'card_declined', label: 'card_declined' },
  { value: 'incorrect_cvc', label: 'incorrect_cvc' },
  { value: 'expired_card', label: 'expired_card' },
])

const resultThreeDSOptions = computed(() => [
  { value: 'keep', label: t('admin.paymentCards.result.keepThreeDS') },
  { value: 'none', label: t('admin.paymentCards.threeDS.none') },
  { value: 'required', label: t('admin.paymentCards.threeDS.required') },
  { value: 'unknown', label: t('admin.paymentCards.threeDS.unknown') },
])

const statusVariant = (status: string) => {
  if (status === 'dead') return 'destructive'
  if (status === 'paused') return 'secondary'
  return 'default'
}

const threeDSVariant = (value: string) => {
  if (value === 'required') return 'destructive'
  if (value === 'none') return 'secondary'
  return 'outline'
}

const threeDSLabel = (value: string) => {
  if (value === 'none') return t('admin.paymentCards.threeDS.none')
  if (value === 'required') return t('admin.paymentCards.threeDS.required')
  return t('admin.paymentCards.threeDS.unknown')
}

const billingText = (billing?: CardPoolBilling) => {
  if (!billing) return '-'
  const parts = [billing.country, billing.state, billing.postal_code].filter(Boolean)
  if (parts.length === 0) return '-'
  return parts.join(' / ')
}

const fetchCards = async () => {
  loading.value = true
  try {
    const params: Record<string, unknown> = {}
    if (filterStatus.value !== 'all') params.status = filterStatus.value
    if (searchQuery.value.trim()) params.q = searchQuery.value.trim()
    const response = await cardPoolAPI.listCards(params)
    const payload = response.data as { data?: CardPoolCard[]; pagination?: { total?: number } }
    cards.value = Array.isArray(payload.data) ? payload.data : []
    total.value = payload.pagination?.total ?? cards.value.length
  } catch (error) {
    notifyError(errorMessage(error))
  } finally {
    loading.value = false
  }
}

const openCreate = () => {
  editingId.value = ''
  Object.assign(form, createEmptyForm())
  formOpen.value = true
}

const openEdit = async (card: CardPoolCard) => {
  editingId.value = card.id
  Object.assign(form, createEmptyForm(), {
    label: card.label || '',
    number: '',
    expiry: card.expiry || '',
    cvc: '',
    holder: card.holder || '',
    status: card.status,
    three_ds: card.three_ds,
    notes: card.notes || '',
    country: card.billing?.country || 'US',
    state: card.billing?.state || '',
    postal_code: card.billing?.postal_code || '',
    city: card.billing?.city || '',
    line1: card.billing?.line1 || '',
  })
  formOpen.value = true
}

const buildPayload = (): CardPoolPayload => {
  const payload: CardPoolPayload = {
    label: form.label,
    number: form.number,
    expiry: form.expiry,
    cvc: form.cvc,
    holder: form.holder,
    status: form.status,
    three_ds: form.three_ds,
    notes: form.notes,
    billing: {
      country: form.country,
      state: form.state,
      postal_code: form.postal_code,
      city: form.city,
      line1: form.line1,
    },
  }
  return payload
}

const submitForm = async () => {
  saving.value = true
  try {
    if (editingId.value) {
      await cardPoolAPI.updateCard(editingId.value, buildPayload())
      notifySuccess(t('admin.paymentCards.messages.updated'))
    } else {
      await cardPoolAPI.createCard(buildPayload())
      notifySuccess(t('admin.paymentCards.messages.created'))
    }
    formOpen.value = false
    await fetchCards()
  } catch (error) {
    notifyError(errorMessage(error))
  } finally {
    saving.value = false
  }
}

const toggleStatus = async (card: CardPoolCard) => {
  try {
    await cardPoolAPI.updateCard(card.id, { status: card.status === 'active' ? 'paused' : 'active' })
    await fetchCards()
  } catch (error) {
    notifyError(errorMessage(error))
  }
}

const removeCard = async (card: CardPoolCard) => {
  const confirmed = await confirmAction(t('admin.paymentCards.messages.deleteConfirm'))
  if (!confirmed) return
  try {
    await cardPoolAPI.deleteCard(card.id)
    notifySuccess(t('admin.paymentCards.messages.deleted'))
    await fetchCards()
  } catch (error) {
    notifyError(errorMessage(error))
  }
}

const openReveal = async (card: CardPoolCard) => {
  try {
    const response = await cardPoolAPI.revealCard(card.id)
    reveal.value = (response.data as { data: CardPoolReveal }).data
    revealOpen.value = true
  } catch (error) {
    notifyError(errorMessage(error))
  }
}

const closeReveal = () => {
  reveal.value = null
  revealOpen.value = false
}

const copyText = async (value: string) => {
  try {
    await navigator.clipboard.writeText(value)
    notifySuccess(t('admin.paymentCards.reveal.copied'))
  } catch (error) {
    notifyError(errorMessage(error))
  }
}

const openResult = (card: CardPoolCard) => {
  resultTarget.value = card
  resultForm.result = 'succeeded'
  resultForm.three_ds = 'keep'
  resultForm.note = ''
  resultOpen.value = true
}

const saveResult = async () => {
  if (!resultTarget.value) return
  try {
    await cardPoolAPI.recordResult(resultTarget.value.id, {
      result: resultForm.result,
      three_ds: resultForm.three_ds === 'keep' ? '' : resultForm.three_ds,
      note: resultForm.note,
    })
    notifySuccess(t('admin.paymentCards.messages.resultSaved'))
    resultOpen.value = false
    await fetchCards()
  } catch (error) {
    notifyError(errorMessage(error))
  }
}


const goAudit = (card: CardPoolCard) => {
  router.push({ path: '/payment-cards/audit', query: { card: card.last4 } })
}

const openPay = (card: CardPoolCard) => {
  payTarget.value = card
  payForm.credential = ''
  payForm.expect_amount = 98214
  payResult.value = null
  payOpen.value = true
}

const submitPay = async () => {
  if (!payTarget.value) return
  if (!payForm.credential.trim()) {
    notifyError(t('admin.paymentCards.pay.credentialRequired'))
    return
  }
  payRunning.value = true
  payResult.value = null
  try {
    const credential = payForm.credential.trim()
    const payload: Record<string, unknown> = { expect_amount: payForm.expect_amount }
    if (credential.startsWith('eyJ')) {
      payload.access_token = credential
    } else {
      payload.cookie = credential
    }
    const response = await cardPoolAPI.payCard(payTarget.value.id, payload)
    payResult.value = (response.data as { data: CardPoolPayResult }).data
    // 登录态只在本次请求里用掉，立刻从对话框清掉。
    payForm.credential = ''
    await fetchCards()
  } catch (error) {
    notifyError(errorMessage(error))
  } finally {
    payRunning.value = false
  }
}

onMounted(() => {
  fetchCards()
})
</script>

<template>
  <div class="space-y-6">
    <div class="space-y-1">
      <h1 class="text-2xl font-semibold">{{ t('admin.paymentCards.title') }}</h1>
      <p class="text-sm text-muted-foreground">{{ t('admin.paymentCards.subtitle') }}</p>
    </div>

    <div class="flex flex-wrap items-center gap-2">
      <Input
        v-model="searchQuery"
        class="w-full sm:w-64"
        :placeholder="t('admin.paymentCards.filters.searchPlaceholder')"
        @keyup.enter="fetchCards"
      />
      <Select v-model="filterStatus" @update:model-value="fetchCards">
        <SelectTrigger class="w-40">
          <SelectValue :placeholder="t('admin.paymentCards.filters.allStatus')" />
        </SelectTrigger>
        <SelectContent>
          <SelectItem v-for="option in statusOptions" :key="option.value" :value="option.value">
            {{ option.label }}
          </SelectItem>
        </SelectContent>
      </Select>
      <Button variant="outline" @click="fetchCards">{{ t('admin.common.refresh') }}</Button>
      <Button variant="outline" as-child>
        <RouterLink to="/charge-codes">{{ t('admin.paymentCards.codes.action') }}</RouterLink>
      </Button>
      <Button variant="outline" as-child>
        <RouterLink to="/egress-proxies">{{ t('admin.paymentCards.proxies.action') }}</RouterLink>
      </Button>
      <Button variant="outline" as-child>
        <RouterLink to="/payment-cards/audit">{{ t('admin.paymentCards.actions.allEvents') }}</RouterLink>
      </Button>
      <div class="flex-1" />
      <Button @click="openCreate">{{ t('admin.paymentCards.actions.create') }}</Button>
    </div>

    <div class="rounded-lg border bg-card">
      <Table>
        <TableHeader>
          <TableRow>
            <TableHead>{{ t('admin.paymentCards.columns.card') }}</TableHead>
            <TableHead>{{ t('admin.paymentCards.columns.expiry') }}</TableHead>
            <TableHead>{{ t('admin.paymentCards.columns.holder') }}</TableHead>
            <TableHead>{{ t('admin.paymentCards.columns.billing') }}</TableHead>
            <TableHead>{{ t('admin.paymentCards.columns.status') }}</TableHead>
            <TableHead>{{ t('admin.paymentCards.columns.threeDS') }}</TableHead>
            <TableHead>{{ t('admin.paymentCards.columns.usage') }}</TableHead>
            <TableHead class="text-right">{{ t('admin.paymentCards.columns.actions') }}</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          <TableRow v-if="loading">
            <TableCell colspan="8" class="py-8 text-center text-sm text-muted-foreground">
              {{ t('admin.common.loading') }}
            </TableCell>
          </TableRow>
          <TableRow v-else-if="cards.length === 0">
            <TableCell colspan="8" class="py-8 text-center text-sm text-muted-foreground">
              {{ t('admin.paymentCards.empty') }}
            </TableCell>
          </TableRow>
          <TableRow v-for="card in cards" :key="card.id">
            <TableCell>
              <div class="font-mono text-sm">{{ card.number_masked }}</div>
              <div class="text-xs text-muted-foreground">{{ card.brand }} · BIN {{ card.bin }}</div>
              <div v-if="card.label" class="text-xs text-muted-foreground">{{ card.label }}</div>
            </TableCell>
            <TableCell class="font-mono text-sm">
              {{ card.expiry }}
              <Badge v-if="card.expired" variant="destructive" class="ml-1">{{ t('admin.paymentCards.expired') }}</Badge>
            </TableCell>
            <TableCell class="text-sm">{{ card.holder }}</TableCell>
            <TableCell class="text-sm">{{ billingText(card.billing) }}</TableCell>
            <TableCell>
              <Badge :variant="statusVariant(card.status)">
                {{ t(`admin.paymentCards.status.${card.status}`) }}
              </Badge>
            </TableCell>
            <TableCell>
              <Badge :variant="threeDSVariant(card.three_ds)">{{ threeDSLabel(card.three_ds) }}</Badge>
            </TableCell>
            <TableCell class="text-sm">
              {{ card.usage_count }}
              <div v-if="card.last_result" class="text-xs text-muted-foreground">{{ card.last_result }}</div>
            </TableCell>
            <TableCell class="text-right">
              <div class="flex flex-wrap justify-end gap-1">
                <Button variant="ghost" size="sm" @click="openPay(card)">
                  {{ t('admin.paymentCards.pay.action') }}
                </Button>
                <Button variant="ghost" size="sm" @click="openReveal(card)">
                  {{ t('admin.paymentCards.actions.reveal') }}
                </Button>
                <Button variant="ghost" size="sm" @click="openResult(card)">
                  {{ t('admin.paymentCards.actions.result') }}
                </Button>
                <Button variant="ghost" size="sm" @click="goAudit(card)">
                  {{ t('admin.paymentCards.actions.events') }}
                </Button>
                <Button variant="ghost" size="sm" @click="openEdit(card)">
                  {{ t('admin.common.edit') }}
                </Button>
                <Button variant="ghost" size="sm" @click="toggleStatus(card)">
                  {{ card.status === 'active' ? t('admin.paymentCards.actions.disable') : t('admin.paymentCards.actions.enable') }}
                </Button>
                <Button variant="ghost" size="sm" class="text-destructive" @click="removeCard(card)">
                  {{ t('admin.common.delete') }}
                </Button>
              </div>
            </TableCell>
          </TableRow>
        </TableBody>
      </Table>
    </div>

    <p class="text-xs text-muted-foreground">
      {{ t('admin.paymentCards.storageHint', { total }) }}
    </p>

    <Dialog v-model:open="formOpen">
      <DialogContent class="max-h-[85vh] w-[calc(100vw-1rem)] max-w-xl overflow-y-auto sm:max-w-xl">
        <DialogHeader>
          <DialogTitle>
            {{ editingId ? t('admin.paymentCards.form.editTitle') : t('admin.paymentCards.form.createTitle') }}
          </DialogTitle>
        </DialogHeader>
        <div class="grid gap-4 sm:grid-cols-2">
          <div class="space-y-2 sm:col-span-2">
            <Label for="card-label">{{ t('admin.paymentCards.form.label') }}</Label>
            <Input id="card-label" v-model="form.label" :placeholder="t('admin.paymentCards.form.labelPlaceholder')" />
          </div>
          <div class="space-y-2 sm:col-span-2">
            <Label for="card-number">{{ t('admin.paymentCards.form.number') }}</Label>
            <Input id="card-number" v-model="form.number" class="font-mono" autocomplete="off" :placeholder="t('admin.paymentCards.form.numberPlaceholder')" />
            <p class="text-xs text-muted-foreground">{{ t('admin.paymentCards.form.numberHint') }}</p>
          </div>
          <div class="space-y-2">
            <Label for="card-expiry">{{ t('admin.paymentCards.form.expiry') }}</Label>
            <Input id="card-expiry" v-model="form.expiry" class="font-mono" placeholder="12/28" />
          </div>
          <div class="space-y-2">
            <Label for="card-cvc">{{ t('admin.paymentCards.form.cvc') }}</Label>
            <Input id="card-cvc" v-model="form.cvc" type="password" class="font-mono" autocomplete="off" placeholder="123" />
          </div>
          <div class="space-y-2 sm:col-span-2">
            <Label for="card-holder">{{ t('admin.paymentCards.form.holder') }}</Label>
            <Input id="card-holder" v-model="form.holder" placeholder="JOHN DOE" />
          </div>
          <div class="space-y-2">
            <Label for="card-country">{{ t('admin.paymentCards.form.country') }}</Label>
            <Input id="card-country" v-model="form.country" class="font-mono" placeholder="US" />
          </div>
          <div class="space-y-2">
            <Label for="card-state">{{ t('admin.paymentCards.form.state') }}</Label>
            <Input id="card-state" v-model="form.state" placeholder="Oregon" />
          </div>
          <div class="space-y-2">
            <Label for="card-postal">{{ t('admin.paymentCards.form.postal') }}</Label>
            <Input id="card-postal" v-model="form.postal_code" class="font-mono" placeholder="97201" />
          </div>
          <div class="space-y-2">
            <Label for="card-city">{{ t('admin.paymentCards.form.city') }}</Label>
            <Input id="card-city" v-model="form.city" placeholder="Portland" />
          </div>
          <div class="space-y-2 sm:col-span-2">
            <Label for="card-line1">{{ t('admin.paymentCards.form.line1') }}</Label>
            <Input id="card-line1" v-model="form.line1" />
          </div>
          <div class="space-y-2">
            <Label>{{ t('admin.paymentCards.form.status') }}</Label>
            <Select v-model="form.status">
              <SelectTrigger>
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="active">{{ t('admin.paymentCards.status.active') }}</SelectItem>
                <SelectItem value="paused">{{ t('admin.paymentCards.status.paused') }}</SelectItem>
                <SelectItem value="dead">{{ t('admin.paymentCards.status.dead') }}</SelectItem>
              </SelectContent>
            </Select>
          </div>
          <div class="space-y-2">
            <Label>{{ t('admin.paymentCards.form.threeDS') }}</Label>
            <Select v-model="form.three_ds">
              <SelectTrigger>
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="unknown">{{ t('admin.paymentCards.threeDS.unknown') }}</SelectItem>
                <SelectItem value="none">{{ t('admin.paymentCards.threeDS.none') }}</SelectItem>
                <SelectItem value="required">{{ t('admin.paymentCards.threeDS.required') }}</SelectItem>
              </SelectContent>
            </Select>
          </div>
          <div class="space-y-2 sm:col-span-2">
            <Label for="card-notes">{{ t('admin.paymentCards.form.notes') }}</Label>
            <Input id="card-notes" v-model="form.notes" />
          </div>
        </div>
        <p v-if="editingId" class="mt-3 text-xs text-muted-foreground">
          {{ t('admin.paymentCards.form.editKeepSecret') }}
        </p>
        <div class="mt-6 flex justify-end gap-2">
          <Button variant="outline" @click="formOpen = false">{{ t('admin.common.cancel') }}</Button>
          <Button :disabled="saving" @click="submitForm">
            {{ saving ? t('admin.common.submitting') : editingId ? t('admin.common.save') : t('admin.paymentCards.form.submit') }}
          </Button>
        </div>
      </DialogContent>
    </Dialog>



    <Dialog v-model:open="payOpen">
      <DialogContent class="max-w-lg">
        <DialogHeader>
          <DialogTitle>{{ t('admin.paymentCards.pay.title') }}</DialogTitle>
        </DialogHeader>
        <div class="space-y-4">
          <p class="text-xs text-muted-foreground">
            {{ payTarget ? payTarget.number_masked : '-' }} · {{ t('admin.paymentCards.pay.hint') }}
          </p>
          <div class="space-y-2">
            <Label for="pay-credential">{{ t('admin.paymentCards.pay.credential') }}</Label>
            <Textarea
              id="pay-credential"
              v-model="payForm.credential"
              rows="3"
              autocomplete="off"
              :placeholder="t('admin.paymentCards.pay.credentialPlaceholder')"
            />
            <p class="text-xs text-muted-foreground">{{ t('admin.paymentCards.pay.credentialHint') }}</p>
          </div>
          <div class="space-y-2">
            <Label for="pay-amount">{{ t('admin.paymentCards.pay.amount') }}</Label>
            <Input id="pay-amount" v-model.number="payForm.expect_amount" class="font-mono" type="number" />
            <p class="text-xs text-muted-foreground">{{ t('admin.paymentCards.pay.amountHint') }}</p>
          </div>
          <div v-if="payResult" class="space-y-2 rounded-md border p-3 text-sm">
            <p class="font-medium">
              {{ payResult.ok ? t('admin.paymentCards.pay.ok') : t('admin.paymentCards.pay.failed') }}
            </p>
            <dl class="grid grid-cols-[110px_1fr] gap-1 text-xs">
              <dt class="text-muted-foreground">{{ t('admin.paymentCards.pay.fields.status') }}</dt>
              <dd>{{ payResult.status || '-' }}</dd>
              <dt class="text-muted-foreground">{{ t('admin.paymentCards.pay.fields.failure') }}</dt>
              <dd>{{ payResult.failure_code || '-' }}</dd>
              <dt class="text-muted-foreground">{{ t('admin.paymentCards.pay.fields.amount') }}</dt>
              <dd>{{ payResult.amount_display || payResult.amount }}</dd>
              <dt class="text-muted-foreground">{{ t('admin.paymentCards.pay.fields.pm') }}</dt>
              <dd class="font-mono">{{ payResult.payment_method_id || '-' }}</dd>
              <dt class="text-muted-foreground">{{ t('admin.paymentCards.pay.fields.duration') }}</dt>
              <dd>{{ payResult.duration_ms }} ms</dd>
            </dl>
            <p v-if="payResult.error" class="text-xs text-destructive break-all">{{ payResult.error }}</p>
          </div>
        </div>
        <div class="mt-6 flex justify-end gap-2">
          <Button variant="outline" @click="payOpen = false">{{ t('admin.common.cancel') }}</Button>
          <Button :disabled="payRunning" @click="submitPay">
            {{ payRunning ? t('admin.paymentCards.pay.running') : t('admin.paymentCards.pay.submit') }}
          </Button>
        </div>
      </DialogContent>
    </Dialog>

    <Dialog :open="revealOpen" @update:open="(value: boolean) => { if (!value) closeReveal() }">
      <DialogContent class="max-w-md">
        <DialogHeader>
          <DialogTitle>{{ t('admin.paymentCards.reveal.title') }}</DialogTitle>
        </DialogHeader>
        <div v-if="reveal" class="space-y-3">
          <div>
            <p class="text-xs text-muted-foreground">{{ t('admin.paymentCards.form.number') }}</p>
            <p class="font-mono text-base">{{ reveal.number }}</p>
          </div>
          <div class="flex gap-6">
            <div>
              <p class="text-xs text-muted-foreground">{{ t('admin.paymentCards.form.expiry') }}</p>
              <p class="font-mono text-base">{{ reveal.expiry }}</p>
            </div>
            <div>
              <p class="text-xs text-muted-foreground">{{ t('admin.paymentCards.form.cvc') }}</p>
              <p class="font-mono text-base">{{ reveal.cvc }}</p>
            </div>
          </div>
          <div>
            <p class="text-xs text-muted-foreground">{{ t('admin.paymentCards.form.holder') }}</p>
            <p class="text-sm">{{ reveal.holder }}（{{ reveal.brand }}）</p>
          </div>
          <p class="rounded-md border border-amber-200 bg-amber-50 p-2 text-xs text-amber-700">
            {{ t('admin.paymentCards.reveal.warning') }}
          </p>
          <div class="flex justify-end gap-2">
            <Button variant="outline" @click="copyText(reveal.cvc)">{{ t('admin.paymentCards.reveal.copyCvc') }}</Button>
            <Button variant="outline" @click="copyText(reveal.number)">{{ t('admin.paymentCards.reveal.copyNumber') }}</Button>
            <Button @click="closeReveal">{{ t('admin.common.cancel') }}</Button>
          </div>
        </div>
      </DialogContent>
    </Dialog>

    <Dialog v-model:open="resultOpen">
      <DialogContent class="max-w-md">
        <DialogHeader>
          <DialogTitle>{{ t('admin.paymentCards.result.title') }}</DialogTitle>
        </DialogHeader>
        <div class="space-y-4">
          <div class="space-y-2">
            <Label>{{ t('admin.paymentCards.result.label') }}</Label>
            <Select v-model="resultForm.result">
              <SelectTrigger>
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem v-for="option in resultOptions" :key="option.value" :value="option.value">
                  {{ option.label }}
                </SelectItem>
              </SelectContent>
            </Select>
          </div>
          <div class="space-y-2">
            <Label>{{ t('admin.paymentCards.result.threeDSLabel') }}</Label>
            <Select v-model="resultForm.three_ds">
              <SelectTrigger>
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem v-for="option in resultThreeDSOptions" :key="option.value" :value="option.value">
                  {{ option.label }}
                </SelectItem>
              </SelectContent>
            </Select>
          </div>
          <div class="space-y-2">
            <Label for="result-note">{{ t('admin.paymentCards.result.note') }}</Label>
            <Input id="result-note" v-model="resultForm.note" :placeholder="t('admin.paymentCards.result.notePlaceholder')" />
          </div>
        </div>
        <div class="mt-6 flex justify-end gap-2">
          <Button variant="outline" @click="resultOpen = false">{{ t('admin.common.cancel') }}</Button>
          <Button @click="saveResult">{{ t('admin.common.save') }}</Button>
        </div>
      </DialogContent>
    </Dialog>

  </div>
</template>