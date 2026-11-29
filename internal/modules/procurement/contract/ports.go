package contract

import (
	"time"

	procurementdomain "github.com/Fakaka/internal/modules/procurement/domain"
	"github.com/Fakaka/internal/shared/money"
)

type Repository interface {
	GetByID(id uint) (*procurementdomain.Order, error)
	GetByLocalOrderID(localOrderID uint) (*procurementdomain.Order, error)
	GetByLocalOrderNo(localOrderNo string) (*procurementdomain.Order, error)
	Create(order *procurementdomain.Order) error
	// UpdateStatus 仅当当前状态仍为 fromStatus 时写入（比较后再写），返回是否写入；
	// 回调、轮询、提交可能并发处理同一采购单，未写入说明已被其它路径推进。
	UpdateStatus(id uint, fromStatus, toStatus string, updates map[string]interface{}) (bool, error)
	List(filter ListFilter) ([]procurementdomain.Order, int64, error)
	StatsByStatus(filter ListFilter) (map[string]int64, error)
	ListByConnectionAndTimeRange(connectionID uint, start, end time.Time) ([]procurementdomain.Order, error)
}

type OrderRepository interface {
	GetByID(id uint) (*procurementdomain.LocalOrder, error)
	GetByIDs(ids []uint) ([]procurementdomain.LocalOrder, error)
	UpdateStatus(id uint, status string, updates map[string]interface{}) error
}

// ProductSource 是一条货源快照：某个供货商能供给这个本地商品，以及对应的 SKU 映射。
// 采购时按 Priority 升序、同优先级按成本升序挑选。
type ProductSource struct {
	MappingID         uint
	ConnectionID      uint
	UpstreamProductID uint
	Priority          int
	SKUs              []SourceSKU
}

// SourceSKU 是某条货源下单个本地 SKU 的上游对应关系。
type SourceSKU struct {
	LocalSKUID    uint
	UpstreamSKUID uint
	Price         money.Amount
	Stock         int
	Active        bool
}

type ProductMappingReader interface {
	// ListSources 返回该商品全部启用中的货源（含 SKU 映射），按优先级升序。
	ListSources(productID uint) ([]ProductSource, error)
}

type SKUMappingReader interface {
	// FindUpstreamSKUID 在指定货源下查找本地 SKU 对应的上游 SKU。
	FindUpstreamSKUID(mappingID, localSKUID uint) (upstreamSKUID uint, found bool, err error)
}

type ConnectionProvider interface {
	Open(connectionID uint) (UpstreamConnection, error)
}

type Enqueuer interface {
	EnqueueSubmit(procurementOrderID uint, delay time.Duration) error
	EnqueuePoll(procurementOrderID uint, delay time.Duration) error
}

type OrderLifecycle interface {
	// DeliverUpstreamOrder 在同一事务内复核本地订单状态、写入交付记录（fulfillment 可为 nil）
	// 并把订单置为已交付。订单已全额退款或已取消时返回 false，不做任何写入。
	DeliverUpstreamOrder(orderID uint, fulfillment *Fulfillment, now time.Time) (delivered bool, err error)
	SyncParentStatus(parentID uint, now time.Time) (string, error)
	EnqueueStatusEmail(orderID uint, status string) (skipped bool, err error)
}

type DownstreamCallbackEnqueuer interface {
	EnqueueCallback(orderID uint)
}

type BotFulfillmentNotifier interface {
	NotifyBotOrderFulfilled(userID, orderID uint)
}

type FailureNotifier interface {
	NotifyFailure(order *procurementdomain.Order, message string) error
}
