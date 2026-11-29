package cardpoolhttp

import (
	"context"
	"errors"
	"io"
	"strconv"
	"strings"

	cardpoolapp "github.com/Fakaka/internal/modules/cardpool/application"
	"github.com/Fakaka/internal/paylink"
	"github.com/Fakaka/internal/platform/http/ginutil"
	"github.com/Fakaka/internal/platform/http/response"

	"github.com/gin-gonic/gin"
)

// CardService 是管理后台实际用到的卡库能力。
type CardService interface {
	List(paylink.CardFilter) ([]paylink.CardView, int, error)
	Get(id string) (paylink.CardView, error)
	Create(paylink.CardInput) (paylink.CardView, error)
	Update(id string, in paylink.CardInput) (paylink.CardView, error)
	Delete(id string) error
	Reveal(id string) (paylink.CardReveal, error)
	RecordResult(id, result, threeDS, note string) (paylink.CardView, error)
	CardEvents(id string) ([]paylink.CardEvent, error)
	AllEvents(limit int) ([]paylink.CardEventEntry, error)
	NextActive() (paylink.CardView, error)
	PayWithCard(ctx context.Context, req cardpoolapp.PayRequest) (cardpoolapp.PayResult, error)
}

// AdminHandler 承载 /admin/card-pool 下的卡库管理接口。
type AdminHandler struct {
	service CardService
}

// NewAdminHandler 装配处理器。
func NewAdminHandler(service CardService) *AdminHandler {
	return &AdminHandler{service: service}
}

// cardPayload 是录入 / 修改卡片的请求体，字段与 paylink.CardInput 对应。
type cardPayload struct {
	Label    string                 `json:"label"`
	Number   string                 `json:"number"`
	Expiry   string                 `json:"expiry"`
	ExpMonth int                    `json:"exp_month"`
	ExpYear  int                    `json:"exp_year"`
	CVC      string                 `json:"cvc"`
	Holder   string                 `json:"holder"`
	Billing  paylink.BillingAddress `json:"billing"`
	Status   string                 `json:"status"`
	ThreeDS  string                 `json:"three_ds"`
	Notes    string                 `json:"notes"`
}

