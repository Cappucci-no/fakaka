package paylink

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func newAdminTestServer(t *testing.T) (*httptest.Server, *CardStore) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "cards.json")
	store, err := OpenCardStore(path)
	if err != nil {
		t.Fatalf("打开卡库: %v", err)
	}
	handler, err := NewCardAdminHandler(CardAdminOptions{Store: store, Token: "test-token"})
	if err != nil {
		t.Fatalf("装配后台: %v", err)
	}
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return server, store
}

func adminRequest(t *testing.T, server *httptest.Server, method, path, token string, body any) (*http.Response, []byte) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("编码请求体: %v", err)
		}
		reader = bytes.NewReader(raw)
	}
	request, err := http.NewRequest(method, server.URL+path, reader)
	if err != nil {
		t.Fatalf("构造请求: %v", err)
	}
	if token != "" {
		request.Header.Set("X-Paylink-Token", token)
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := server.Client().Do(request)
	if err != nil {
		t.Fatalf("请求 %s %s: %v", method, path, err)
	}
	defer response.Body.Close()
	payload, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("读响应: %v", err)
	}
	return response, payload
}

func TestCardAdminRequiresToken(t *testing.T) {
	server, _ := newAdminTestServer(t)
	cases := []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodGet, "/api/cards", nil},
		{http.MethodPost, "/api/cards", map[string]any{"number": "4242424242424242"}},
		{http.MethodGet, "/api/cards/card_x", nil},
		{http.MethodPost, "/api/cards/card_x/reveal", nil},
		{http.MethodDelete, "/api/cards/card_x", nil},
	}
	for _, testCase := range cases {
		response, payload := adminRequest(t, server, testCase.method, testCase.path, "", testCase.body)
		if response.StatusCode != http.StatusUnauthorized {
			t.Fatalf("%s %s 未带令牌 = %d，body=%s", testCase.method, testCase.path, response.StatusCode, payload)
		}
	}
	response, _ := adminRequest(t, server, http.MethodGet, "/api/health", "", nil)
	if response.StatusCode != http.StatusUnauthorized {
		t.Fatalf("health 也应要令牌，实际 %d", response.StatusCode)
	}
}

