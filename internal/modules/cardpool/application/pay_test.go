package cardpoolapp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Fakaka/internal/paylink"
)

// newPayFake 是最小化的 12 步后端，只覆盖卡直付：成功与 3DS 两种收尾。
func newPayFake(t *testing.T, confirmStatus string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		write := func(payload any) {
			writer.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(writer).Encode(payload)
		}
		switch {
		case request.URL.Path == "/api/auth/session":
			write(map[string]any{"accessToken": "eyJhbGciOiJSUzI1NiJ9.eyJzdWIiOiJ0ZXN0In0.c2ln"})
		case request.URL.Path == "/backend-api/payments/checkout":
			write(map[string]any{
				"checkout_session_id":  "cs_pay",
				"publishable_key":      "pk_test",
				"payment_method_types": []string{"card"},
			})
		case strings.HasSuffix(request.URL.Path, "/init"):
			write(map[string]any{
				"session_id":           "cs_pay",
				"payment_method_types": []string{"card"},
				"snapshot":             map[string]any{"amount_total": 98214, "currency": "php"},
				"payment_method_configuration": map[string]any{
					"merchant_reference_id":          "mri_test",
					"customer_session_client_secret": "cuss_test",
				},
			})
		case strings.HasSuffix(request.URL.Path, "/taxes"),
			strings.HasSuffix(request.URL.Path, "/snapshot"):
			write(map[string]any{"snapshot": map[string]any{"amount_total": 98214}})
		case strings.HasSuffix(request.URL.Path, "/update_tax_region"),
			strings.HasSuffix(request.URL.Path, "/customer"):
			write(map[string]any{"status": "ok"})
		case request.URL.Path == "/v1/payment_methods":
			write(map[string]any{"id": "pm_pay", "type": "card"})
		case strings.HasSuffix(request.URL.Path, "/confirm"):
			write(map[string]any{"status": confirmStatus})
		case request.URL.Path == "/v1/payment_pages/cs_pay":
			write(map[string]any{"status": confirmStatus})
		default:
			writer.WriteHeader(http.StatusNotFound)
			write(map[string]any{"error": "unknown " + request.URL.Path})
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func newPayService(t *testing.T) (*Service, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "cards.json")
	service := NewService(path)
	view, err := service.Create(paylink.CardInput{
		Label:   "RDVCC-US-VISA",
		Number:  "4242 4242 4242 4242",
		Expiry:  "12/30",
		CVC:     "123",
		Holder:  "ALICE TEST",
		Status:  paylink.CardStatusActive,
		ThreeDS: paylink.ThreeDSUnknown,
		Billing: paylink.BillingAddress{Country: "US", State: "Oregon", PostalCode: "97201", City: "Portland"},
	})
	if err != nil {
		t.Fatalf("写入卡库: %v", err)
	}
	return service, view.ID
}

func TestPayWithCardSucceededWritesBack(t *testing.T) {
	service, id := newPayService(t)
	fake := newPayFake(t, "succeeded")

	service.baseURLs = &paylinkBaseURLs{oai: fake.URL, stripe: fake.URL}
	result, err := service.PayWithCard(context.Background(), PayRequest{
		CardID:      id,
		AccessToken: "eyJhbGciOiJSUzI1NiJ9.eyJzdWIiOiJ0ZXN0In0.c2ln",
	})
	if err != nil {
		t.Fatalf("PayWithCard: %v", err)
	}
	if !result.OK || result.FailureCode != paylink.FailureSucceeded {
		t.Fatalf("结果 = %+v", result)
	}
	if result.Amount != 98214 || result.AmountDisplay != "PHP 982.14" {
		t.Fatalf("金额 = %d %q", result.Amount, result.AmountDisplay)
	}
	if result.CardLast4 != "4242" || result.CardRef != id {
		t.Fatalf("卡审计字段 = %q / %q", result.CardLast4, result.CardRef)
	}
	if result.PaymentMethodID != "pm_pay" {
		t.Fatalf("payment_method = %q", result.PaymentMethodID)
	}

	view, err := service.Get(id)
	if err != nil {
		t.Fatalf("读卡: %v", err)
	}
	if view.LastResult != paylink.FailureSucceeded || view.UsageCount != 1 {
		t.Fatalf("回写 = last=%q usage=%d", view.LastResult, view.UsageCount)
	}
	if view.ThreeDS != paylink.ThreeDSNone {
		t.Fatalf("3DS = %q", view.ThreeDS)
	}
}

func TestPayWithCardThreeDSWritesBack(t *testing.T) {
	service, id := newPayService(t)
	fake := newPayFake(t, "requires_action")

	service.baseURLs = &paylinkBaseURLs{oai: fake.URL, stripe: fake.URL}
	result, err := service.PayWithCard(context.Background(), PayRequest{
		CardID: id,
		Cookie: "__Secure-next-auth.session-token=test",
	})
	if err != nil {
		t.Fatalf("PayWithCard: %v", err)
	}
	if result.OK || result.FailureCode != paylink.FailureAuthenticationRequired {
		t.Fatalf("结果 = %+v", result)
	}
	if !strings.Contains(strings.ToLower(result.Error), "3ds") && !strings.Contains(result.Error, "3DS") {
		t.Fatalf("错误信息 = %q", result.Error)
	}

	view, err := service.Get(id)
	if err != nil {
		t.Fatalf("读卡: %v", err)
	}
	if view.LastResult != paylink.FailureAuthenticationRequired || view.ThreeDS != paylink.ThreeDSRequired {
		t.Fatalf("回写 = last=%q 3ds=%q", view.LastResult, view.ThreeDS)
	}
}

func TestProxySucceededAttribution(t *testing.T) {
	if !proxySucceeded(&paylink.Result{OK: true, FailureCode: paylink.FailureSucceeded}, nil) {
		t.Fatal("成功应算代理可用")
	}
	if !proxySucceeded(&paylink.Result{FailureCode: paylink.FailurePriceMismatch}, errors.New("price")) {
		t.Fatal("金额断言失败不是代理的锅")
	}
	if !proxySucceeded(&paylink.Result{FailureCode: paylink.FailureCardDeclined}, &paylink.HTTPError{Status: 402, Body: "declined"}) {
		t.Fatal("Stripe 已回 HTTP 错误说明出口是通的")
	}
	if proxySucceeded(&paylink.Result{FailureCode: paylink.FailureUnknown}, errors.New("dial tcp: connection refused")) {
		t.Fatal("传输层错误应算代理不可用")
	}
}

func TestPayWithCardRequiresCredentials(t *testing.T) {
	service, id := newPayService(t)
	if _, err := service.PayWithCard(context.Background(), PayRequest{CardID: id}); !errors.Is(err, ErrPayCredentials) {
		t.Fatalf("错误 = %v，期望 ErrPayCredentials", err)
	}
}

func TestPayWithCardMissingCard(t *testing.T) {
	service, _ := newPayService(t)
	_, err := service.PayWithCard(context.Background(), PayRequest{
		CardID:      "card_missing",
		AccessToken: "token",
	})
	if !errors.Is(err, paylink.ErrCardNotFound) {
		t.Fatalf("错误 = %v，期望 ErrCardNotFound", err)
	}
}

func TestPayWithCardDoesNotLeakCardNumber(t *testing.T) {
	service, id := newPayService(t)
	fake := newPayFake(t, "succeeded")
	service.baseURLs = &paylinkBaseURLs{oai: fake.URL, stripe: fake.URL}
	result, err := service.PayWithCard(context.Background(), PayRequest{
		CardID:      id,
		AccessToken: "eyJhbGciOiJSUzI1NiJ9.eyJzdWIiOiJ0ZXN0In0.c2ln",
	})
	if err != nil {
		t.Fatalf("PayWithCard: %v", err)
	}
	raw, err := json.Marshal(result)
	if err != nil {
		t.Fatalf("编码结果: %v", err)
	}
	if strings.Contains(string(raw), "4242424242424242") {
		t.Fatalf("结果里出现了完整卡号: %s", raw)
	}
}
