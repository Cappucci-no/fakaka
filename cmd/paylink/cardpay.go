package main

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/Fakaka/internal/paylink"
)

// defaultPHCardAmount 是 PH 区 ChatGPT Plus 的税后金额（₱982.14，最小单位 98214）。
// 只在卡直付且用户没有显式给 -expect-amount 时作为默认断言值；价格一变，断言失败
// 会直接弃单，不会扣错金额。
const defaultPHCardAmount int64 = 98214

// resolveProfile 决定档案：显式 -profile 优先；只给卡不给我档案时按卡直付取 ph_card。
func (o *options) resolveProfile() string {
	if o.profile != "" {
		return o.profile
	}
	if o.cardID != "" || strings.TrimSpace(o.cardNumber) != "" {
		return "ph_card"
	}
	return ""
}

// applyCard 把卡库里的卡（或直接给的卡号）填进配置，并把账单地址一起补上。
// 卡库路径不存在或密钥不对时直接报错，不带着半张卡去跑链路。
// cardBackend 选择卡库来源：配置了 -api-base 走主站 API，否则读本地文件。
func (o *options) cardBackend() (cardBackend, error) {
	if strings.TrimSpace(o.apiBase) != "" {
		if strings.TrimSpace(o.apiToken) == "" {
			return nil, errors.New("API 模式需要 -api-token（或 PAYLINK_API_TOKEN）")
		}
		return newAPIBackend(o.apiBase, o.apiToken), nil
	}
	store, err := paylink.OpenCardStore(o.cardPath)
	if err != nil {
		return nil, fmt.Errorf("打开卡库失败: %w", err)
	}
	return store, nil
}

func (o *options) applyCard(cfg *paylink.Config, stderr io.Writer) error {
	hasCard := o.cardID != "" || strings.TrimSpace(o.cardNumber) != ""
	if !hasCard {
		return nil
	}
	profile := cfg.Profile
	if profile != "" {
		resolved, ok := paylink.LookupProfile(profile)
		if ok && resolved.StripePMType != "card" {
			return fmt.Errorf("卡直付需要 card 类档案（ph_card），当前档案 %q 是 %s", profile, resolved.StripePMType)
		}
	}

	if o.cardID != "" {
		backend, err := o.cardBackend()
		if err != nil {
			return err
		}
		reveal, err := backend.Reveal(o.cardID)
		if err != nil {
			return fmt.Errorf("从卡库取卡失败: %w", err)
		}
		o.backend = backend
		cfg.CardRef = reveal.ID
		cfg.CardNumber = reveal.Number
		cfg.CardExpMonth = reveal.ExpMonth
		cfg.CardExpYear = reveal.ExpYear
		cfg.CardCVC = reveal.CVC
		cfg.CardHolder = reveal.Holder
		fillBillingFromCard(cfg, reveal)
	} else {
		month, year, err := paylink.ParseExpiry(o.cardExpiry)
		if err != nil {
			return err
		}
		cfg.CardNumber = strings.TrimSpace(o.cardNumber)
		cfg.CardExpMonth = month
		cfg.CardExpYear = year
		cfg.CardCVC = strings.TrimSpace(o.cardCVC)
		cfg.CardHolder = strings.TrimSpace(o.cardHolder)
	}
	if cfg.BillingName == "" {
		cfg.BillingName = cfg.CardHolder
	}

	if cfg.ExpectedAmount <= 0 && cfg.Profile == "ph_card" {
		cfg.ExpectedAmount = defaultPHCardAmount
		fmt.Fprintf(stderr, "未指定 -expect-amount，使用 PH 默认断言 %d（₱982.14）\n", defaultPHCardAmount)
	}
	if cfg.ExpectedAmount <= 0 {
		fmt.Fprintln(stderr, "提示：未设置 -expect-amount，本次不做金额断言")
	}
	return nil
}

// fillBillingFromCard 用卡上登记的账单地址补齐配置；显式传入的字段优先。
func fillBillingFromCard(cfg *paylink.Config, reveal paylink.CardReveal) {
	if cfg.BillingCountry == "" {
		cfg.BillingCountry = reveal.Billing.Country
	}
	if cfg.BillingState == "" {
		cfg.BillingState = reveal.Billing.State
	}
	if cfg.BillingPostalCode == "" {
		cfg.BillingPostalCode = reveal.Billing.PostalCode
	}
	if cfg.BillingLine1 == "" {
		cfg.BillingLine1 = reveal.Billing.Line1
	}
	if cfg.BillingCity == "" {
		cfg.BillingCity = reveal.Billing.City
	}
	if cfg.BillingEmail == "" {
		cfg.BillingEmail = reveal.Billing.Email
	}
	if cfg.BillingName == "" {
		cfg.BillingName = reveal.Holder
	}
}

// cardOutcome 把运行结果翻译成卡库的结果码与 3DS 观测。
// 金额断言失败 / 通道未开放不是卡的问题，不回写，避免误伤卡池。
func cardOutcome(result *paylink.Result) (code, threeDS string, ok bool) {
	if result == nil {
		return "", "", false
	}
	code = result.FailureCode
	if result.OK {
		code = paylink.FailureSucceeded
	}
	switch code {
	case paylink.FailurePriceMismatch, paylink.FailureChannelClosed, "":
		return "", "", false
	}
	switch code {
	case paylink.FailureSucceeded:
		threeDS = paylink.ThreeDSNone
	case paylink.FailureAuthenticationRequired:
		threeDS = paylink.ThreeDSRequired
	}
	return code, threeDS, true
}

// recordCardOutcome 把结果写回卡库，让「哪张卡还能用」永远有最新依据。
func recordCardOutcome(o *options, result *paylink.Result, stderr io.Writer) {
	if o.backend == nil {
		return
	}
	code, threeDS, ok := cardOutcome(result)
	if !ok {
		fmt.Fprintf(stderr, "卡库未回写：%s 不属于卡片本身的结果\n", emptyDashString(result.FailureCode))
		return
	}
	note := fmt.Sprintf("profile=%s status=%s amount=%d", result.Profile, result.Status, result.ExpectedAmount)
	view, err := o.backend.RecordResult(o.cardID, code, threeDS, note)
	if err != nil {
		if errors.Is(err, paylink.ErrCardNotFound) {
			fmt.Fprintf(stderr, "卡库回写跳过：%s 已不在卡库中\n", o.cardID)
			return
		}
		fmt.Fprintf(stderr, "卡库回写失败: %v\n", err)
		return
	}
	fmt.Fprintf(stderr, "卡库已更新 %s：结果 %s，3DS %s，累计使用 %d 次，状态 %s\n",
		view.ID, view.LastResult, view.ThreeDS, view.UsageCount, view.Status)
}

func emptyDashString(value string) string {
	if strings.TrimSpace(value) == "" {
		return "-"
	}
	return value
}