func TestCardAdminCreateListRevealFlow(t *testing.T) {
	server, store := newAdminTestServer(t)

	createBody := map[string]any{
		"label":    "SupayCard 主卡",
		"number":   "5555 5555 5555 4444",
		"expiry":   "12/30",
		"cvc":      "123",
		"holder":   "JOHN DOE",
		"status":   "active",
		"three_ds": "unknown",
		"notes":    "免 KYC",
		"billing": map[string]any{
			"country":     "US",
			"state":       "Oregon",
			"postal_code": "97201",
		},
	}
	response, payload := adminRequest(t, server, http.MethodPost, "/api/cards", "test-token", createBody)
	if response.StatusCode != http.StatusCreated {
		t.Fatalf("新增 = %d，body=%s", response.StatusCode, payload)
	}
	var view CardView
	if err := json.Unmarshal(payload, &view); err != nil {
		t.Fatalf("解析新增响应: %v", err)
	}
	if view.Brand != "mastercard" || view.Bin != "555555" || view.Last4 != "4444" {
		t.Fatalf("新增视图 = %+v", view)
	}
	if strings.Contains(string(payload), "5555555555554444") {
		t.Fatal("新增响应里不该出现完整卡号")
	}

	response, payload = adminRequest(t, server, http.MethodGet, "/api/cards?status=active&q=4444", "test-token", nil)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("列表 = %d，body=%s", response.StatusCode, payload)
	}
	var list struct {
		Cards []CardView `json:"cards"`
		Count int        `json:"count"`
		Total int        `json:"total"`
	}
	if err := json.Unmarshal(payload, &list); err != nil {
		t.Fatalf("解析列表: %v", err)
	}
	if list.Count != 1 || list.Total != 1 || list.Cards[0].ID != view.ID {
		t.Fatalf("列表 = %+v", list)
	}
	if strings.Contains(string(payload), "5555555555554444") {
		t.Fatal("列表里不该出现完整卡号")
	}

	response, payload = adminRequest(t, server, http.MethodGet, "/api/cards/"+view.ID, "test-token", nil)
	if response.StatusCode != http.StatusOK || strings.Contains(string(payload), "5555555555554444") {
		t.Fatalf("单卡视图 = %d，body=%s", response.StatusCode, payload)
	}

	response, payload = adminRequest(t, server, http.MethodPost, "/api/cards/"+view.ID+"/reveal", "test-token", nil)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("reveal = %d，body=%s", response.StatusCode, payload)
	}
	var reveal CardReveal
	if err := json.Unmarshal(payload, &reveal); err != nil {
		t.Fatalf("解析 reveal: %v", err)
	}
	if reveal.Number != "5555555555554444" || reveal.CVC != "123" || reveal.Expiry != "12/30" {
		t.Fatalf("reveal = %+v", reveal)
	}
	if events := store.List(CardFilter{}); len(events) != 1 || events[0].UsageCount != 0 {
		t.Fatalf("reveal 不该算使用次数: %+v", events)
	}

	response, payload = adminRequest(t, server, http.MethodPatch, "/api/cards/"+view.ID, "test-token", map[string]any{
		"status":   "paused",
		"three_ds": "none",
		"billing":  map[string]any{"postal_code": "97205"},
	})
	if response.StatusCode != http.StatusOK {
		t.Fatalf("修改 = %d，body=%s", response.StatusCode, payload)
	}
	var patched CardView
	if err := json.Unmarshal(payload, &patched); err != nil {
		t.Fatalf("解析修改响应: %v", err)
	}
	if patched.Status != CardStatusPaused || patched.ThreeDS != ThreeDSNone {
		t.Fatalf("修改后 = %+v", patched)
	}
	if patched.Billing.PostalCode != "97205" || patched.Billing.State != "Oregon" {
		t.Fatalf("账单地址局部更新 = %+v", patched.Billing)
	}
	if patched.Last4 != "4444" {
		t.Fatalf("卡号被意外改动: %+v", patched)
	}

	response, payload = adminRequest(t, server, http.MethodGet, "/api/cards/"+view.ID+"/events", "test-token", nil)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("流水 = %d，body=%s", response.StatusCode, payload)
	}
	var audit struct {
		Events []CardEvent `json:"events"`
	}
	if err := json.Unmarshal(payload, &audit); err != nil {
		t.Fatalf("解析流水: %v", err)
	}
	actions := make([]string, 0, len(audit.Events))
	for _, event := range audit.Events {
		actions = append(actions, event.Action)
	}
	if strings.Join(actions, ",") != "created,reveal,updated" {
		t.Fatalf("流水 = %v", actions)
	}

	response, payload = adminRequest(t, server, http.MethodPost, "/api/cards/"+view.ID+"/result", "test-token", map[string]any{
		"result":   "succeeded",
		"three_ds": "none",
		"note":     "ChatGPT Plus 成功",
	})
	if response.StatusCode != http.StatusOK {
		t.Fatalf("记录结果 = %d，body=%s", response.StatusCode, payload)
	}
	var result CardView
	if err := json.Unmarshal(payload, &result); err != nil {
		t.Fatalf("解析结果响应: %v", err)
	}
	if result.LastResult != "succeeded" || result.UsageCount != 1 {
		t.Fatalf("结果记录 = %+v", result)
	}

	response, payload = adminRequest(t, server, http.MethodGet, "/api/events?limit=10", "test-token", nil)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("全库流水 = %d，body=%s", response.StatusCode, payload)
	}
	var all struct {
		Events []CardEventEntry `json:"events"`
		Count  int              `json:"count"`
	}
	if err := json.Unmarshal(payload, &all); err != nil {
		t.Fatalf("解析全库流水: %v", err)
	}
	if all.Count != 4 || len(all.Events) != 4 {
		t.Fatalf("全库流水条数 = %+v", all)
	}
	if all.Events[0].NumberMasked == "" || all.Events[0].CardID != view.ID {
		t.Fatalf("流水条目 = %+v", all.Events[0])
	}
	if strings.Contains(string(payload), "5555555555554444") {
		t.Fatal("流水里不该出现完整卡号")
	}

	response, payload = adminRequest(t, server, http.MethodGet, "/api/events?limit=abc", "test-token", nil)
	if response.StatusCode != http.StatusBadRequest {
		t.Fatalf("非法 limit = %d %s", response.StatusCode, payload)
	}

	response, _ = adminRequest(t, server, http.MethodDelete, "/api/cards/"+view.ID, "test-token", nil)
	if response.StatusCode != http.StatusNoContent {
		t.Fatalf("删除 = %d", response.StatusCode)
	}
	response, payload = adminRequest(t, server, http.MethodGet, "/api/cards/"+view.ID, "test-token", nil)
	if response.StatusCode != http.StatusNotFound {
		t.Fatalf("删除后查询 = %d，body=%s", response.StatusCode, payload)
	}
	if store.Count() != 0 {
		t.Fatalf("删除后库内 %d 张", store.Count())
	}
}

