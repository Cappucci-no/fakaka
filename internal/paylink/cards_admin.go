package paylink

import (
	"crypto/subtle"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
)

//go:embed cards_console.html
var cardsConsoleHTML []byte

// CardAdminOptions 配置卡库管理后台。Token 必填：卡库不是公开资源，后台默认
// 只认带令牌的请求，控制台页面本身不含任何数据，可以裸开。
type CardAdminOptions struct {
	Store *CardStore
	Token string
	Logf  func(format string, args ...any)
}

// NewCardAdminHandler 装配管理后台的 HTTP 路由：
//
//	GET    /{$}                  嵌入式控制台
//	GET    /api/health           存活探测
//	GET    /api/cards            列表（可过滤 status / q）
//	POST   /api/cards            新增
//	GET    /api/cards/{id}       单卡视图
//	GET    /api/cards/{id}/events  审计流水
//	PATCH  /api/cards/{id}       局部修改
//	DELETE /api/cards/{id}       删除
//	POST   /api/cards/{id}/reveal  读取明文卡号 / CVV（记审计）
//	POST   /api/cards/{id}/result  记录直付结果与 3DS 分支
//	GET    /api/cards/next       挑一张可用卡
//	GET    /api/events           全库审计流水（时间倒序，limit 默认 200）
//
// 除首页与健康检查外，全部要求 Authorization: Bearer 或 X-Paylink-Token。
func NewCardAdminHandler(opts CardAdminOptions) (http.Handler, error) {
	if opts.Store == nil {
		return nil, errors.New("paylink: 管理后台缺少卡库")
	}
	token := strings.TrimSpace(opts.Token)
	if token == "" {
		return nil, errors.New("paylink: 管理后台必须配置访问令牌（-admin-token 或 PAYLINK_ADMIN_TOKEN）")
	}
	handler := &cardAdminHandler{store: opts.Store, token: token, logf: opts.Logf}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", handler.serveConsole)
	mux.Handle("GET /api/health", handler.wrap(handler.serveHealth))
	mux.Handle("GET /api/cards", handler.wrap(handler.serveList))
	mux.Handle("POST /api/cards", handler.wrap(handler.serveCreate))
	mux.Handle("GET /api/cards/next", handler.wrap(handler.serveNext))
	mux.Handle("GET /api/events", handler.wrap(handler.serveAllEvents))
	mux.Handle("GET /api/cards/{id}", handler.wrap(handler.serveGet))
	mux.Handle("GET /api/cards/{id}/events", handler.wrap(handler.serveEvents))
	mux.Handle("PATCH /api/cards/{id}", handler.wrap(handler.serveUpdate))
	mux.Handle("DELETE /api/cards/{id}", handler.wrap(handler.serveDelete))
	mux.Handle("POST /api/cards/{id}/reveal", handler.wrap(handler.serveReveal))
	mux.Handle("POST /api/cards/{id}/result", handler.wrap(handler.serveResult))
	return mux, nil
}

type cardAdminHandler struct {
	store *CardStore
	token string
	logf  func(format string, args ...any)
}

// cardPayload 是新增 / 修改卡片的请求体，字段与 CardInput 一一对应。
type cardPayload struct {
	Label    string         `json:"label"`
	Number   string         `json:"number"`
	Expiry   string         `json:"expiry"`
	ExpMonth int            `json:"exp_month"`
	ExpYear  int            `json:"exp_year"`
	CVC      string         `json:"cvc"`
	Holder   string         `json:"holder"`
	Billing  BillingAddress `json:"billing"`
	Status   string         `json:"status"`
	ThreeDS  string         `json:"three_ds"`
	Notes    string         `json:"notes"`
}

func (p cardPayload) input() CardInput {
	return CardInput{
		Label:    p.Label,
		Number:   p.Number,
		Expiry:   p.Expiry,
		ExpMonth: p.ExpMonth,
		ExpYear:  p.ExpYear,
		CVC:      p.CVC,
		Holder:   p.Holder,
		Billing:  p.Billing,
		Status:   p.Status,
		ThreeDS:  p.ThreeDS,
		Notes:    p.Notes,
	}
}

type cardResultPayload struct {
	Result  string `json:"result"`
	ThreeDS string `json:"three_ds"`
	Note    string `json:"note"`
}

// wrap 做令牌校验并把请求记成一行（不含任何卡数据）。
func (h *cardAdminHandler) wrap(next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !h.authorized(r) {
			writeJSONError(w, http.StatusUnauthorized, errors.New("缺少或错误的访问令牌"))
			return
		}
		next(w, r)
	})
}

func (h *cardAdminHandler) authorized(r *http.Request) bool {
	provided := strings.TrimSpace(r.Header.Get("X-Paylink-Token"))
	if provided == "" {
		if raw := strings.TrimSpace(r.Header.Get("Authorization")); raw != "" {
			if _, value, ok := strings.Cut(raw, " "); ok {
				provided = strings.TrimSpace(value)
			} else {
				provided = raw
			}
		}
	}
	if provided == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(provided), []byte(h.token)) == 1
}

