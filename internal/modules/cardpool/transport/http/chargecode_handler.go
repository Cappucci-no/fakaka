package cardpoolhttp

import (
	"context"
	"errors"
	"time"

	cardpoolapp "github.com/Fakaka/internal/modules/cardpool/application"
	cardpooldomain "github.com/Fakaka/internal/modules/cardpool/domain"
	"github.com/Fakaka/internal/platform/http/ginutil"
	"github.com/Fakaka/internal/platform/http/response"

	"github.com/gin-gonic/gin"
)

// redeemService 是用户侧兑换要用的能力。
type redeemService interface {
	Redeem(ctx context.Context, req cardpoolapp.RedeemRequest) (cardpoolapp.RedeemResult, error)
}

// issueService 是后台发码/查码要用的能力。
type issueService interface {
	Issue(count int, product, note string) (cardpoolapp.IssueResult, error)
	List(page, pageSize int) ([]*cardpooldomain.ChargeCode, int64, error)
	Void(id uint) error
}

// PublicChargeHandler 承接用户侧兑换：粘贴兑换码 + ChatGPT 登录态 → 自动充值。
type PublicChargeHandler struct {
	service redeemService
}

// NewPublicChargeHandler 装配用户侧兑换处理器。
func NewPublicChargeHandler(service redeemService) *PublicChargeHandler {
	return &PublicChargeHandler{service: service}
}

type redeemPayload struct {
	Code    string `json:"code"`
	Session string `json:"session"`
}

// Redeem POST /api/v1/public/auto-charge/redeem
//
// 兑换码只有扣款成功才转 used；被拒 / 3DS / 卡池空都不消耗，用户可重试
// （同一个码最多 3 次，防刷）。
func (h *PublicChargeHandler) Redeem(c *gin.Context) {
	if h == nil || h.service == nil {
		ginutil.RespondError(c, response.CodeInternal, "error.internal_error", nil)
		return
	}
	var payload redeemPayload
	if err := c.ShouldBindJSON(&payload); err != nil {
		ginutil.RespondError(c, response.CodeBadRequest, "error.bad_request", err)
		return
	}
	result, err := h.service.Redeem(c.Request.Context(), cardpoolapp.RedeemRequest{
		Code:    payload.Code,
		Session: payload.Session,
	})
	if err != nil {
		switch {
		case errors.Is(err, cardpoolapp.ErrCodeInvalid):
			ginutil.RespondError(c, response.CodeBadRequest, "error.card_pool_code_invalid", nil)
		case errors.Is(err, cardpoolapp.ErrNoCardAvailable):
			ginutil.RespondError(c, response.CodeBadRequest, "error.card_pool_no_card", nil)
		case errors.Is(err, cardpoolapp.ErrProxyUnavailable):
			ginutil.RespondError(c, response.CodeBadRequest, "error.card_pool_proxy_unavailable", nil)
		case errors.Is(err, cardpoolapp.ErrPayCredentials):
			ginutil.RespondError(c, response.CodeBadRequest, "error.card_pool_pay_credentials", nil)
		default:
			ginutil.RespondError(c, response.CodeInternal, "error.card_pool_pay_failed", err)
		}
		return
	}
	c.Header("Cache-Control", "no-store")
	response.Success(c, result)
}

// AdminChargeCodeHandler 负责后台发码与查看。
type AdminChargeCodeHandler struct {
	service issueService
}

// NewAdminChargeCodeHandler 装配后台兑换码处理器。
func NewAdminChargeCodeHandler(service issueService) *AdminChargeCodeHandler {
	return &AdminChargeCodeHandler{service: service}
}

type issuePayload struct {
	Count   int    `json:"count"`
	Product string `json:"product"`
	Note    string `json:"note"`
}

// Issue POST /api/v1/admin/card-pool/charge-codes
func (h *AdminChargeCodeHandler) Issue(c *gin.Context) {
	var payload issuePayload
	if err := c.ShouldBindJSON(&payload); err != nil {
		ginutil.RespondError(c, response.CodeBadRequest, "error.bad_request", err)
		return
	}
	result, err := h.service.Issue(payload.Count, payload.Product, payload.Note)
	if err != nil {
		ginutil.RespondError(c, response.CodeBadRequest, "error.card_pool_invalid", err)
		return
	}
	c.Header("Cache-Control", "no-store")
	response.Success(c, result)
}

// List GET /api/v1/admin/card-pool/charge-codes
func (h *AdminChargeCodeHandler) List(c *gin.Context) {
	page, pageSize := ginutil.ParsePagination(c)
	codes, total, err := h.service.List(page, pageSize)
	if err != nil {
		ginutil.RespondError(c, response.CodeInternal, "error.card_pool_invalid", err)
		return
	}
	views := make([]cardPoolChargeCode, 0, len(codes))
	for _, code := range codes {
		view := cardPoolChargeCode{
			ID:        code.ID,
			CodeMask:  code.CodeMask,
			Product:   code.Product,
			Status:    code.Status,
			Attempts:  code.Attempts,
			CardRef:   code.CardRef,
			Note:      code.Note,
			UsedAt:    code.UsedAt,
			CreatedAt: code.CreatedAt,
		}
		views = append(views, view)
	}
	response.SuccessWithPage(c, views, response.BuildPagination(page, pageSize, total))
}

// Void POST /api/v1/admin/card-pool/charge-codes/:id/void
func (h *AdminChargeCodeHandler) Void(c *gin.Context) {
	id, err := ginutil.ParseParamUint(c, "id")
	if err != nil {
		ginutil.RespondError(c, response.CodeBadRequest, "error.bad_request", err)
		return
	}
	if err := h.service.Void(id); err != nil {
		ginutil.RespondError(c, response.CodeBadRequest, "error.card_pool_code_voided", err)
		return
	}
	response.Success(c, gin.H{"voided": true})
}

// cardPoolChargeCode 是后台列表视图：只出掩码，哈希不外泄。
type cardPoolChargeCode struct {
	ID        uint       `json:"id"`
	CodeMask  string     `json:"code_mask"`
	Product   string     `json:"product"`
	Status    string     `json:"status"`
	Attempts  int        `json:"attempts"`
	CardRef   string     `json:"card_ref,omitempty"`
	Note      string     `json:"note,omitempty"`
	UsedAt    *time.Time `json:"used_at,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
}
