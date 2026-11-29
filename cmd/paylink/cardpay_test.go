package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Fakaka/internal/paylink"
)

// seedCard 往临时卡库里塞一张卡，返回卡 ID。
func seedCard(t *testing.T, path string) string {
	t.Helper()
	store, err := paylink.OpenCardStore(path)
	if err != nil {
		t.Fatalf("打开卡库: %v", err)
	}
	view, err := store.Create(paylink.CardInput{
		Label:   "RDVCC-US-VISA-4242",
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
	return view.ID
}

// fakeStripeServer 是命令行测试用的最小 12 步后端（只覆盖卡直付的成功路径）。
func fakeStripeServer(t *testing.T, confirmStatus string) *httptest.Server {
	t.Helper()
	handler := http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		write := func(payload any) {
			writer.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(writer).Encode(payload)
		}
		switch {
		case request.URL.Path == "/api/auth/session":
			write(map[string]any{"accessToken": "eyJhbGciOiJSUzI1NiJ9.eyJzdWIiOiJ0ZXN0In0.c2ln"})
		case request.URL.Path == "/backend-api/payments/checkout":
			write(map[string]any{
				"checkout_session_id":  "cs_test",
				"publishable_key":      "pk_test",
				"payment_method_types": []string{"card"},
			})
		case strings.HasSuffix(request.URL.Path, "/init"):
			write(map[string]any{
				"session_id":           "cs_test",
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
			write(map[string]any{"id": "pm_test", "type": "card"})
		case strings.HasSuffix(request.URL.Path, "/confirm"):
			write(map[string]any{"status": confirmStatus})
		case request.URL.Path == "/v1/payment_pages/cs_test":
			write(map[string]any{"status": confirmStatus})
		default:
			writer.WriteHeader(http.StatusNotFound)
			write(map[string]any{"error": "unknown path " + request.URL.Path})
		}
	})
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return server
}

func TestCardDryRunResolvesCardFromStore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cards.json")
	id := seedCard(t, path)

	var stdout, stderr bytes.Buffer
	code := run(context.Background(), []string{
		"-dry-run", "-cards", path, "-card", id, "-quiet",
	}, &stdout, &stderr)
	if code != exitOK {
		t.Fatalf("exit = %d, stderr = %s", code, stderr.String())
	}
	combined := stdout.String() + stderr.String()
	if !strings.Contains(combined, "ph_card") {
		t.Fatalf("干跑未解析出 ph_card 档案: %s", combined)
	}
	if strings.Contains(combined, "4242424242424242") || strings.Contains(combined, "123\n") {
		t.Fatalf("干跑输出泄露了卡号或 CVV: %s", combined)
	}
	if !strings.Contains(combined, "PH 默认断言 98214") {
		t.Fatalf("干跑未提示默认金额断言: %s", combined)
	}

	store, err := paylink.OpenCardStore(path)
	if err != nil {
		t.Fatalf("重开卡库: %v", err)
	}
	view, err := store.Get(id)
	if err != nil {
		t.Fatalf("读卡: %v", err)
	}
	if view.UsageCount != 0 || view.LastResult != "" {
		t.Fatalf("干跑不该回写结果: usage=%d last=%q", view.UsageCount, view.LastResult)
	}
}

func TestCardInlineFlagsDryRun(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run(context.Background(), []string{
		"-dry-run", "-quiet",
		"-card-number", "4242 4242 4242 4242", "-card-expiry", "12/30",
		"-card-cvc", "123", "-card-holder", "ALICE TEST",
		"-expect-amount", "98214",
	}, &stdout, &stderr)
	if code != exitOK {
		t.Fatalf("exit = %d, stderr = %s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "ph_card") {
		t.Fatalf("未按卡直付解析档案: %s", stdout.String())
	}
	if strings.Contains(stdout.String(), "4242424242424242") {
		t.Fatal("干跑输出泄露了卡号")
	}
}

func TestCardFlagsRejectWrongProfile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cards.json")
	id := seedCard(t, path)
	var stdout, stderr bytes.Buffer
	code := run(context.Background(), []string{
		"-dry-run", "-cards", path, "-card", id, "-profile", "gcash", "-quiet",
	}, &stdout, &stderr)
	if code != exitUsage {
		t.Fatalf("exit = %d，期望 usage，stderr = %s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "card 类档案") {
		t.Fatalf("错误提示 = %s", stderr.String())
	}
}

func TestCardInlineRejectsBadNumber(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run(context.Background(), []string{
		"-dry-run", "-quiet",
		"-card-number", "4242424242424241", "-card-expiry", "12/30",
		"-card-cvc", "123", "-card-holder", "ALICE TEST",
	}, &stdout, &stderr)
	if code != exitUsage {
		t.Fatalf("exit = %d，期望 usage，stderr = %s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "Luhn") {
		t.Fatalf("错误提示 = %s", stderr.String())
	}
}

func TestCardRunWritesResultBackToStore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cards.json")
	id := seedCard(t, path)
	server := fakeStripeServer(t, "succeeded")

	var stdout, stderr bytes.Buffer
	code := run(context.Background(), []string{
		"-quiet", "-cards", path, "-card", id,
		"-cookie", "__Secure-next-auth.session-token=test",
		"-oai-base", server.URL, "-stripe-base", server.URL,
		"-expect-amount", "98214",
	}, &stdout, &stderr)
	if code != exitOK {
		t.Fatalf("exit = %d\nstdout=%s\nstderr=%s", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), "failure      : succeeded") {
		t.Fatalf("摘要缺少失败码: %s", stdout.String())
	}

	store, err := paylink.OpenCardStore(path)
	if err != nil {
		t.Fatalf("重开卡库: %v", err)
	}
	reveal, err := store.Get(id)
	if err != nil {
		t.Fatalf("读卡: %v", err)
	}
	if reveal.LastResult != paylink.FailureSucceeded || reveal.UsageCount != 1 {
		t.Fatalf("卡库回写 = last=%q usage=%d", reveal.LastResult, reveal.UsageCount)
	}
	if reveal.ThreeDS != paylink.ThreeDSNone {
		t.Fatalf("成功应记 3DS=none，实际 %q", reveal.ThreeDS)
	}
}

func TestCardRunRecordsThreeDSBranch(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cards.json")
	id := seedCard(t, path)
	server := fakeStripeServer(t, "requires_action")

	var stdout, stderr bytes.Buffer
	code := run(context.Background(), []string{
		"-quiet", "-cards", path, "-card", id,
		"-cookie", "__Secure-next-auth.session-token=test",
		"-oai-base", server.URL, "-stripe-base", server.URL,
		"-expect-amount", "98214",
	}, &stdout, &stderr)
	if code != exitFlowFail {
		t.Fatalf("3DS 分支 exit = %d，期望 %d\nstdout=%s", code, exitFlowFail, stdout.String())
	}
	store, err := paylink.OpenCardStore(path)
	if err != nil {
		t.Fatalf("重开卡库: %v", err)
	}
	view, err := store.Get(id)
	if err != nil {
		t.Fatalf("读卡: %v", err)
	}
	if view.LastResult != paylink.FailureAuthenticationRequired {
		t.Fatalf("卡库结果 = %q，期望 %s", view.LastResult, paylink.FailureAuthenticationRequired)
	}
	if view.ThreeDS != paylink.ThreeDSRequired {
		t.Fatalf("3DS 观测 = %q", view.ThreeDS)
	}
}
