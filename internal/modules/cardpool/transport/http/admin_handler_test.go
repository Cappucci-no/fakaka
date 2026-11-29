package cardpoolhttp

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	cardpoolapp "github.com/Fakaka/internal/modules/cardpool/application"

	"github.com/gin-gonic/gin"
)

type apiResponse struct {
	StatusCode int             `json:"status_code"`
	Msg        string          `json:"msg"`
	Data       json.RawMessage `json:"data"`
	Pagination struct {
		Page      int   `json:"page"`
		PageSize  int   `json:"page_size"`
		Total     int64 `json:"total"`
		TotalPage int   `json:"total_page"`
	} `json:"pagination"`
}

func newTestEngine(t *testing.T) (*gin.Engine, string) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	path := filepath.Join(t.TempDir(), "cards.json")
	engine := gin.New()
	admin := engine.Group("/api/v1/admin")
	RegisterAdminRoutes(admin, NewAdminHandler(cardpoolapp.NewService(path)))
	return engine, path
}

func doRequest(t *testing.T, engine *gin.Engine, method, target string, body any) (int, apiResponse) {
	t.Helper()
	var reader *bytes.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("编码请求体: %v", err)
		}
		reader = bytes.NewReader(raw)
	} else {
		reader = bytes.NewReader(nil)
	}
	request := httptest.NewRequest(method, target, reader)
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, request)
	var payload apiResponse
	if recorder.Body.Len() > 0 {
		if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
			t.Fatalf("解析响应 %s: %v", recorder.Body.String(), err)
		}
	}
	return recorder.Code, payload
}

func createCard(t *testing.T, engine *gin.Engine) string {
	t.Helper()
	httpStatus, payload := doRequest(t, engine, http.MethodPost, "/api/v1/admin/payment-cards", map[string]any{
		"number":   "4242 4242 4242 4242",
		"expiry":   "12/30",
		"cvc":      "123",
		"holder":   "ALICE TEST",
		"label":    "SupayCard 主卡",
		"status":   "active",
		"three_ds": "unknown",
		"billing":  map[string]any{"country": "US", "state": "Oregon", "postal_code": "97201"},
	})
	if httpStatus != http.StatusOK || payload.StatusCode != 0 {
		t.Fatalf("新增失败: http=%d body=%+v", httpStatus, payload)
	}
	var view struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(payload.Data, &view); err != nil {
		t.Fatalf("解析新增视图: %v", err)
	}
	if view.ID == "" {
		t.Fatal("新增未返回 ID")
	}
	if strings.Contains(string(payload.Data), "4242424242424242") {
		t.Fatal("新增响应里出现了完整卡号")
	}
	return view.ID
}

func TestAdminHandlerCreateListRevealFlow(t *testing.T) {
	engine, path := newTestEngine(t)
	id := createCard(t, engine)

	_, payload := doRequest(t, engine, http.MethodGet, "/api/v1/admin/payment-cards?status=active&q=4242", nil)
	if payload.StatusCode != 0 || payload.Pagination.Total != 1 {
		t.Fatalf("列表响应 = %+v", payload)
	}
	var cards []map[string]any
	if err := json.Unmarshal(payload.Data, &cards); err != nil {
		t.Fatalf("解析列表: %v", err)
	}
	if len(cards) != 1 || cards[0]["bin"] != "424242" {
		t.Fatalf("列表 = %+v", cards)
	}
	if strings.Contains(string(payload.Data), "4242424242424242") {
		t.Fatal("列表里出现了完整卡号")
	}

	_, payload = doRequest(t, engine, http.MethodGet, "/api/v1/admin/payment-cards/"+id, nil)
	if payload.StatusCode != 0 {
		t.Fatalf("单卡 = %+v", payload)
	}

	_, payload = doRequest(t, engine, http.MethodPost, "/api/v1/admin/payment-cards/"+id+"/reveal", nil)
	if payload.StatusCode != 0 {
		t.Fatalf("reveal = %+v", payload)
	}
	var reveal struct {
		Number string `json:"number"`
		CVC    string `json:"cvc"`
	}
	if err := json.Unmarshal(payload.Data, &reveal); err != nil {
		t.Fatalf("解析 reveal: %v", err)
	}
	if reveal.Number != "4242424242424242" || reveal.CVC != "123" {
		t.Fatalf("reveal = %+v", reveal)
	}

	_, payload = doRequest(t, engine, http.MethodPatch, "/api/v1/admin/payment-cards/"+id, map[string]any{
		"status":   "paused",
		"three_ds": "required",
	})
	if payload.StatusCode != 0 {
		t.Fatalf("修改 = %+v", payload)
	}
	var patched struct {
		Status  string `json:"status"`
		ThreeDS string `json:"three_ds"`
	}
	if err := json.Unmarshal(payload.Data, &patched); err != nil {
		t.Fatalf("解析修改: %v", err)
	}
	if patched.Status != "paused" || patched.ThreeDS != "required" {
		t.Fatalf("修改后 = %+v", patched)
	}

	_, payload = doRequest(t, engine, http.MethodPost, "/api/v1/admin/payment-cards/"+id+"/result", map[string]any{
		"result":   "authentication_required",
		"three_ds": "required",
		"note":     "ChatGPT Plus",
	})
	if payload.StatusCode != 0 {
		t.Fatalf("记录结果 = %+v", payload)
	}
	var result struct {
		LastResult string `json:"last_result"`
		UsageCount int    `json:"usage_count"`
	}
	if err := json.Unmarshal(payload.Data, &result); err != nil {
		t.Fatalf("解析结果: %v", err)
	}
	if result.LastResult != "authentication_required" || result.UsageCount != 1 {
		t.Fatalf("结果 = %+v", result)
	}

	_, payload = doRequest(t, engine, http.MethodGet, "/api/v1/admin/payment-cards/"+id+"/events", nil)
	if payload.StatusCode != 0 {
		t.Fatalf("单卡流水 = %+v", payload)
	}
	_, payload = doRequest(t, engine, http.MethodGet, "/api/v1/admin/payment-cards/events?limit=10", nil)
	if payload.StatusCode != 0 {
		t.Fatalf("全库流水 = %+v", payload)
	}
	var all struct {
		Events []struct {
			Action string `json:"action"`
		} `json:"events"`
	}
	if err := json.Unmarshal(payload.Data, &all); err != nil {
		t.Fatalf("解析全库流水: %v", err)
	}
	if len(all.Events) != 4 {
		t.Fatalf("全库流水条数 = %d", len(all.Events))
	}

	_, payload = doRequest(t, engine, http.MethodDelete, "/api/v1/admin/payment-cards/"+id, nil)
	if payload.StatusCode != 0 {
		t.Fatalf("删除 = %+v", payload)
	}
	_, payload = doRequest(t, engine, http.MethodGet, "/api/v1/admin/payment-cards/"+id, nil)
	if payload.StatusCode != 404 {
		t.Fatalf("删除后查询 = %+v", payload)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读取卡库: %v", err)
	}
	if strings.Contains(string(raw), "4242424242424242") {
		t.Fatal("卡库文件里出现了明文卡号")
	}
}

