package cardpoolhttp

import "github.com/gin-gonic/gin"

// RegisterAdminRoutes 注册支付卡池管理接口。所有路径都在 /api/v1/admin 之下，
// 由 admin 路由组统一套 JWT + RBAC + 合规中间件。
//
// 命名跟随项目里其它 admin 资源：平级复数资源，不再套 /card-pool 前缀——
// 卡、兑换码、代理是三个独立资源，后台菜单只是把它们归进「库池管理」分组。
//
// 注意 /payment-cards/next 与 /payment-cards/events 是静态段，不能放进
// /payment-cards/:id 之下，否则 gin 路由树会冲突。
func RegisterAdminRoutes(admin gin.IRoutes, handler *AdminHandler) {
	if admin == nil || handler == nil {
		panic("card pool admin routes: required dependency is nil")
	}
	admin.GET("/payment-cards", handler.ListCards)
	admin.POST("/payment-cards", handler.CreateCard)
	admin.GET("/payment-cards/next", handler.NextCard)
	admin.GET("/payment-cards/events", handler.ListEvents)
	admin.GET("/payment-cards/:id", handler.GetCard)
	admin.PATCH("/payment-cards/:id", handler.UpdateCard)
	admin.DELETE("/payment-cards/:id", handler.DeleteCard)
	admin.POST("/payment-cards/:id/reveal", handler.RevealCard)
	admin.POST("/payment-cards/:id/result", handler.RecordResult)
	admin.GET("/payment-cards/:id/events", handler.ListCardEvents)
	admin.POST("/payment-cards/:id/pay", handler.PayCard)
}

// RegisterChargeCodeAdminRoutes 注册兑换码管理（发码 / 查看 / 作废）。
func RegisterChargeCodeAdminRoutes(admin gin.IRoutes, handler *AdminChargeCodeHandler) {
	if admin == nil || handler == nil {
		panic("card pool charge code routes: required dependency is nil")
	}
	admin.GET("/charge-codes", handler.List)
	admin.POST("/charge-codes", handler.Issue)
	admin.POST("/charge-codes/:id/void", handler.Void)
}

// RegisterProxyAdminRoutes 注册出口代理池管理。
func RegisterProxyAdminRoutes(admin gin.IRoutes, handler *AdminProxyHandler) {
	if admin == nil || handler == nil {
		panic("card pool proxy routes: required dependency is nil")
	}
	admin.GET("/egress-proxies", handler.List)
	admin.POST("/egress-proxies", handler.Create)
	admin.PATCH("/egress-proxies/:id", handler.Update)
	admin.DELETE("/egress-proxies/:id", handler.Delete)
	admin.POST("/egress-proxies/:id/test", handler.Test)
}

// RegisterPublicChargeRoutes 注册用户侧兑换入口：粘贴兑换码 + ChatGPT 登录态。
func RegisterPublicChargeRoutes(public gin.IRoutes, handler *PublicChargeHandler) {
	if public == nil || handler == nil {
		panic("card pool public charge routes: required dependency is nil")
	}
	public.POST("/auto-charge/redeem", handler.Redeem)
}
