package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/Fakaka/internal/paylink"
)

// cardBackend 是 CLI 卡库操作的抽象：文件版直接读写 cards.json，API 版通过主站
// /admin/card-pool 接口操作 SQLite 里的同一份卡池。生产只用 API 版，文件版保留给
// 离线迁移与断网兜底。
type cardBackend interface {
	Path() string
	Count() int
	List(paylink.CardFilter) []paylink.CardView
	Get(string) (paylink.CardView, error)
	Create(paylink.CardInput) (paylink.CardView, error)
	Update(string, paylink.CardInput) (paylink.CardView, error)
	Delete(string) error
	Reveal(string) (paylink.CardReveal, error)
	RecordResult(string, string, string, string) (paylink.CardView, error)
	Events(string) ([]paylink.CardEvent, error)
	AllEvents(int) []paylink.CardEventEntry
	NextActive() (paylink.CardView, error)
}

// cardFlags 是每个 cards 子命令共用的参数：文件模式用 -cards，API 模式用
// -api-base + -api-token（也可用 PAYLINK_API_BASE / PAYLINK_API_TOKEN）。
type cardFlags struct {
	fs       *flag.FlagSet
	path     *string
	apiBase  *string
	apiToken *string
}

// newCardFlags 建一个 cards 子命令的 FlagSet。
func newCardFlags(name string, stderr io.Writer) *cardFlags {
	fs := flag.NewFlagSet("paylink cards "+name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	return &cardFlags{
		fs:       fs,
		path:     fs.String("cards", paylink.DefaultCardStorePath(), "文件模式卡库路径（未配置 API 时使用）"),
		apiBase:  fs.String("api-base", os.Getenv("PAYLINK_API_BASE"), "主站地址，配置后走 API 管理库里的卡池"),
		apiToken: fs.String("api-token", os.Getenv("PAYLINK_API_TOKEN"), "后台访问令牌（JWT 或 admin API Token）"),
	}
}

// apiMode 表示本次是否走主站 API。
func (f *cardFlags) apiMode() bool { return strings.TrimSpace(*f.apiBase) != "" }

// backend 按参数选择 API 或文件实现，返回退出码与是否继续。
func (f *cardFlags) backend(stderr io.Writer) (cardBackend, int, bool) {
	if f.apiMode() {
		token := strings.TrimSpace(*f.apiToken)
		if token == "" {
			fmt.Fprintln(stderr, "API 模式需要 -api-token（或 PAYLINK_API_TOKEN）")
			return nil, exitUsage, false
		}
		return newAPIBackend(*f.apiBase, token), exitOK, true
	}
	store, err := paylink.OpenCardStore(*f.path)
	if err != nil {
		fmt.Fprintf(stderr, "打开卡库失败: %v\n", err)
		return nil, exitFlowFail, false
	}
	return store, exitOK, true
}

// apiBackend 用主站 admin 接口管理卡池。
type apiBackend struct {
	base  string
	token string
	http  *http.Client
}

func newAPIBackend(base, token string) *apiBackend {
	return &apiBackend{
		base:  strings.TrimRight(strings.TrimSpace(base), "/"),
		token: token,
		http:  &http.Client{Timeout: 30 * time.Second},
	}
}

// apiEnvelope 是主站统一响应结构。
type apiEnvelope struct {
	StatusCode int             `json:"status_code"`
	Msg        string          `json:"msg"`
	Data       json.RawMessage `json:"data"`
	Pagination struct {
		Total int `json:"total"`
	} `json:"pagination"`
}

func (b *apiBackend) Path() string { return "api:" + b.base }

func (b *apiBackend) Count() int {
	list, err := b.list("", "", 1)
	if err != nil {
		return 0
	}
	return list.total
}

func (b *apiBackend) List(filter paylink.CardFilter) []paylink.CardView {
	list, err := b.list(filter.Status, filter.Query, 500)
	if err != nil {
		return nil
	}
	return list.cards
}

func (b *apiBackend) Get(id string) (paylink.CardView, error) {
	var view paylink.CardView
	err := b.call(http.MethodGet, "/api/v1/admin/payment-cards/"+id, nil, &view)
	return view, err
}

func (b *apiBackend) Create(in paylink.CardInput) (paylink.CardView, error) {
	var view paylink.CardView
	err := b.call(http.MethodPost, "/api/v1/admin/payment-cards", cardPayload(in), &view)
	return view, err
}

func (b *apiBackend) Update(id string, in paylink.CardInput) (paylink.CardView, error) {
	var view paylink.CardView
	err := b.call(http.MethodPatch, "/api/v1/admin/payment-cards/"+id, cardPayload(in), &view)
	return view, err
}

func (b *apiBackend) Delete(id string) error {
	return b.call(http.MethodDelete, "/api/v1/admin/payment-cards/"+id, nil, nil)
}

func (b *apiBackend) Reveal(id string) (paylink.CardReveal, error) {
	var reveal paylink.CardReveal
	err := b.call(http.MethodPost, "/api/v1/admin/payment-cards/"+id+"/reveal", nil, &reveal)
	return reveal, err
}

func (b *apiBackend) RecordResult(id, result, threeDS, note string) (paylink.CardView, error) {
	var view paylink.CardView
	payload := map[string]string{"result": result, "three_ds": threeDS, "note": note}
	err := b.call(http.MethodPost, "/api/v1/admin/payment-cards/"+id+"/result", payload, &view)
	return view, err
}

func (b *apiBackend) Events(id string) ([]paylink.CardEvent, error) {
	var payload struct {
		Events []paylink.CardEvent `json:"events"`
	}
	if err := b.call(http.MethodGet, "/api/v1/admin/payment-cards/"+id+"/events", nil, &payload); err != nil {
		return nil, err
	}
	return payload.Events, nil
}

func (b *apiBackend) AllEvents(limit int) []paylink.CardEventEntry {
	if limit <= 0 {
		limit = 200
	}
	var payload struct {
		Events []paylink.CardEventEntry `json:"events"`
	}
	if err := b.call(http.MethodGet, fmt.Sprintf("/api/v1/admin/payment-cards/events?limit=%d", limit), nil, &payload); err != nil {
		return nil
	}
	return payload.Events
}

func (b *apiBackend) NextActive() (paylink.CardView, error) {
	var view paylink.CardView
	err := b.call(http.MethodGet, "/api/v1/admin/payment-cards/next", nil, &view)
	return view, err
}

type cardPage struct {
	cards []paylink.CardView
	total int
}

func (b *apiBackend) list(status, query string, pageSize int) (cardPage, error) {
	endpoint := fmt.Sprintf("/api/v1/admin/payment-cards?page=1&page_size=%d", pageSize)
	if status != "" {
		endpoint += "&status=" + status
	}
	if query != "" {
		endpoint += "&q=" + url.QueryEscape(query)
	}
	envelope, err := b.request(http.MethodGet, endpoint, nil)
	if err != nil {
		return cardPage{}, err
	}
	var cards []paylink.CardView
	if err := json.Unmarshal(envelope.Data, &cards); err != nil {
		return cardPage{}, err
	}
	return cardPage{cards: cards, total: envelope.Pagination.Total}, nil
}

// call 发请求并把 data 解到 out。
func (b *apiBackend) call(method, path string, body any, out any) error {
	envelope, err := b.request(method, path, body)
	if err != nil {
		return err
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(envelope.Data, out); err != nil {
		return fmt.Errorf("解析响应失败: %w", err)
	}
	return nil
}

func (b *apiBackend) request(method, path string, body any) (apiEnvelope, error) {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return apiEnvelope{}, err
		}
		reader = bytes.NewReader(raw)
	}
	request, err := http.NewRequestWithContext(context.Background(), method, b.base+path, reader)
	if err != nil {
		return apiEnvelope{}, err
	}
	request.Header.Set("Authorization", "Bearer "+b.token)
	request.Header.Set("X-Lang", "zh-CN")
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := b.http.Do(request)
	if err != nil {
		return apiEnvelope{}, fmt.Errorf("请求 %s %s: %w", method, path, err)
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, 4<<20))
	if err != nil {
		return apiEnvelope{}, err
	}
	var envelope apiEnvelope
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &envelope); err != nil {
			return apiEnvelope{}, fmt.Errorf("响应不是 JSON（HTTP %d）", response.StatusCode)
		}
	}
	if response.StatusCode >= 400 {
		return apiEnvelope{}, fmt.Errorf("HTTP %d: %s", response.StatusCode, envelope.Msg)
	}
	if envelope.StatusCode != 0 {
		return apiEnvelope{}, errors.New(envelope.Msg)
	}
	return envelope, nil
}

// cardPayload 与后台录入接口的字段一致；空字段由后端保持原值。
func cardPayload(in paylink.CardInput) map[string]any {
	payload := map[string]any{
		"label":    in.Label,
		"number":   in.Number,
		"expiry":   in.Expiry,
		"cvc":      in.CVC,
		"holder":   in.Holder,
		"status":   in.Status,
		"three_ds": in.ThreeDS,
		"notes":    in.Notes,
		"billing": map[string]string{
			"country":     in.Billing.Country,
			"state":       in.Billing.State,
			"postal_code": in.Billing.PostalCode,
			"line1":       in.Billing.Line1,
			"city":        in.Billing.City,
			"email":       in.Billing.Email,
		},
	}
	if in.ExpMonth > 0 || in.ExpYear > 0 {
		payload["exp_month"] = in.ExpMonth
		payload["exp_year"] = in.ExpYear
	}
	return payload
}