func TestAdminHandlerValidationErrors(t *testing.T) {
	engine, _ := newTestEngine(t)

	_, payload := doRequest(t, engine, http.MethodPost, "/api/v1/admin/payment-cards", map[string]any{
		"number": "4242424242424241",
		"expiry": "12/30",
		"cvc":    "123",
		"holder": "X",
	})
	if payload.StatusCode != 400 || !strings.Contains(payload.Msg, "卡片参数") {
		t.Fatalf("Luhn 失败响应 = %+v", payload)
	}

	_, payload = doRequest(t, engine, http.MethodGet, "/api/v1/admin/payment-cards?status=frozen", nil)
	if payload.StatusCode != 400 {
		t.Fatalf("非法状态过滤 = %+v", payload)
	}

	_, payload = doRequest(t, engine, http.MethodGet, "/api/v1/admin/payment-cards/events?limit=abc", nil)
	if payload.StatusCode != 400 {
		t.Fatalf("非法 limit = %+v", payload)
	}

	_, payload = doRequest(t, engine, http.MethodGet, "/api/v1/admin/payment-cards/next", nil)
	if payload.StatusCode != 400 {
		t.Fatalf("空库选卡 = %+v", payload)
	}

	_, payload = doRequest(t, engine, http.MethodPost, "/api/v1/admin/payment-cards/card_missing/result", map[string]any{})
	if payload.StatusCode != 400 {
		t.Fatalf("空结果 = %+v", payload)
	}

	_, payload = doRequest(t, engine, http.MethodPost, "/api/v1/admin/payment-cards/card_missing/pay", map[string]any{})
	if payload.StatusCode != 400 || !strings.Contains(payload.Msg, "登录态") {
		t.Fatalf("缺登录态直付 = %+v", payload)
	}

	_, payload = doRequest(t, engine, http.MethodPost, "/api/v1/admin/payment-cards/card_missing/reveal", nil)
	if payload.StatusCode != 404 {
		t.Fatalf("不存在的卡 reveal = %+v", payload)
	}
}

func TestRegisterAdminRoutesRejectsNilDependencies(t *testing.T) {
	gin.SetMode(gin.TestMode)
	handler := NewAdminHandler(cardpoolapp.NewService("unused.json"))

	t.Run("nil admin", func(t *testing.T) {
		defer func() {
			if recover() == nil {
				t.Fatal("期望 panic")
			}
		}()
		var admin gin.IRoutes
		RegisterAdminRoutes(admin, handler)
	})

	t.Run("nil handler", func(t *testing.T) {
		defer func() {
			if recover() == nil {
				t.Fatal("期望 panic")
			}
		}()
		RegisterAdminRoutes(gin.New().Group(""), nil)
	})
}
