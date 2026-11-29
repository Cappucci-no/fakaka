import { api } from './client'

// 卡库（paylink 卡池）接口。卡号与 CVV 永远只在 reveal 接口返回，列表与详情
// 都是掩码视图，前端也不缓存明文。

export interface CardPoolBilling {
  country?: string
  state?: string
  postal_code?: string
  line1?: string
  city?: string
  email?: string
}

export interface CardPoolCard {
  id: string
  label?: string
  brand: string
  bin: string
  last4: string
  number_masked: string
  exp_month: number
  exp_year: number
  expiry: string
  expired: boolean
  holder: string
  billing?: CardPoolBilling
  status: string
  three_ds: string
  notes?: string
  usage_count: number
  last_result?: string
  last_used_at?: string | null
  created_at: string
  updated_at: string
}

export interface CardPoolReveal {
  id: string
  brand: string
  number: string
  expiry: string
  exp_month: number
  exp_year: number
  cvc: string
  holder: string
  billing?: CardPoolBilling
  status: string
  three_ds: string
}

export interface CardPoolEvent {
  card_id?: string
  label?: string
  number_masked?: string
  at: string
  action: string
  note?: string
}

export interface CardPoolPayload {
  label?: string
  number?: string
  expiry?: string
  exp_month?: number
  exp_year?: number
  cvc?: string
  holder?: string
  status?: string
  three_ds?: string
  notes?: string
  billing?: CardPoolBilling
}

export interface CardPoolPayPayload {
  cookie?: string
  access_token?: string
  expect_amount?: number
}

export interface CardPoolPayResult {
  ok: boolean
  status?: string
  failure_code?: string
  card_ref: string
  card_last4: string
  amount: number
  amount_display: string
  paylink?: string
  payment_method_id?: string
  checkout_session_id?: string
  duration_ms: number
  error?: string
}

export interface CardPoolChargeCode {
  id: number
  code_mask: string
  product: string
  status: string
  attempts: number
  card_ref?: string
  note?: string
  used_at?: string
  created_at: string
}

export interface CardPoolChargeCodeIssueResult {
  product: string
  codes: string[]
  masks: string[]
}

export interface CardPoolProxy {
  id: number
  label: string
  scheme: string
  host: string
  port: number
  username: string
  has_password: boolean
  region: string
  status: string
  failures: number
  cooldown_until?: string
  last_ok?: string
  leased: boolean
  notes?: string
  created_at: string
}

export interface CardPoolProxyPayload {
  label?: string
  scheme?: string
  host?: string
  port?: number
  username?: string
  password?: string
  region?: string
  status?: string
  notes?: string
}

export interface CardPoolResultPayload {
  result: string
  three_ds?: string
  note?: string
}

export const cardPoolAPI = {
  listCards: (params?: Record<string, unknown>) => api.get('/admin/payment-cards', { params }),
  getCard: (id: string) => api.get(`/admin/payment-cards/${id}`),
  createCard: (payload: CardPoolPayload) => api.post('/admin/payment-cards', payload),
  updateCard: (id: string, payload: CardPoolPayload) => api.patch(`/admin/payment-cards/${id}`, payload),
  deleteCard: (id: string) => api.delete(`/admin/payment-cards/${id}`),
  revealCard: (id: string) => api.post(`/admin/payment-cards/${id}/reveal`),
  recordResult: (id: string, payload: CardPoolResultPayload) => api.post(`/admin/payment-cards/${id}/result`, payload),
  cardEvents: (id: string) => api.get(`/admin/payment-cards/${id}/events`),
  events: (params?: Record<string, unknown>) => api.get('/admin/payment-cards/events', { params }),
  nextCard: () => api.get('/admin/payment-cards/next'),
  payCard: (id: string, payload: CardPoolPayPayload) => api.post(`/admin/payment-cards/${id}/pay`, payload),
  issueChargeCodes: (payload: { count: number; note?: string; product?: string }) =>
    api.post('/admin/charge-codes', payload),
  listChargeCodes: (params?: Record<string, unknown>) => api.get('/admin/charge-codes', { params }),
  voidChargeCode: (id: number) => api.post(`/admin/charge-codes/${id}/void`),
  listProxies: () => api.get('/admin/egress-proxies'),
  createProxy: (payload: CardPoolProxyPayload) => api.post('/admin/egress-proxies', payload),
  updateProxy: (id: number, payload: CardPoolProxyPayload) => api.patch(`/admin/egress-proxies/${id}`, payload),
  deleteProxy: (id: number) => api.delete(`/admin/egress-proxies/${id}`),
  testProxy: (id: number) => api.post(`/admin/egress-proxies/${id}/test`),
}