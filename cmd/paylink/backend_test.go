package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// fakeAdminAPI 只实现 CLI 用到的卡池接口子集。
func fakeAdminAPI(t *testing.T) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		switch {
		case request.URL.Path == "/api/v1/admin/payment-cards" && request.Method == http.MethodGet:
			_ = json.NewEncoder(writer).Encode(map[string]any{
				"status_code": 0,
				"msg":         "success",
				"data": []map[string]any{{
					"id": "card_api1", "brand": "visa", "bin": "424242", "last4": "4242",
					"number_masked": "•••• •••• •••• 4242", "expiry": "12/30",
					"holder": "ALICE", "status": "active", "three_ds": "none",
				}},
				"pagination": map[string]any{"page": 1, "page_size": 500, "total": 1, "total_page": 1},
			})
		case request.URL.Path == "/api/v1/admin/payment-cards" && request.Method == http.MethodPost:
			var body map[string]any
			_ = json.NewDecoder(request.Body).Decode(&body)
			digits := strings.ReplaceAll(fmt.Sprint(body["number"]), " ", "")
			if digits != "4242424242424242" {
				writer.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(writer).Encode(map[string]any{"status_code": 400, "msg": "bad number"})
				return
			}
			_ = json.NewEncoder(writer).Encode(map[string]any{
				"status_code": 0, "msg": "success",
				"data": map[string]any{"id": "card_new", "brand": "visa", "bin": "424242", "last4": "4242",
					"number_masked": "•••• •••• •••• 4242", "expiry": "12/30", "holder": "ALICE"},
			})
		default:
			_ = json.NewEncoder(writer).Encode(map[string]any{"status_code": 404, "msg": "not found"})
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func TestCardsCLIUsesAdminAPI(t *testing.T) {
	server := fakeAdminAPI(t)

	var stdout, stderr bytes.Buffer
	code := run(context.Background(), []string{
		"cards", "list", "-api-base", server.URL, "-api-token", "test-token", "-json",
	}, &stdout, &stderr)
	if code != exitOK {
		t.Fatalf("exit = %d, stderr = %s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "card_api1") || !strings.Contains(stdout.String(), "4242") {
		t.Fatalf("列表输出 = %s", stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	code = run(context.Background(), []string{
		"cards", "add", "-api-base", server.URL, "-api-token", "test-token",
		"-number", "4242 4242 4242 4242", "-expiry", "12/30", "-cvc", "123", "-holder", "ALICE",
	}, &stdout, &stderr)
	if code != exitOK {
		t.Fatalf("add exit = %d, stderr = %s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "card_new") {
		t.Fatalf("add 输出 = %s", stdout.String())
	}
}

func TestCardsCLIAPIRequiresToken(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run(context.Background(), []string{
		"cards", "list", "-api-base", "http://127.0.0.1:1",
	}, &stdout, &stderr)
	if code != exitUsage {
		t.Fatalf("exit = %d，期望 usage", code)
	}
	if !strings.Contains(stderr.String(), "api-token") {
		t.Fatalf("错误提示 = %s", stderr.String())
	}
}

func TestCardsCLIExportRefusedInAPIMode(t *testing.T) {
	server := fakeAdminAPI(t)
	var stdout, stderr bytes.Buffer
	code := run(context.Background(), []string{
		"cards", "export", "-api-base", server.URL, "-api-token", "t", "-out", "/tmp/x.json",
	}, &stdout, &stderr)
	if code != exitUsage {
		t.Fatalf("exit = %d，期望 usage", code)
	}
	if !strings.Contains(stderr.String(), "不再导出明文文件") {
		t.Fatalf("错误提示 = %s", stderr.String())
	}
}
