package paylink

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
)

// DetectResult 是一条通道探测结果。探测只走 1-3 步（登录态 → 建单 → init），
// 不创建 PaymentMethod、不 confirm，属于只读侦察。
type DetectResult struct {
	Profile            string   `json:"profile"`
	Country            string   `json:"country"`
	Currency           string   `json:"currency"`
	StripePMType       string   `json:"stripe_pm_type"`
	PreConfirm         bool     `json:"pre_confirm"`
	Available          bool     `json:"available"`
	PaymentMethodTypes []string `json:"payment_method_types,omitempty"`
	Amount             int64    `json:"amount,omitempty"`
	AmountDisplay      string   `json:"amount_display,omitempty"`
	CheckoutSessionID  string   `json:"checkout_session_id,omitempty"`
	Error              string   `json:"error,omitempty"`
}

// Describe 输出一行探测摘要。
func (d DetectResult) Describe() string {
	status := "不可用"
	if d.Available {
		status = "可用  "
	}
	detail := d.Error
	if detail == "" && d.Available {
		detail = fmt.Sprintf("%s / %v", d.AmountDisplay, d.PaymentMethodTypes)
	}
	if detail == "" {
		detail = fmt.Sprintf("可用：%v", d.PaymentMethodTypes)
	}
	preConfirm := ""
	if d.PreConfirm {
		preConfirm = " +pre_confirm"
	}
	return fmt.Sprintf("  %-10s %s/%s  %s%s  %s", d.Profile, d.Country, d.Currency, status, preConfirm, detail)
}

// Detect 逐个档案探测可用性。keys 为空时探测全部档案。
//
// 串行执行是刻意的：并发建单会让同一账号短时间出现多条 open 会话，容易触发风控，
// 也不利于把出口 IP 与日志对齐。
func Detect(ctx context.Context, cfg *Config, keys []string, out io.Writer) ([]DetectResult, error) {
	if cfg == nil {
		return nil, errors.New("paylink: 配置为空")
	}
	if len(keys) == 0 {
		for _, profile := range AllProfiles() {
			keys = append(keys, profile.Name)
		}
	}
	results := make([]DetectResult, 0, len(keys))
	var firstErr error
	for _, key := range keys {
		local := *cfg
		local.Profile = key
		local.Country = ""
		local.Currency = ""
		local.Lang = ""
		local.Timezone = ""
		local.DryRun = false
		extractor, err := NewExtractor(&local, out)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			results = append(results, DetectResult{Profile: key, Error: err.Error()})
			continue
		}
		result, err := extractor.DetectOne(ctx)
		extractor.Close()
		if err != nil && firstErr == nil {
			firstErr = err
		}
		results = append(results, result)
		if out != nil {
			fmt.Fprintln(out, result.Describe())
		}
	}
	allFailed := true
	for _, result := range results {
		if result.Available {
			allFailed = false
			break
		}
	}
	if allFailed && firstErr != nil {
		return results, firstErr
	}
	return results, nil
}

// DetectOne 对当前档案跑一次只读探测。
func (e *Extractor) DetectOne(ctx context.Context) (DetectResult, error) {
	e.rec.Reset()
	result := DetectResult{
		Profile:      e.profile.Name,
		Country:      e.cfg.Country,
		Currency:     e.cfg.Currency,
		StripePMType: e.profile.StripePMType,
		PreConfirm:   e.profile.PreConfirm,
	}
	if err := e.stepSession(ctx); err != nil {
		result.Error = Redact(err.Error())
		return result, err
	}
	if err := e.stepCreateCheckout(ctx); err != nil {
		result.Error = Redact(err.Error())
		return result, err
	}
	if err := e.stepInit(ctx); err != nil {
		// init 阶段报通道未开放，属于探测结论而不是异常。
		if errors.Is(err, ErrChannelClosed) {
			result.PaymentMethodTypes = e.state.PaymentMethodTypes
			result.CheckoutSessionID = e.state.SessionID
			result.Error = strings.TrimPrefix(err.Error(), ErrChannelClosed.Error()+"：")
			return result, nil
		}
		result.CheckoutSessionID = e.state.SessionID
		result.Error = Redact(err.Error())
		return result, err
	}
	result.Available = true
	result.PaymentMethodTypes = e.state.PaymentMethodTypes
	result.Amount = e.state.ExpectedAmount
	result.AmountDisplay = FormatAmount(e.state.ExpectedAmount, e.state.Currency)
	result.CheckoutSessionID = e.state.SessionID
	return result, nil
}
