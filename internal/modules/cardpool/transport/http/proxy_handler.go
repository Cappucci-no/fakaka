package cardpoolhttp

import (
	"time"

	cardpoolapp "github.com/Fakaka/internal/modules/cardpool/application"
	cardpooldomain "github.com/Fakaka/internal/modules/cardpool/domain"
	"github.com/Fakaka/internal/platform/http/ginutil"
	"github.com/Fakaka/internal/platform/http/response"

	"github.com/gin-gonic/gin"
)

// AdminProxyHandler 管理出口代理池：新增、启停、删除、查看。
type AdminProxyHandler struct {
	pool *cardpoolapp.ProxyPool
}

// NewAdminProxyHandler 装配代理池后台处理器。
func NewAdminProxyHandler(pool *cardpoolapp.ProxyPool) *AdminProxyHandler {
	return &AdminProxyHandler{pool: pool}
}

type proxyPayload struct {
	Label    string `json:"label"`
	Scheme   string `json:"scheme"`
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Username string `json:"username"`
	Password string `json:"password"`
	Region   string `json:"region"`
	Status   string `json:"status"`
	Notes    string `json:"notes"`
}

// proxyView 是后台视图：密码只回一个 has_password，永不出明文。
type proxyView struct {
	ID            uint   `json:"id"`
	Label         string `json:"label"`
	Scheme        string `json:"scheme"`
	Host          string `json:"host"`
	Port          int    `json:"port"`
	Username      string `json:"username"`
	HasPassword   bool   `json:"has_password"`
	Region        string `json:"region"`
	Status        string `json:"status"`
	Failures      int    `json:"failures"`
	CooldownUntil string `json:"cooldown_until,omitempty"`
	LastOK        string `json:"last_ok,omitempty"`
	Leased        bool   `json:"leased"`
	Notes         string `json:"notes,omitempty"`
	CreatedAt     string `json:"created_at"`
}

// List GET /api/v1/admin/card-pool/proxies
func (h *AdminProxyHandler) List(c *gin.Context) {
	proxies, err := h.pool.List()
	if err != nil {
		ginutil.RespondError(c, response.CodeInternal, "error.card_pool_invalid", err)
		return
	}
	views := make([]proxyView, 0, len(proxies))
	for _, proxy := range proxies {
		views = append(views, newProxyView(proxy))
	}
	response.Success(c, gin.H{"proxies": views})
}

// Create POST /api/v1/admin/card-pool/proxies
func (h *AdminProxyHandler) Create(c *gin.Context) {
	var payload proxyPayload
	if err := c.ShouldBindJSON(&payload); err != nil {
		ginutil.RespondError(c, response.CodeBadRequest, "error.bad_request", err)
		return
	}
	proxy, err := h.pool.Create(cardpoolapp.ProxyInput{
		Label:    payload.Label,
		Scheme:   payload.Scheme,
		Host:     payload.Host,
		Port:     payload.Port,
		Username: payload.Username,
		Password: payload.Password,
		Region:   payload.Region,
		Status:   payload.Status,
		Notes:    payload.Notes,
	})
	if err != nil {
		ginutil.RespondError(c, response.CodeBadRequest, "error.card_pool_invalid", err)
		return
	}
	c.Header("Cache-Control", "no-store")
	response.Success(c, newProxyView(*proxy))
}

// Update PATCH /api/v1/admin/card-pool/proxies/:id
func (h *AdminProxyHandler) Update(c *gin.Context) {
	id, err := ginutil.ParseParamUint(c, "id")
	if err != nil {
		ginutil.RespondError(c, response.CodeBadRequest, "error.bad_request", err)
		return
	}
	var payload proxyPayload
	if err := c.ShouldBindJSON(&payload); err != nil {
		ginutil.RespondError(c, response.CodeBadRequest, "error.bad_request", err)
		return
	}
	if err := h.pool.Update(id, payload.Status, payload.Notes, payload.Password); err != nil {
		ginutil.RespondError(c, response.CodeBadRequest, "error.card_pool_invalid", err)
		return
	}
	response.Success(c, gin.H{"updated": true})
}

// Test POST /api/v1/admin/card-pool/proxies/:id/test
func (h *AdminProxyHandler) Test(c *gin.Context) {
	id, err := ginutil.ParseParamUint(c, "id")
	if err != nil {
		ginutil.RespondError(c, response.CodeBadRequest, "error.bad_request", err)
		return
	}
	result, err := h.pool.Test(id)
	if err != nil {
		ginutil.RespondError(c, response.CodeBadRequest, "error.card_pool_invalid", err)
		return
	}
	response.Success(c, result)
}

// Delete DELETE /api/v1/admin/card-pool/proxies/:id
func (h *AdminProxyHandler) Delete(c *gin.Context) {
	id, err := ginutil.ParseParamUint(c, "id")
	if err != nil {
		ginutil.RespondError(c, response.CodeBadRequest, "error.bad_request", err)
		return
	}
	if err := h.pool.Delete(id); err != nil {
		ginutil.RespondError(c, response.CodeBadRequest, "error.card_pool_invalid", err)
		return
	}
	response.Success(c, gin.H{"deleted": true})
}

func newProxyView(proxy cardpooldomain.Proxy) proxyView {
	view := proxyView{
		ID:          proxy.ID,
		Label:       proxy.Label,
		Scheme:      proxy.Scheme,
		Host:        proxy.Host,
		Port:        proxy.Port,
		Username:    proxy.Username,
		HasPassword: proxy.PasswordCipher != "",
		Region:      proxy.Region,
		Status:      proxy.Status,
		Failures:    proxy.Failures,
		Notes:       proxy.Notes,
		CreatedAt:   proxy.CreatedAt.Format("2006-01-02 15:04:05"),
	}
	now := time.Now()
	if proxy.CooldownUntil != nil && proxy.CooldownUntil.After(now) {
		view.CooldownUntil = proxy.CooldownUntil.Format("2006-01-02 15:04:05")
	}
	if proxy.LastOK != nil {
		view.LastOK = proxy.LastOK.Format("2006-01-02 15:04:05")
	}
	if proxy.LeasedUntil != nil && proxy.LeasedUntil.After(now) {
		view.Leased = true
	}
	return view
}
