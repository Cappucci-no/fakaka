package paylink

import (
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"
)

// cardConfigMutator 给 ph_card 档案补一整套卡直付要素。
func cardConfigMutator() func(*Config) {
	return func(cfg *Config) {
		cfg.Profile = "ph_card"
		cfg.CardNumber = "4242 4242 4242 4242"
		cfg.CardCVC = "123"
		cfg.CardExpMonth = 12
		cfg.CardExpYear = time.Now().Year() + 3
		cfg.CardHolder = "ALICE TEST"
		cfg.BillingName = "ALICE TEST"
		cfg.BillingCountry = "US"
		cfg.BillingState = "Oregon"
		cfg.BillingPostalCode = "97201"
		cfg.BillingCity = "Portland"
		cfg.ExpectedAmount = 98214
	}
}

// newPHCardBackend 把假后端改成 PH/PHP 结账，并放开 card 支付方式。
func newPHCardBackend(t *testing.T) *fakeBackend {
	t.Helper()
	backend := newFakeBackend(t)
	backend.typesByCountry["PH"] = []string{"card"}
	backend.currency = "php"
	backend.amount = 98214
	backend.amountAfterTax = 98214
	return backend
}

func TestPhCardProfileAndCountryLookup(t *testing.T) {
	profile, ok := LookupProfile("ph_card")
	if !ok {
		t.Fatal("缺少 ph_card 档案")
	}
	if profile.Country != "PH" || profile.Currency != "PHP" || profile.StripePMType != "card" {
		t.Fatalf("ph_card = %+v", profile)
	}
	for _, alias := range []string{"card_ph", "phcard", "ph-card"} {
		if _, ok := LookupProfile(alias); !ok {
			t.Fatalf("别名 %q 未命中", alias)
		}
	}
	// PH 现在有两个档案（gcash / ph_card），按国家反查必须稳定且不能随机返回 card。
	for i := 0; i < 20; i++ {
		byCountry, ok := ProfileByCountry("PH")
		if !ok || byCountry.Name != "gcash" {
			t.Fatalf("ProfileByCountry(PH) = %+v, ok=%v，期望稳定命中 gcash", byCountry, ok)
		}
	}
}

func TestCardPaymentMethodCarriesCardFieldsAndBilling(t *testing.T) {
	backend := newPHCardBackend(t)
	backend.confirmReplies = []map[string]any{{"status": "succeeded"}}

	_, result, runErr, output := newTestExtractor(t, backend, cardConfigMutator())
	if runErr != nil {
		t.Fatalf("Run: %v\n%s", runErr, output)
	}
	if !result.OK || result.FailureCode != FailureSucceeded {
		t.Fatalf("结果 ok=%v failure=%q", result.OK, result.FailureCode)
	}
	if result.Paylink != "" {
		t.Fatalf("卡直付不该有跳转链接，得到 %q", result.Paylink)
	}
	if result.CardLast4 != "4242" || result.CardRef != "" {
		t.Fatalf("卡审计字段 = %q / %q", result.CardRef, result.CardLast4)
	}
	if result.ExpectedAmount != 98214 || result.AmountDisplay != "PHP 982.14" {
		t.Fatalf("金额 = %d %q", result.ExpectedAmount, result.AmountDisplay)
	}

	if len(backend.paymentMethodForm) != 1 {
		t.Fatalf("payment_method 调用 %d 次", len(backend.paymentMethodForm))
	}
	form := backend.paymentMethodForm[0]
	if form.Get("type") != "card" {
		t.Fatalf("type = %q", form.Get("type"))
	}
	if form.Get("card[number]") != "4242424242424242" {
		t.Fatalf("card[number] = %q", form.Get("card[number]"))
	}
	if form.Get("card[exp_month]") != "12" {
		t.Fatalf("card[exp_month] = %q", form.Get("card[exp_month]"))
	}
	if form.Get("card[exp_year]") != strconv.Itoa(time.Now().Year()+3) {
		t.Fatalf("card[exp_year] = %q", form.Get("card[exp_year]"))
	}
	if form.Get("card[cvc]") != "123" {
		t.Fatalf("card[cvc] = %q", form.Get("card[cvc]"))
	}
	if form.Get("billing_details[address][country]") != "US" {
		t.Fatalf("账单国家 = %q，应取卡上地址而不是结账区域 PH", form.Get("billing_details[address][country]"))
	}
	if form.Get("billing_details[address][state]") != "Oregon" ||
		form.Get("billing_details[address][postal_code]") != "97201" {
		t.Fatalf("账单地址 = %v", form)
	}
	if strings.Contains(output, "4242424242424242") || strings.Contains(output, `"123"`) {
		t.Fatalf("进度输出里出现了卡号或 CVV: %s", output)
	}
}

