<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'
import { cardPoolAPI, type CardPoolProxy } from '@/api/cardPool'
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
const saving = ref(false)
const proxies = ref<CardPoolProxy[]>([])
const form = reactive({
  label: '',
  scheme: 'http',
  host: '',
  port: 8080,
  username: '',
  password: '',
  region: 'PH',
  notes: '',
})

const formatTime = (value?: string) => {
  if (!value) return '-'
  const date = new Date(value)
  return Number.isNaN(date.getTime()) ? value : date.toLocaleString()
}

const load = async () => {
  loading.value = true
  try {
    const response = await cardPoolAPI.listProxies()
    const payload = response.data as { data?: { proxies?: CardPoolProxy[] } }
    proxies.value = payload.data?.proxies ?? []
  } catch (error) {
    notifyError(errorMessage(error))
  } finally {
    loading.value = false
  }
}

const create = async () => {
  saving.value = true
  try {
    await cardPoolAPI.createProxy({
      label: form.label.trim(),
      scheme: form.scheme,
      host: form.host.trim(),
      port: form.port,
      username: form.username.trim(),
      password: form.password,
      region: form.region.trim().toUpperCase(),
      notes: form.notes.trim(),
    })
    notifySuccess(t('admin.paymentCards.proxies.saved'))
    form.label = ''
    form.host = ''
    form.username = ''
    form.password = ''
    await load()
  } catch (error) {
    notifyError(errorMessage(error))
  } finally {
    saving.value = false
  }
}

const toggle = async (proxy: CardPoolProxy) => {
  try {
    await cardPoolAPI.updateProxy(proxy.id, { status: proxy.status === 'active' ? 'paused' : 'active' })
    await load()
  } catch (error) {
    notifyError(errorMessage(error))
  }
}

const test = async (proxy: CardPoolProxy) => {
  try {
    const response = await cardPoolAPI.testProxy(proxy.id)
    const result = (response.data as { data: { ok: boolean; latency_ms: number; error?: string } }).data
    if (result.ok) {
      notifySuccess(t('admin.paymentCards.proxies.testOk', { ms: result.latency_ms }))
    } else {
      notifyError(result.error || t('admin.paymentCards.proxies.testFailed'))
    }
  } catch (error) {
    notifyError(errorMessage(error))
  }
}

const remove = async (proxy: CardPoolProxy) => {
  const confirmed = await confirmAction(t('admin.paymentCards.proxies.confirmDelete'))
  if (!confirmed) return
  try {
    await cardPoolAPI.deleteProxy(proxy.id)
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
      <h1 class="text-2xl font-semibold">{{ t('admin.paymentCards.proxies.title') }}</h1>
      <p class="text-sm text-muted-foreground">{{ t('admin.paymentCards.proxies.hint') }}</p>
    </div>

    <div class="rounded-lg border bg-card p-4">
      <div class="grid gap-3 sm:grid-cols-3">
        <div class="space-y-1">
          <Label for="proxy-label">{{ t('admin.paymentCards.proxies.label') }}</Label>
          <Input id="proxy-label" v-model="form.label" placeholder="ph-slot01" />
        </div>
        <div class="space-y-1">
          <Label for="proxy-host">{{ t('admin.paymentCards.proxies.host') }}</Label>
          <Input id="proxy-host" v-model="form.host" placeholder="gateway.example.com" />
        </div>
        <div class="space-y-1">
          <Label for="proxy-port">{{ t('admin.paymentCards.proxies.port') }}</Label>
          <Input id="proxy-port" v-model.number="form.port" type="number" />
        </div>
        <div class="space-y-1">
          <Label for="proxy-user">{{ t('admin.paymentCards.proxies.username') }}</Label>
          <Input id="proxy-user" v-model="form.username" autocomplete="off" />
        </div>
        <div class="space-y-1">
          <Label for="proxy-pass">{{ t('admin.paymentCards.proxies.password') }}</Label>
          <Input id="proxy-pass" v-model="form.password" type="password" autocomplete="off" />
        </div>
        <div class="space-y-1">
          <Label for="proxy-region">{{ t('admin.paymentCards.proxies.region') }}</Label>
          <Input id="proxy-region" v-model="form.region" class="font-mono" placeholder="PH" />
        </div>
      </div>
      <div class="mt-4 flex justify-end">
        <Button :disabled="saving" @click="create">
          {{ saving ? t('admin.common.submitting') : t('admin.paymentCards.proxies.save') }}
        </Button>
      </div>
    </div>

    <div class="rounded-lg border bg-card">
      <Table>
        <TableHeader>
          <TableRow>
            <TableHead>{{ t('admin.paymentCards.proxies.columns.proxy') }}</TableHead>
            <TableHead>{{ t('admin.paymentCards.proxies.columns.status') }}</TableHead>
            <TableHead>{{ t('admin.paymentCards.proxies.columns.failures') }}</TableHead>
            <TableHead class="text-right">{{ t('admin.paymentCards.columns.actions') }}</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          <TableRow v-if="loading">
            <TableCell colspan="4" class="py-8 text-center text-sm text-muted-foreground">
              {{ t('admin.common.loading') }}
            </TableCell>
          </TableRow>
          <TableRow v-else-if="proxies.length === 0">
            <TableCell colspan="4" class="py-8 text-center text-sm text-muted-foreground">
              {{ t('admin.paymentCards.proxies.empty') }}
            </TableCell>
          </TableRow>
          <TableRow v-for="proxy in proxies" :key="proxy.id">
            <TableCell class="text-xs">
              <div class="font-mono">{{ proxy.scheme }}://{{ proxy.host }}:{{ proxy.port }}</div>
              <div class="text-muted-foreground">
                {{ proxy.label || '-' }} · {{ proxy.region || '-' }}
                <span v-if="proxy.leased"> · {{ t('admin.paymentCards.proxies.leased') }}</span>
              </div>
            </TableCell>
            <TableCell>
              <Badge :variant="proxy.status === 'active' ? 'default' : proxy.status === 'paused' ? 'secondary' : 'destructive'">
                {{ proxy.status }}
              </Badge>
              <div v-if="proxy.cooldown_until" class="mt-1 text-[11px] text-muted-foreground">
                {{ t('admin.paymentCards.proxies.cooldown') }}: {{ formatTime(proxy.cooldown_until) }}
              </div>
            </TableCell>
            <TableCell class="text-xs">{{ proxy.failures }}</TableCell>
            <TableCell class="text-right">
              <Button variant="ghost" size="sm" @click="test(proxy)">{{ t('admin.paymentCards.proxies.test') }}</Button>
              <Button variant="ghost" size="sm" @click="toggle(proxy)">
                {{ proxy.status === 'active' ? t('admin.paymentCards.actions.disable') : t('admin.paymentCards.actions.enable') }}
              </Button>
              <Button variant="ghost" size="sm" class="text-destructive" @click="remove(proxy)">
                {{ t('admin.common.delete') }}
              </Button>
            </TableCell>
          </TableRow>
        </TableBody>
      </Table>
    </div>
  </div>
</template>
