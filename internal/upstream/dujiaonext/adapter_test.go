package dujiaonext

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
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
	return New(&siteconnectiondomain.Connection{BaseURL: server.URL, ApiKey: "key", ApiSecret: "secret"}, t.TempDir())
}

// 旧版上游没有分类接口，应降级成 Supported=false 而不是让整个导入失败。
func TestListCategoriesFallsBackWhenUnsupported(t *testing.T) {
	adapter := newTestAdapter(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"ok":false,"error_code":"not_found","error_message":"not found"}`))
	})
	result, err := adapter.ListCategories(context.Background())
	if err != nil {
		t.Fatalf("expected graceful fallback, got %v", err)
	}
	if result.Supported {
		t.Fatal("expected Supported=false for upstream without categories API")
	}
}

// 上游软删商品的错误码要归一化成哨兵错误，同步流程才能把本地商品下线。
func TestGetProductMapsDeletedCodeToSentinel(t *testing.T) {
	adapter := newTestAdapter(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"ok":false,"error_code":"product_deleted","error_message":"deleted"}`))
	})
	if _, err := adapter.GetProduct(context.Background(), 1); !errors.Is(err, upstream.ErrUpstreamProductDeleted) {
		t.Fatalf("expected ErrUpstreamProductDeleted, got %v", err)
	}
}

// 余额不足这类明确拒绝应按业务失败返回（OK=false + 错误码），而不是当成网络错误重试。
func TestCreateOrderReturnsBusinessFailure(t *testing.T) {
	adapter := newTestAdapter(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusPaymentRequired)
		_, _ = w.Write([]byte(`{"ok":false,"error_code":"insufficient_balance","error_message":"wallet balance is not enough"}`))
	})
	resp, err := adapter.CreateOrder(context.Background(), upstream.CreateUpstreamOrderReq{SKUID: 1, Quantity: 1, DownstreamOrderNo: "L-1"})
	if err != nil {
		t.Fatalf("business failure must not surface as error: %v", err)
	}
	if resp.OK {
		t.Fatal("expected OK=false")
	}
	if resp.ErrorCode != "insufficient_balance" {
		t.Fatalf("unexpected error code %q", resp.ErrorCode)
	}
}

// 取消被上游以 cancel_not_allowed 拒绝时，要能被上层识别为「不可重试」。
func TestCancelOrderMapsRefusedToSentinel(t *testing.T) {
	adapter := newTestAdapter(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"ok":false,"error_code":"cancel_not_allowed","error_message":"order already paid"}`))
	})
	if err := adapter.CancelOrder(context.Background(), 1); !errors.Is(err, upstream.ErrUpstreamCancelNotAllowed) {
		t.Fatalf("expected ErrUpstreamCancelNotAllowed, got %v", err)
	}
}