func TestCardAmountAssertionBlocksConfirm(t *testing.T) {
	backend := newPHCardBackend(t)
	_, result, runErr, output := newTestExtractor(t, backend, func(cfg *Config) {
		cardConfigMutator()(cfg)
		cfg.ExpectedAmount = 99000 // 故意断言一个错的金额
	})
	if !errors.Is(runErr, ErrPriceMismatch) {
		t.Fatalf("Run 错误 = %v，期望 ErrPriceMismatch\n%s", runErr, output)
	}
	if result.FailureCode != FailurePriceMismatch {
		t.Fatalf("failure code = %q", result.FailureCode)
	}
	if len(backend.confirmForms) != 0 {
		t.Fatalf("断言失败后不该 confirm，实际 %d 次", len(backend.confirmForms))
	}
	if len(backend.paymentMethodForm) != 0 {
		t.Fatalf("断言失败后不该建 payment_method，实际 %d 次", len(backend.paymentMethodForm))
	}
}

func TestCardAuthenticationRequiredBranch(t *testing.T) {
	backend := newPHCardBackend(t)
	backend.confirmReplies = []map[string]any{{
		"status": "requires_action",
		"next_action": map[string]any{
			"type": "use_stripe_sdk",
			"use_stripe_sdk": map[string]any{
				"three_d_secure_2_source": "tds_src_test",
			},
		},
	}}

	_, result, runErr, output := newTestExtractor(t, backend, cardConfigMutator())
	if !errors.Is(runErr, ErrAuthRequired) {
		t.Fatalf("Run 错误 = %v，期望 ErrAuthRequired\n%s", runErr, output)
	}
	if result.FailureCode != FailureAuthenticationRequired {
		t.Fatalf("failure code = %q", result.FailureCode)
	}
	if result.OK {
		t.Fatal("3DS 分支不应算成功")
	}
}

func TestCardDeclinedBranch(t *testing.T) {
	backend := newPHCardBackend(t)
	backend.typesByCountry["PH"] = []string{"card"}
	backend.confirmStatus = 402
	backend.confirmError = "Your card was declined."

	_, result, runErr, output := newTestExtractor(t, backend, cardConfigMutator())
	if runErr == nil {
		t.Fatalf("期望失败，实际成功\n%s", output)
	}
	if !strings.Contains(strings.ToLower(runErr.Error()), "declined") {
		t.Fatalf("错误信息 = %v", runErr)
	}
	if result.FailureCode != FailureCardDeclined {
		t.Fatalf("failure code = %q，期望 %s", result.FailureCode, FailureCardDeclined)
	}
}

func TestPrepareCardRejectsIncompleteCard(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Config)
		expect string
	}{
		{"missing-number", func(c *Config) { c.CardNumber = "" }, "卡号"},
		{"bad-luhn", func(c *Config) { c.CardNumber = "4242424242424241" }, "Luhn"},
		{"missing-cvc", func(c *Config) { c.CardCVC = "" }, "CVV"},
		{"bad-cvc", func(c *Config) { c.CardCVC = "1234" }, "3 位"},
		{"missing-holder", func(c *Config) { c.CardHolder = "" }, "持卡人"},
		{"missing-expiry", func(c *Config) { c.CardExpMonth = 0 }, "有效期"},
		{"expired", func(c *Config) {
			c.CardExpMonth = 1
			c.CardExpYear = time.Now().Year() - 1
		}, "过期"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			cfg := &Config{Profile: "ph_card"}
			cardConfigMutator()(cfg)
			testCase.mutate(cfg)
			if err := cfg.Normalize(); err != nil {
				t.Fatalf("Normalize: %v", err)
			}
			err := cfg.prepareCard()
			if err == nil {
				t.Fatal("期望报错")
			}
			if !strings.Contains(err.Error(), testCase.expect) {
				t.Fatalf("错误 = %q，期望包含 %q", err.Error(), testCase.expect)
			}
		})
	}
}

func TestClassifyCardFailure(t *testing.T) {
	cases := map[string]string{
		`{"error":{"code":"card_declined","decline_code":"generic_decline"}}`:           FailureCardDeclined,
		`{"error":{"code":"incorrect_cvc"}}`:                                            FailureIncorrectCVC,
		`{"error":{"code":"expired_card"}}`:                                             FailureExpiredCard,
		`{"error":{"code":"insufficient_funds"}}`:                                       FailureInsufficientFunds,
		`{"error":{"code":"card_not_supported"}}`:                                       FailureCardNotSupported,
		`{"error":{"code":"authentication_required"}}`:                                  FailureAuthenticationRequired,
		`{"error":{"message":"Your card was declined.","decline_code":"do_not_honor"}}`: FailureCardDeclined,
		`{"error":{"message":"something else"}}`:                                        "",
	}
	for raw, expect := range cases {
		if got := classifyCardFailure(raw); got != expect {
			t.Fatalf("classify(%s) = %q，期望 %q", raw, got, expect)
		}
	}
}

func TestCardSettledStatuses(t *testing.T) {
	for _, status := range []string{"succeeded", "processing", "requires_capture"} {
		if !cardSettled(status) {
			t.Fatalf("%s 应视为已提交", status)
		}
	}
	for _, status := range []string{"", "requires_action", "failed", "canceled", "incomplete"} {
		if cardSettled(status) {
			t.Fatalf("%s 不该视为已提交", status)
		}
	}
}
