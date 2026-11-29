package application

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/Fakaka/internal/constants"
	"github.com/Fakaka/internal/logger"
	procurementcontract "github.com/Fakaka/internal/modules/procurement/contract"
	procurementdomain "github.com/Fakaka/internal/modules/procurement/domain"

	"github.com/google/uuid"
)

// CreateForOrder 为已支付订单创建采购单（上游交付类型）
func (s *Service) CreateForOrder(orderID uint) error {
	order, err := s.orderRepo.GetByID(orderID)
	if err != nil {
		return fmt.Errorf("load order: %w", err)
	}
	if order == nil {
		return procurementcontract.ErrOrderNotFound
	}

	// 父订单有子订单：遍历子订单。单个子订单失败不能挡住其余子订单的采购。
	if order.ParentID == nil && len(order.Children) > 0 {
		var errs []error
		for i := range order.Children {
			child := &order.Children[i]
			if !s.hasUpstreamItems(child) {
				continue
			}
			if err := s.createProcurementForSingleOrder(child); err != nil && !errors.Is(err, procurementcontract.ErrExists) {
				logger.Warnw("procurement_create_child_failed",
					"parent_order_id", orderID,
					"child_order_id", child.ID,
					"error", err,
				)
				errs = append(errs, err)
			}
		}
		return errors.Join(errs...)
	}

	// 单订单
	if !s.hasUpstreamItems(order) {
		return nil
	}
	return s.createProcurementForSingleOrder(order)
}

// createProcurementForSingleOrder 为单个订单创建采购单
func (s *Service) createProcurementForSingleOrder(order *procurementdomain.LocalOrder) error {
	// 检查是否已存在
	existing, err := s.procRepo.GetByLocalOrderID(order.ID)
	if err != nil {
		return fmt.Errorf("check existing procurement: %w", err)
	}
	if existing != nil {
		return procurementcontract.ErrExists
	}

	if len(order.Items) == 0 {
		return fmt.Errorf("order %d has no items", order.ID)
	}
	item := order.Items[0]

	// 选一条能供货的货源：同一商品可能挂多家供货商
	sources, err := s.mappingRepo.ListSources(item.ProductID)
	if err != nil {
		return fmt.Errorf("list product sources: %w", err)
	}
	source := selectSource(sources, item.SKUID, item.Quantity)
	if source == nil {
		return fmt.Errorf("no available source for product %d", item.ProductID)
	}

	procOrder := &procurementdomain.Order{
		ConnectionID:     source.ConnectionID,
		ProductMappingID: source.MappingID,
		LocalOrderID:     order.ID,
		LocalOrderNo:     order.OrderNo,
		Status:           "pending",
		LocalSellAmount:  order.TotalAmount,
		Currency:         order.Currency,
		TraceID:          uuid.NewString(),
	}

	if err := s.procRepo.Create(procOrder); err != nil {
		return fmt.Errorf("create procurement order: %w", err)
	}

	logger.Infow("procurement_order_created",
		"procurement_order_id", procOrder.ID,
		"local_order_id", order.ID,
		"connection_id", procOrder.ConnectionID,
		"product_mapping_id", procOrder.ProductMappingID,
	)

	// 入队提交任务
	if s.queue != nil {
		if err := s.queue.EnqueueSubmit(procOrder.ID, 0); err != nil {
			logger.Warnw("procurement_enqueue_submit_failed",
				"procurement_order_id", procOrder.ID,
				"error", err,
			)
		}
	}

	return nil
}

// hasUpstreamItems 检查订单是否包含上游交付类型的商品
func (s *Service) hasUpstreamItems(order *procurementdomain.LocalOrder) bool {
	for _, item := range order.Items {
		if strings.TrimSpace(item.FulfillmentType) == constants.FulfillmentTypeUpstream {
			return true
		}
	}
	return false
}

// selectSource 挑选一条能立即供货的货源：优先级高者优先，同优先级取成本低的。
//
// 这里只看「缓存的上游库存」做粗筛，真正的库存以下单时上游的返回为准；
// 因此宁可选中一条库存刚被买空的货源（下单会得到 stock_insufficient），
// 也不要因为缓存没刷新就把整个商品判成无货。
func selectSource(sources []procurementcontract.ProductSource, localSKUID uint, quantity int) *procurementcontract.ProductSource {
	candidates := make([]procurementcontract.ProductSource, 0, len(sources))
	for _, source := range sources {
		if sku, ok := sourceSKU(source, localSKUID); ok && sku.Active && (sku.Stock < 0 || sku.Stock >= quantity) {
			candidates = append(candidates, source)
		}
	}
	if len(candidates) == 0 {
		return nil
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].Priority != candidates[j].Priority {
			return candidates[i].Priority < candidates[j].Priority
		}
		left, _ := sourceSKU(candidates[i], localSKUID)
		right, _ := sourceSKU(candidates[j], localSKUID)
		return left.Price.LessThan(right.Price.Decimal)
	})
	return &candidates[0]
}

func sourceSKU(source procurementcontract.ProductSource, localSKUID uint) (procurementcontract.SourceSKU, bool) {
	for _, sku := range source.SKUs {
		if sku.LocalSKUID == localSKUID {
			return sku, true
		}
	}
	return procurementcontract.SourceSKU{}, false
}
