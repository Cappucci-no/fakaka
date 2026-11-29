package paylink

import (
	"encoding/json"
	"testing"
)

func decodeJSON(t *testing.T, raw string) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return out
}

func TestAmountTotalPrefersSnapshot(t *testing.T) {
	raw := `{
		"total_summary": {"total": 2000},
		"amount_total": 2000,
		"snapshot": {"amount_total": 2420}
	}`
	if amount, ok := AmountTotal([]byte(raw)); !ok || amount != 2420 {
		t.Fatalf("amount = %d, ok = %v；应先取 snapshot.amount_total", amount, ok)
	}
	if amount, ok := AmountTotal([]byte(`{"amount_total": 1950}`)); !ok || amount != 1950 {
		t.Fatalf("amount = %d", amount)
	}
	if amount, ok := AmountTotal([]byte(`{"amount_total": "1234"}`)); !ok || amount != 1234 {
		t.Fatalf("字符串金额 = %d", amount)
	}
	if _, ok := AmountTotal([]byte(`{"line_items": []}`)); ok {
		t.Fatal("没有金额时不应返回 ok")
	}
}

func TestRedirectURLShapes(t *testing.T) {
	cases := []string{
		`{"status":"requires_action","next_action":{"type":"redirect_to_url","redirect_to_url":{"url":"https://hooks.stripe.com/redirect/authenticate/a"}}}`,
		`{"payment_intent":{"next_action":{"redirect_to_url":{"url":"https://hooks.stripe.com/redirect/authenticate/b"}}}}`,
		`{"redirect_to_url":{"url":"https://hooks.stripe.com/redirect/authenticate/c"}}`,
		`{"next_action":{"redirect_to_url":"https://hooks.stripe.com/redirect/authenticate/d"}}`,
	}
	expected := []string{
		"https://hooks.stripe.com/redirect/authenticate/a",
		"https://hooks.stripe.com/redirect/authenticate/b",
		"https://hooks.stripe.com/redirect/authenticate/c",
		"https://hooks.stripe.com/redirect/authenticate/d",
	}
	for index, raw := range cases {
		root := decodeJSON(t, raw)
		if got := RedirectURL(root, []byte(raw)); got != expected[index] {
			t.Fatalf("case %d: got %q，期望 %q", index, got, expected[index])
		}
	}
}

func TestRedirectURLFallsBackToRawScan(t *testing.T) {
	raw := `{"weird":{"nested":["x","https://hooks.stripe.com/redirect/authenticate/raw?x=1"]}}`
	root := decodeJSON(t, raw)
	if got := RedirectURL(root, []byte(raw)); got != "https://hooks.stripe.com/redirect/authenticate/raw?x=1" {
		t.Fatalf("兜底扫描失败: %q", got)
	}
	if got := RedirectURL(decodeJSON(t, `{"status":"incomplete"}`), []byte(`{"status":"incomplete"}`)); got != "" {
		t.Fatalf("不该凭空生成链接: %q", got)
	}
}

func TestPickersHandleWrappedPayloads(t *testing.T) {
	wrapped := decodeJSON(t, `{
		"checkout_session": {
			"id": "oaics_wrapped",
			"publishable_key": "pk_live_wrapped",
			"payment_method_types": ["card","twint"]
		}
	}`)
	if got := SessionID(wrapped); got != "oaics_wrapped" {
		t.Fatalf("session = %q", got)
	}
	if got := PublishableKey(wrapped); got != "pk_live_wrapped" {
		t.Fatalf("pk = %q", got)
	}
	if types := PaymentMethodTypes(wrapped); len(types) != 2 || types[1] != "twint" {
		t.Fatalf("types = %v", types)
	}

	initPayload := decodeJSON(t, `{
		"payment_method_configuration": {
			"merchant_reference_id": "mri_1",
			"customer_session_client_secret": "cuss_1"
		},
		"eid": "abc",
		"currency": "bRL"
	}`)
	if got := MerchantReferenceID(initPayload); got != "mri_1" {
		t.Fatalf("mrid = %q", got)
	}
	if got := CustomerSessionSecret(initPayload); got != "cuss_1" {
		t.Fatalf("cuss = %q", got)
	}
	if got := ElementID(initPayload); got != "abc" {
		t.Fatalf("eid = %q", got)
	}
	if got := Currency(initPayload); got != "bRL" {
		t.Fatalf("currency = %q", got)
	}
}

func TestStatusReadsNestedField(t *testing.T) {
	if got := Status(decodeJSON(t, `{"payment_page":{"status":"succeeded"}}`)); got != "succeeded" {
		t.Fatalf("status = %q", got)
	}
	if got := Status(decodeJSON(t, `{"payment_intent":{"status":"processing"}}`)); got != "processing" {
		t.Fatalf("status = %q", got)
	}
	if got := Status(decodeJSON(t, `{}`)); got != "" {
		t.Fatalf("status = %q", got)
	}
}

func TestFormatAmountHandlesZeroDecimalCurrencies(t *testing.T) {
	cases := map[string]string{
		"EUR 2420":   FormatAmount(2420, "eur"),
		"KRW 26400":  FormatAmount(26400, "KRW"),
		"VND 460000": FormatAmount(460000, "vnd"),
		"PHP 990.50": FormatAmount(99050, "PHP"),
	}
	if cases["EUR 2420"] != "EUR 24.20" || cases["KRW 26400"] != "KRW 26400" {
		t.Fatalf("金额格式化错误: %v", cases)
	}
	if cases["VND 460000"] != "VND 460000" || cases["PHP 990.50"] != "PHP 990.50" {
		t.Fatalf("金额格式化错误: %v", cases)
	}
	if got := FormatAmount(0, ""); got != "0" {
		t.Fatalf("空币种 = %q", got)
	}
}