func (p cardPayload) input() paylink.CardInput {
	return paylink.CardInput{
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

// payPayload 是后台手工直付的请求体：登录态只用于本次调用，不落库、不回显。
type payPayload struct {
	Cookie         string `json:"cookie"`
	AccessToken    string `json:"access_token"`
	ExpectedAmount int64  `json:"expect_amount"`
}

type resultPayload struct {
	Result  string `json:"result"`
	ThreeDS string `json:"three_ds"`
	Note    string `json:"note"`
}

// ListCards 卡库列表（掩码视图，可按状态与关键字过滤）。
func (h *AdminHandler) ListCards(c *gin.Context) {
	filter := paylink.CardFilter{
		Status: strings.TrimSpace(c.Query("status")),
		Query:  strings.TrimSpace(c.Query("q")),
	}
	if filter.Status != "" && !validStatus(filter.Status) {
		ginutil.RespondError(c, response.CodeBadRequest, "error.card_pool_invalid", nil)
		return
	}
	cards, total, err := h.service.List(filter)
	if err != nil {
		h.fail(c, err)
		return
	}
	response.SuccessWithPage(c, cards, response.BuildPagination(1, len(cards), int64(total)))
}

// GetCard 单卡掩码视图。
func (h *AdminHandler) GetCard(c *gin.Context) {
	view, err := h.service.Get(c.Param("id"))
	if err != nil {
		h.fail(c, err)
		return
	}
	response.Success(c, view)
}

// CreateCard 录入一张新卡。
func (h *AdminHandler) CreateCard(c *gin.Context) {
	var payload cardPayload
	if err := c.ShouldBindJSON(&payload); err != nil {
		ginutil.RespondError(c, response.CodeBadRequest, "error.bad_request", err)
		return
	}
	view, err := h.service.Create(payload.input())
	if err != nil {
		h.fail(c, err)
		return
	}
	response.Success(c, view)
}

// UpdateCard 局部修改：空字段保持原值。
func (h *AdminHandler) UpdateCard(c *gin.Context) {
	var payload cardPayload
	if err := c.ShouldBindJSON(&payload); err != nil {
		ginutil.RespondError(c, response.CodeBadRequest, "error.bad_request", err)
		return
	}
	view, err := h.service.Update(c.Param("id"), payload.input())
	if err != nil {
		h.fail(c, err)
		return
	}
	response.Success(c, view)
}

// DeleteCard 删除一张卡。
func (h *AdminHandler) DeleteCard(c *gin.Context) {
	if err := h.service.Delete(c.Param("id")); err != nil {
		h.fail(c, err)
		return
	}
	response.Success(c, gin.H{"deleted": true})
}

// RevealCard 读取明文卡号与 CVV；卡库侧会记一条 reveal 审计。
func (h *AdminHandler) RevealCard(c *gin.Context) {
	reveal, err := h.service.Reveal(c.Param("id"))
	if err != nil {
		h.fail(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	response.Success(c, reveal)
}

// RecordResult 记录直付结果与 3DS 观测。
func (h *AdminHandler) RecordResult(c *gin.Context) {
	var payload resultPayload
	if err := c.ShouldBindJSON(&payload); err != nil {
		ginutil.RespondError(c, response.CodeBadRequest, "error.bad_request", err)
		return
	}
	if strings.TrimSpace(payload.Result) == "" {
		ginutil.RespondError(c, response.CodeBadRequest, "error.card_pool_result_invalid", nil)
		return
	}
	view, err := h.service.RecordResult(c.Param("id"), payload.Result, payload.ThreeDS, payload.Note)
	if err != nil {
		h.fail(c, err)
		return
	}
	response.Success(c, view)
}

// PayCard 用这张卡同步跑一次 PH 卡直付：卡库取卡 → 12 步 → 结果回写卡池。
// 失败不会返回 5xx：Stripe 侧的拒付/3DS 都在 failure_code 里表达，前端照常展示。
func (h *AdminHandler) PayCard(c *gin.Context) {
	var payload payPayload
	if err := c.ShouldBindJSON(&payload); err != nil && !errors.Is(err, io.EOF) {
		ginutil.RespondError(c, response.CodeBadRequest, "error.bad_request", err)
		return
	}
	result, err := h.service.PayWithCard(c.Request.Context(), cardpoolapp.PayRequest{
		CardID:         c.Param("id"),
		Cookie:         payload.Cookie,
		AccessToken:    payload.AccessToken,
		ExpectedAmount: payload.ExpectedAmount,
	})
	if err != nil {
		h.fail(c, err)
		return
	}
	response.Success(c, result)
}

// ListCardEvents 单卡审计流水。
func (h *AdminHandler) ListCardEvents(c *gin.Context) {
	events, err := h.service.CardEvents(c.Param("id"))
	if err != nil {
		h.fail(c, err)
		return
	}
	response.Success(c, gin.H{"events": events})
}

// ListEvents 全库审计流水（时间倒序，limit 默认 200、上限 1000）。
func (h *AdminHandler) ListEvents(c *gin.Context) {
	limit := 200
	if raw := strings.TrimSpace(c.Query("limit")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed <= 0 {
			ginutil.RespondError(c, response.CodeBadRequest, "error.card_pool_invalid", nil)
			return
		}
		if parsed > 1000 {
			parsed = 1000
		}
		limit = parsed
	}
	events, err := h.service.AllEvents(limit)
	if err != nil {
		h.fail(c, err)
		return
	}
	response.Success(c, gin.H{"events": events})
}

// NextCard 挑一张可用卡。
func (h *AdminHandler) NextCard(c *gin.Context) {
	view, err := h.service.NextActive()
	if err != nil {
		h.fail(c, err)
		return
	}
	response.Success(c, view)
}

// fail 把卡库错误归一成 HTTP 状态码 + i18n key，原始错误只进日志。
func (h *AdminHandler) fail(c *gin.Context, err error) {
	switch {
	case errors.Is(err, cardpoolapp.ErrProxyUnavailable):
		ginutil.RespondError(c, response.CodeBadRequest, "error.card_pool_proxy_unavailable", nil)
	case errors.Is(err, cardpoolapp.ErrPayCredentials):
		ginutil.RespondError(c, response.CodeBadRequest, "error.card_pool_pay_credentials", nil)
	case errors.Is(err, cardpoolapp.ErrPayInvalid):
		ginutil.RespondError(c, response.CodeBadRequest, "error.card_pool_invalid", nil)
	case errors.Is(err, cardpoolapp.ErrUnavailable):
		ginutil.RespondError(c, response.CodeInternal, "error.card_pool_unavailable", err)
	case errors.Is(err, paylink.ErrCardNotFound):
		ginutil.RespondError(c, response.CodeNotFound, "error.card_pool_not_found", nil)
	case errors.Is(err, paylink.ErrCardDuplicate):
		ginutil.RespondError(c, response.CodeBadRequest, "error.card_pool_duplicate", nil)
	case errors.Is(err, paylink.ErrCardKeyMismatch):
		ginutil.RespondError(c, response.CodeInternal, "error.card_pool_unavailable", err)
	default:
		ginutil.RespondError(c, response.CodeBadRequest, "error.card_pool_invalid", err)
	}
}

func validStatus(status string) bool {
	switch status {
	case paylink.CardStatusActive, paylink.CardStatusPaused, paylink.CardStatusDead:
		return true
	default:
		return false
	}
}
