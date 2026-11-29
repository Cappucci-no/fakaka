import { api } from './client'

// 自动充值兑换：用户粘兑换码 + ChatGPT 登录态，后台同步跑一次卡直付。
// 登录态只在这一次请求里用掉，前端不持久化。

export interface AutoChargeRedeemPayload {
    code: string
    session: string
}

export interface AutoChargeRedeemResult {
    ok: boolean
    status?: string
    failure_code?: string
    card_last4?: string
    amount_display?: string
}

export const autoChargeAPI = {
    redeem: (payload: AutoChargeRedeemPayload) => api.post('/public/auto-charge/redeem', payload),
}
