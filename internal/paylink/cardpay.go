package paylink

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// 卡直付的公共逻辑：要素校验、失败码归一、金额断言与结果判定。
//
// 这一层的原则：卡号 / CVV 只停留在内存里，任何日志与结果 JSON 都只出现后四位；
// 失败一律归一成固定的 FailureCode，让卡池回写与失败分诊只看一个字段。

// prepareCard 校验并规范化卡直付要素，缺项时返回 ErrCardRequired。
func (c *Config) prepareCard() error {
	number, err := NormalizeCardNumber(c.CardNumber)
	if err != nil {
		return fmt.Errorf("%w：%v", ErrCardRequired, err)
	}
	if c.CardExpMonth < 1 || c.CardExpMonth > 12 || c.CardExpYear < 2000 {
		return fmt.Errorf("%w：缺少有效期（MM/YY）", ErrCardRequired)
	}
	if err := validateExpiry(c.CardExpMonth, c.CardExpYear, time.Now()); err != nil {
		return err
	}
	if strings.TrimSpace(c.CardCVC) == "" {
		return fmt.Errorf("%w：缺少 CVV", ErrCardRequired)
	}
	cvc, err := NormalizeCVC(c.CardCVC, DetectBrand(number))
	if err != nil {
		return fmt.Errorf("%w：%v", ErrCardRequired, err)
	}
	if strings.TrimSpace(c.CardHolder) == "" {
		return fmt.Errorf("%w：缺少持卡人姓名", ErrCardRequired)
	}
	c.CardNumber = number
	c.CardCVC = cvc
	c.CardLast4 = last4Of(number)
	if c.BillingName == "" {
		c.BillingName = strings.TrimSpace(c.CardHolder)
	}
	return nil
}

// checkAmount 在 confirm 前做金额断言：税务快照必须与预期完全一致，币种也要对上，
// 不满足就弃单（绝不 confirm）。cfg.ExpectedAmount 为 0 表示不校验。
func (e *Extractor) checkAmount(step *stepContext) error {
	if e.cfg.ExpectedAmount <= 0 {
		return nil
	}
	if e.state.ExpectedAmount != e.cfg.ExpectedAmount {
		e.state.FailureCode = FailurePriceMismatch
		err := fmt.Errorf("%w：快照 %d（%s），断言 %d",
			ErrPriceMismatch, e.state.ExpectedAmount, e.state.Currency, e.cfg.ExpectedAmount)
		step.note("%s", err.Error())
		step.fail(err)
		return err
	}
	if want := strings.ToUpper(strings.TrimSpace(e.cfg.Currency)); want != "" {
		if got := strings.ToUpper(e.state.Currency); got != "" && got != want {
			e.state.FailureCode = FailurePriceMismatch
			err := fmt.Errorf("%w：币种 %s，断言 %s", ErrPriceMismatch, got, want)
			step.note("%s", err.Error())
			step.fail(err)
			return err
		}
	}
	step.note("金额断言通过 %d（%s）", e.state.ExpectedAmount, e.state.Currency)
	return nil
}

// noteFailure 从 Stripe 错误响应里识别失败码，写到 state 供结果与卡池回写使用。
func (e *Extractor) noteFailure(err error) {
	var httpErr *HTTPError
	if !errors.As(err, &httpErr) {
		return
	}
	if code := classifyCardFailure(httpErr.Body); code != "" {
		e.state.FailureCode = code
	}
}

// classifyCardFailure 把 Stripe 的 decline / error code 归一成 FailureCode。
func classifyCardFailure(raw string) string {
	text := strings.ToLower(raw)
	switch {
	case strings.Contains(text, "authentication_required"), strings.Contains(text, "three_d_secure"):
		return FailureAuthenticationRequired
	case strings.Contains(text, "incorrect_cvc"), strings.Contains(text, "invalid_cvc"):
		return FailureIncorrectCVC
	case strings.Contains(text, "incorrect_number"), strings.Contains(text, "invalid_number"):
		return FailureIncorrectNumber
	case strings.Contains(text, "expired_card"):
		return FailureExpiredCard
	case strings.Contains(text, "insufficient_funds"):
		return FailureInsufficientFunds
	case strings.Contains(text, "card_not_supported"):
		return FailureCardNotSupported
	case strings.Contains(text, "card_declined"),
		strings.Contains(text, "generic_decline"),
		strings.Contains(text, "do_not_honor"),
		strings.Contains(text, "card_was_declined"),
		strings.Contains(text, "declined"):
		return FailureCardDeclined
	default:
		return ""
	}
}

// cardSettled 判断卡直付是否已经扣款成功（没有 redirect_to_url 的成功形态）。
func cardSettled(status string) bool {
	switch status {
	case "succeeded", "processing", "requires_capture", "paid":
		return true
	default:
		return false
	}
}

// failureCodeForError 给没有显式失败码的错误兜底分类。
func failureCodeForError(err error) string {
	switch {
	case errors.Is(err, ErrAuthRequired):
		return FailureAuthenticationRequired
	case errors.Is(err, ErrPriceMismatch):
		return FailurePriceMismatch
	case errors.Is(err, ErrChannelClosed):
		return FailureChannelClosed
	case errors.Is(err, ErrSessionFailed):
		return FailureSessionFailed
	case errors.Is(err, ErrNoRedirect):
		return FailureNoRedirect
	case errors.Is(err, ErrCardRequired):
		return FailureIncorrectNumber
	default:
		return FailureUnknown
	}
}
