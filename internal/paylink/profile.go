package paylink

import (
	"fmt"
	"sort"
	"strings"
)

// Profile 描述一个区域性本地支付方式。Name 既是档案键，也是 Stripe 的
// payment_method_types 取值（kakao_pay / momo 等直接沿用 Stripe 的类型名）。
type Profile struct {
	Name string `json:"name"`
	// Country 是 billing_details.country，ISO-3166 两位码。
	Country string `json:"country"`
	// Currency 是 billing_details.currency，ISO-4217 三位码。
	Currency string `json:"currency"`
	// StripePMType 是创建 PaymentMethod 时 type 的取值。
	StripePMType string `json:"stripe_pm_type"`
	// PreConfirm 为 true 时必须先走一次 pre_confirm 握手，否则 confirm 会一直停在
	// incomplete（2026 年观测到的只有 kakao_pay 与 momo）。
	PreConfirm bool `json:"pre_confirm"`
	// Lang / Timezone 喂给 Accept-Language、browser_locale 与 browser_timezone。
	Lang     string `json:"lang"`
	Timezone string `json:"timezone"`
	// RedirectShape 仅作文档用途：确认后用户会落到哪种页面。
	RedirectShape string `json:"redirect_shape"`
	// MonthlyPrice 是 2026-07/08 的挂牌月费参考，仅用于日志核对，不参与计算。
	MonthlyPrice string `json:"monthly_price"`
}

// profiles 对应文章 0x00 那张表，八种区域通道。
var profiles = map[string]Profile{
	"ideal": {
		Name: "ideal", Country: "NL", Currency: "EUR", StripePMType: "ideal",
		Lang: "nl-NL", Timezone: "Europe/Amsterdam",
		RedirectShape: "银行列表选择页", MonthlyPrice: "€20",
	},
	"upi": {
		Name: "upi", Country: "IN", Currency: "INR", StripePMType: "upi",
		Lang: "en-IN", Timezone: "Asia/Kolkata",
		RedirectShape: "VPA 付款确认页", MonthlyPrice: "₹1,950",
	},
	"pix": {
		Name: "pix", Country: "BR", Currency: "BRL", StripePMType: "pix",
		Lang: "pt-BR", Timezone: "America/Sao_Paulo",
		RedirectShape: "PIX 二维码扫码页", MonthlyPrice: "R$99.90",
	},
	"twint": {
		Name: "twint", Country: "CH", Currency: "CHF", StripePMType: "twint",
		Lang: "de-CH", Timezone: "Europe/Zurich",
		RedirectShape: "钱包 App 唤起页", MonthlyPrice: "CHF 20",
	},
	"kakao_pay": {
		Name: "kakao_pay", Country: "KR", Currency: "KRW", StripePMType: "kakao_pay",
		PreConfirm: true,
		Lang:       "ko-KR", Timezone: "Asia/Seoul",
		RedirectShape: "Kakao 授权确认页", MonthlyPrice: "₩26,400",
	},
	"blik": {
		Name: "blik", Country: "PL", Currency: "PLN", StripePMType: "blik",
		Lang: "pl-PL", Timezone: "Europe/Warsaw",
		RedirectShape: "6 位动态码输入页", MonthlyPrice: "zł79.99",
	},
	"momo": {
		Name: "momo", Country: "VN", Currency: "VND", StripePMType: "momo",
		PreConfirm: true,
		Lang:       "vi-VN", Timezone: "Asia/Ho_Chi_Minh",
		RedirectShape: "MoMo 钱包跳转页", MonthlyPrice: "₫460,000",
	},
	"gcash": {
		Name: "gcash", Country: "PH", Currency: "PHP", StripePMType: "gcash",
		Lang: "en-PH", Timezone: "Asia/Manila",
		RedirectShape: "GCash 授权确认页", MonthlyPrice: "₱1,100",
	},
	// ph_card 是卡直付档案：PH 区域 + PHP 计价 + 卡号直付，走的是「平台代扣」
	// 而不是跳转钱包。3DS 视发卡行，需要 OTP 时链路返回 authentication_required。
	"ph_card": {
		Name: "ph_card", Country: "PH", Currency: "PHP", StripePMType: "card",
		Lang: "en-PH", Timezone: "Asia/Manila",
		RedirectShape: "直接扣款（3DS 视发卡行）", MonthlyPrice: "₱1,100",
	},
}

// profileAliases 收一下圈子里常见的叫法。
var profileAliases = map[string]string{
	"ideál":     "ideal",
	"kakao":     "kakao_pay",
	"kakaopay":  "kakao_pay",
	"kakaopay_": "kakao_pay",
	"mo mo":     "momo",
	"gcash_pay": "gcash",
	"blik_code": "blik",
	"card_ph":   "ph_card",
	"phcard":    "ph_card",
	"ph-card":   "ph_card",
}

// LookupProfile 按档案键取配置，未命中时会退化到国家码匹配。
func LookupProfile(key string) (Profile, bool) {
	normalized := strings.ToLower(strings.TrimSpace(key))
	if normalized == "" {
		return Profile{}, false
	}
	if alias, ok := profileAliases[normalized]; ok {
		normalized = alias
	}
	if profile, ok := profiles[normalized]; ok {
		return profile, true
	}
	return ProfileByCountry(strings.ToUpper(key))
}

// ProfileByCountry 用国家码反查档案。同一国家有多个档案（PH 有 gcash 与 ph_card）
// 时按档案键排序取第一个，保证结果稳定，不受 map 迭代顺序影响；要卡直付请显式
// 传 -profile ph_card。
func ProfileByCountry(country string) (Profile, bool) {
	target := strings.ToUpper(strings.TrimSpace(country))
	for _, key := range ProfileKeys() {
		if profiles[key].Country == target {
			return profiles[key], true
		}
	}
	return Profile{}, false
}

// DefaultProfile 返回缺省档案：荷兰 iDEAL，也是社区脚本最常用的起点。
func DefaultProfile() Profile { return profiles["ideal"] }

// AllProfiles 按国家码排序返回全部档案。
func AllProfiles() []Profile {
	out := make([]Profile, 0, len(profiles))
	for _, profile := range profiles {
		out = append(out, profile)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Country < out[j].Country })
	return out
}

// ProfileKeys 返回全部档案键，用于错误提示。
func ProfileKeys() []string {
	out := make([]string, 0, len(profiles))
	for key := range profiles {
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}

// Describe 输出一行可读摘要，detect 模式与 CLI 列表都用它。
func (p Profile) Describe() string {
	preConfirm := "直接 confirm"
	if p.PreConfirm {
		preConfirm = "需 pre_confirm"
	}
	return fmt.Sprintf("%-10s %s/%s  %-10s %-12s %s (%s)",
		p.Name, p.Country, p.Currency, p.StripePMType, preConfirm, p.RedirectShape, p.MonthlyPrice)
}
