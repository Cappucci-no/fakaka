<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { autoChargeAPI, type AutoChargeRedeemResult } from '@/api/autocharge'

const { t } = useI18n()

const code = ref('')
const session = ref('')
const running = ref(false)
const errorMessage = ref('')
const result = ref<AutoChargeRedeemResult | null>(null)

const canSubmit = computed(() => !running.value && code.value.trim().length >= 8 && session.value.trim().length > 0)

const steps = computed(() => [
  t('autoCharge.steps.code'),
  t('autoCharge.steps.session'),
  t('autoCharge.steps.submit'),
])

const submit = async () => {
  if (!canSubmit.value) return
  running.value = true
  errorMessage.value = ''
  result.value = null
  try {
    const response = await autoChargeAPI.redeem({
      code: code.value.trim(),
      session: session.value.trim(),
    })
    result.value = (response.data as { data: AutoChargeRedeemResult }).data
    // 登录态只用于这一次请求，成功后立即从输入框清掉。
    session.value = ''
  } catch (error) {
    errorMessage.value = error instanceof Error ? error.message : String(error)
  } finally {
    running.value = false
  }
}

const resetForm = () => {
  code.value = ''
  session.value = ''
  result.value = null
  errorMessage.value = ''
}
</script>

<template>
  <div class="min-h-screen bg-background pb-16 pt-24 text-foreground">
    <div class="container mx-auto max-w-3xl px-4">
      <div class="mb-6">
        <h1 class="text-[28px] font-bold tracking-tight md:text-[36px]">{{ t('autoCharge.title') }}</h1>
        <p class="mt-2 max-w-2xl text-[16px] leading-relaxed text-muted-foreground">
          {{ t('autoCharge.subtitle') }}
        </p>
      </div>

      <div class="theme-float rounded-[22px] bg-card p-5 md:rounded-[28px] md:p-8">
        <ol class="mb-6 space-y-2">
          <li v-for="(step, index) in steps" :key="index" class="flex items-start gap-3 text-sm text-muted-foreground">
            <span class="mt-0.5 flex h-5 w-5 shrink-0 items-center justify-center rounded-full bg-secondary text-xs font-semibold">
              {{ index + 1 }}
            </span>
            <span>{{ step }}</span>
          </li>
        </ol>

        <div class="space-y-4">
          <div>
            <label class="mb-1 block text-sm font-medium" for="charge-code">{{ t('autoCharge.form.code') }}</label>
            <input
              id="charge-code"
              v-model="code"
              class="w-full rounded-xl border border-border bg-background px-3 py-2 font-mono text-sm uppercase tracking-wider outline-none focus:border-foreground"
              autocomplete="off"
              :placeholder="t('autoCharge.form.codePlaceholder')"
            />
          </div>
          <div>
            <label class="mb-1 block text-sm font-medium" for="charge-session">{{ t('autoCharge.form.session') }}</label>
            <textarea
              id="charge-session"
              v-model="session"
              rows="3"
              class="w-full rounded-xl border border-border bg-background px-3 py-2 font-mono text-sm outline-none focus:border-foreground"
              autocomplete="off"
              :placeholder="t('autoCharge.form.sessionPlaceholder')"
            />
            <p class="mt-1 text-xs text-muted-foreground">{{ t('autoCharge.form.sessionHint') }}</p>
          </div>
        </div>

        <div class="mt-5 flex flex-wrap items-center gap-3">
          <button
            type="button"
            class="rounded-xl bg-foreground px-5 py-2.5 text-sm font-semibold text-background disabled:opacity-50"
            :disabled="!canSubmit"
            @click="submit"
          >
            {{ running ? t('autoCharge.form.running') : t('autoCharge.form.submit') }}
          </button>
          <button type="button" class="rounded-xl border border-border px-4 py-2.5 text-sm" @click="resetForm">
            {{ t('autoCharge.form.reset') }}
          </button>
          <span class="text-xs text-muted-foreground">{{ t('autoCharge.form.timing') }}</span>
        </div>

        <div v-if="errorMessage" class="mt-5 rounded-xl border border-destructive/40 bg-destructive/10 p-4 text-sm">
          {{ errorMessage }}
        </div>

        <div v-if="result" class="mt-5 rounded-xl border border-border p-4 text-sm">
          <p class="mb-2 font-semibold">
            {{ result.ok ? t('autoCharge.result.ok') : t('autoCharge.result.pending') }}
          </p>
          <dl class="grid grid-cols-[120px_1fr] gap-1 text-xs text-muted-foreground">
            <dt>{{ t('autoCharge.result.status') }}</dt>
            <dd class="text-foreground">{{ result.status || '-' }}</dd>
            <dt>{{ t('autoCharge.result.amount') }}</dt>
            <dd class="text-foreground">{{ result.amount_display || '-' }}</dd>
            <dt>{{ t('autoCharge.result.failure') }}</dt>
            <dd class="text-foreground font-mono text-xs">{{ result.failure_code || '-' }}</dd>
          </dl>
          <p v-if="!result.ok" class="mt-2 text-xs text-muted-foreground">{{ t('autoCharge.result.retryHint') }}</p>
        </div>
      </div>

      <p class="mt-6 text-xs leading-relaxed text-muted-foreground">
        {{ t('autoCharge.notice') }}
      </p>
    </div>
  </div>
</template>