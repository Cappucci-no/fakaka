package kfkshop

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	siteconnectiondomain "github.com/Fakaka/internal/modules/siteconnection/domain"
	"github.com/Fakaka/internal/upstream"
	"github.com/Fakaka/internal/upstream/protocol"
)

func newTestAdapter(t *testing.T, handler http.HandlerFunc) upstream.Adapter {
	t.Helper()
	t.Cleanup(protocol.SetRequestPacing(0, 0))
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return New(&siteconnectiondomain.Connection{BaseURL: server.URL, ApiKey: "kfkey", ApiSecret: "kfsecret"}, t.TempDir())
}

// 该协议没有 /ping：探活回落到商品列表，且请求必须带 kfkshop-* 头（不能混用 Dujiao-Next-*）。
func TestPingFallsBackToProductsWithOwnHeaders(t *testing.T) {
	var gotKey, gotTimestamp, gotSignature, gotDujiao, gotNonce string
	adapter := newTestAdapter(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/upstream/products" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		gotKey = r.Header.Get(headers.APIKey)
		gotTimestamp = r.Header.Get(headers.Timestamp)
		gotSignature = r.Header.Get(headers.Signature)
		gotDujiao = r.Header.Get(protocol.HeaderAPIKey)
		gotNonce = r.Header.Get(protocol.HeaderNonce)
		_, _ = w.Write([]byte(`{"ok":true,"total":0,"items":[],"page":1,"page_size":1}`))
	})

	result, err := adapter.Ping(context.Background())
	if err != nil {
		t.Fatalf("ping failed: %v", err)
	}
	if result.ProtocolVersion != "kfkshop" || result.SiteName == "" {
		t.Fatalf("unexpected ping result: %+v", result)
	}
	if gotKey != "kfkey" {
		t.Fatalf("kfkshop-Api-Key missing: %q", gotKey)
	}
	if gotDujiao != "" {
		t.Fatalf("Dujiao-Next-* header must not be mixed in, got %q", gotDujiao)
	}
	if gotNonce != "" {
		t.Fatalf("legacy protocol must not send nonce header, got %q", gotNonce)
	}
	ts, err := strconv.ParseInt(gotTimestamp, 10, 64)
	if err != nil {
		t.Fatalf("invalid timestamp header %q", gotTimestamp)
	}
	if want := protocol.SignLegacy("kfsecret", http.MethodGet, "/api/v1/upstream/products", ts, nil); gotSignature != want {
		t.Fatalf("signature mismatch: got %q want %q", gotSignature, want)
	}
}

// 钱包扣款失败是 HTTP 200 + ok:false，必须按业务失败返回，而不是当成下单成功。
func TestCreateOrderDetectsBusinessFailureOnHTTP200(t *testing.T) {
	adapter := newTestAdapter(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"ok":false,"order_id":9001,"status":"canceled","error_code":"payment_failed","error_message":"wallet payment failed"}`))
	})
	resp, err := adapter.CreateOrder(context.Background(), upstream.CreateUpstreamOrderReq{SKUID: 1, Quantity: 1, DownstreamOrderNo: "L-1"})
	if err != nil {
		t.Fatalf("business failure must not surface as error: %v", err)
	}
	if resp.OK || resp.ErrorCode != "payment_failed" {
		t.Fatalf("expected payment_failed business failure, got %+v", resp)
	}
}

// 取消被上游以 409 拒绝时，要能被上层识别为不可重试。
func TestCancelOrderConflictIsNotRetryable(t *testing.T) {
	adapter := newTestAdapter(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"ok":false,"error_code":"conflict","error_message":"订单当前状态不允许取消"}`))
	})
	if err := adapter.CancelOrder(context.Background(), 9001); !errors.Is(err, upstream.ErrUpstreamCancelNotAllowed) {
		t.Fatalf("expected ErrUpstreamCancelNotAllowed, got %v", err)
	}
}
