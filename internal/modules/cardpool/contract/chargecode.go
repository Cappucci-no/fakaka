package contract

// ChargeCodeIssuer 是订单交付需要的兑换码能力：按订单项预留库存码、交付失败回滚、
// 退款作废。履约模块只依赖这个窄接口，不感知卡池实现。
type ChargeCodeIssuer interface {
	// ReserveForOrder 预留 quantity 张码并返回明文，幂等（重复调用返回同一批）。
	ReserveForOrder(orderID, orderItemID uint, quantity int) ([]string, error)
	// ReleaseForOrder 交付失败时把该订单预留的码退回库存。
	ReleaseForOrder(orderID uint) error
	// VoidByOrder 退款/取消后作废该订单预留但未兑换的码。
	VoidByOrder(orderID uint) error
}