func TestCardAdminRejectsBadRequests(t *testing.T) {
	server, _ := newAdminTestServer(t)

	response, payload := adminRequest(t, server, http.MethodPost, "/api/cards", "test-token", map[string]any{
		"number":  "4242424242424241",
		"expiry":  "12/30",
		"cvc":     "123",
		"holder":  "X",
		"unknown": true,
	})
	if response.StatusCode != http.StatusBadRequest {
		t.Fatalf("未知字段应 400，实际 %d，body=%s", response.StatusCode, payload)
	}
	if !strings.Contains(string(payload), "请求体解析失败") {
		t.Fatalf("错误信息 = %s", payload)
	}

	response, payload = adminRequest(t, server, http.MethodPost, "/api/cards", "test-token", map[string]any{
		"number": "4242424242424241",
		"expiry": "12/30",
		"cvc":    "123",
		"holder": "X",
	})
	if response.StatusCode != http.StatusBadRequest || !strings.Contains(string(payload), "Luhn") {
		t.Fatalf("Luhn 失败 = %d %s", response.StatusCode, payload)
	}

	response, payload = adminRequest(t, server, http.MethodPost, "/api/cards/card_missing/reveal", "test-token", nil)
	if response.StatusCode != http.StatusNotFound {
		t.Fatalf("reveal 不存在的卡 = %d %s", response.StatusCode, payload)
	}

	response, payload = adminRequest(t, server, http.MethodGet, "/api/cards/next", "test-token", nil)
	if response.StatusCode != http.StatusNotFound || !strings.Contains(string(payload), "没有可用卡") {
		t.Fatalf("空库选卡 = %d %s", response.StatusCode, payload)
	}
}

func TestCardAdminAcceptsBearerToken(t *testing.T) {
	server, _ := newAdminTestServer(t)
	request, err := http.NewRequest(http.MethodGet, server.URL+"/api/cards", nil)
	if err != nil {
		t.Fatalf("构造请求: %v", err)
	}
	request.Header.Set("Authorization", "Bearer test-token")
	response, err := server.Client().Do(request)
	if err != nil {
		t.Fatalf("请求: %v", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("Bearer 令牌 = %d", response.StatusCode)
	}
}

func TestCardAdminServesConsole(t *testing.T) {
	server, _ := newAdminTestServer(t)
	response, payload := adminRequest(t, server, http.MethodGet, "/", "", nil)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("控制台 = %d", response.StatusCode)
	}
	if contentType := response.Header.Get("Content-Type"); !strings.Contains(contentType, "text/html") {
		t.Fatalf("Content-Type = %s", contentType)
	}
	for _, expected := range []string{"paylink · 卡库管理", "/api/cards", "持卡人", "审计流水", "新增卡片", "#/events"} {
		if !strings.Contains(string(payload), expected) {
			t.Fatalf("控制台缺少 %q", expected)
		}
	}
}

func TestNewCardAdminHandlerValidatesOptions(t *testing.T) {
	store := newTestStore(t)
	if _, err := NewCardAdminHandler(CardAdminOptions{Store: store}); err == nil {
		t.Fatal("缺令牌应报错")
	}
	if _, err := NewCardAdminHandler(CardAdminOptions{Token: "x"}); err == nil {
		t.Fatal("缺卡库应报错")
	}
	if _, err := NewCardAdminHandler(CardAdminOptions{Store: store, Token: "  "}); err == nil {
		t.Fatal("空白令牌应报错")
	}
}