func (h *cardAdminHandler) serveConsole(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(cardsConsoleHTML)
}

func (h *cardAdminHandler) serveHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "cards": h.store.Count()})
}

func (h *cardAdminHandler) serveList(w http.ResponseWriter, r *http.Request) {
	filter := CardFilter{
		Status: strings.TrimSpace(r.URL.Query().Get("status")),
		Query:  strings.TrimSpace(r.URL.Query().Get("q")),
	}
	cards := h.store.List(filter)
	writeJSON(w, http.StatusOK, map[string]any{"cards": cards, "count": len(cards), "total": h.store.Count()})
}

func (h *cardAdminHandler) serveGet(w http.ResponseWriter, r *http.Request) {
	view, err := h.store.Get(r.PathValue("id"))
	if err != nil {
		writeJSONStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (h *cardAdminHandler) serveAllEvents(w http.ResponseWriter, r *http.Request) {
	limit := 200
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed <= 0 {
			writeJSONError(w, http.StatusBadRequest, fmt.Errorf("paylink: limit 必须是正整数，当前 %q", raw))
			return
		}
		if parsed > 1000 {
			parsed = 1000
		}
		limit = parsed
	}
	events := h.store.AllEvents(limit)
	writeJSON(w, http.StatusOK, map[string]any{"events": events, "count": len(events)})
}

func (h *cardAdminHandler) serveEvents(w http.ResponseWriter, r *http.Request) {
	events, err := h.store.Events(r.PathValue("id"))
	if err != nil {
		writeJSONStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": events})
}

func (h *cardAdminHandler) serveNext(w http.ResponseWriter, _ *http.Request) {
	view, err := h.store.NextActive()
	if err != nil {
		writeJSONError(w, http.StatusNotFound, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (h *cardAdminHandler) serveCreate(w http.ResponseWriter, r *http.Request) {
	var payload cardPayload
	if err := decodeJSONBody(w, r, &payload); err != nil {
		writeJSONError(w, http.StatusBadRequest, err)
		return
	}
	view, err := h.store.Create(payload.input())
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err)
		return
	}
	h.logLine("新增卡片 %s（%s 后四位 %s）", view.ID, view.Brand, view.Last4)
	writeJSON(w, http.StatusCreated, view)
}

func (h *cardAdminHandler) serveUpdate(w http.ResponseWriter, r *http.Request) {
	var payload cardPayload
	if err := decodeJSONBody(w, r, &payload); err != nil {
		writeJSONError(w, http.StatusBadRequest, err)
		return
	}
	view, err := h.store.Update(r.PathValue("id"), payload.input())
	if err != nil {
		writeJSONStoreError(w, err)
		return
	}
	h.logLine("修改卡片 %s（%s）", view.ID, view.Status)
	writeJSON(w, http.StatusOK, view)
}

func (h *cardAdminHandler) serveDelete(w http.ResponseWriter, r *http.Request) {
	if err := h.store.Delete(r.PathValue("id")); err != nil {
		writeJSONStoreError(w, err)
		return
	}
	h.logLine("删除卡片 %s", r.PathValue("id"))
	w.WriteHeader(http.StatusNoContent)
}

func (h *cardAdminHandler) serveReveal(w http.ResponseWriter, r *http.Request) {
	reveal, err := h.store.Reveal(r.PathValue("id"))
	if err != nil {
		writeJSONStoreError(w, err)
		return
	}
	h.logLine("读取明文卡号 %s（%s 后四位 %s）", reveal.ID, reveal.Brand, last4Of(reveal.Number))
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, reveal)
}

func (h *cardAdminHandler) serveResult(w http.ResponseWriter, r *http.Request) {
	var payload cardResultPayload
	if err := decodeJSONBody(w, r, &payload); err != nil {
		writeJSONError(w, http.StatusBadRequest, err)
		return
	}
	view, err := h.store.RecordResult(r.PathValue("id"), payload.Result, payload.ThreeDS, payload.Note)
	if err != nil {
		writeJSONStoreError(w, err)
		return
	}
	h.logLine("记录结果 %s → %s", view.ID, view.LastResult)
	writeJSON(w, http.StatusOK, view)
}

func (h *cardAdminHandler) logLine(format string, args ...any) {
	if h.logf == nil {
		return
	}
	h.logf(format, args...)
}

func decodeJSONBody(w http.ResponseWriter, r *http.Request, target any) error {
	defer r.Body.Close()
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return fmt.Errorf("paylink: 请求体解析失败: %w", err)
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeJSONError(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]any{"error": Redact(err.Error())})
}

// writeJSONStoreError 按错误类型挑状态码：找不到 → 404，其余 → 400。
func writeJSONStoreError(w http.ResponseWriter, err error) {
	if errors.Is(err, ErrCardNotFound) {
		writeJSONError(w, http.StatusNotFound, err)
		return
	}
	if errors.Is(err, ErrCardKeyMismatch) {
		writeJSONError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSONError(w, http.StatusBadRequest, err)
}
