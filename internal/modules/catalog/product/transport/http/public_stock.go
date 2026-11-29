package producthttp

import (
	"strings"

	mappingdomain "github.com/Fakaka/internal/modules/catalog/mapping/domain"

	productdomain "github.com/Fakaka/internal/modules/catalog/product/domain"

	"github.com/Fakaka/internal/constants"
	domaincatalog "github.com/Fakaka/internal/modules/catalog"
)

func (h *PublicHandler) decorateProductStock(product *productdomain.Product, item *publicProductView) {
	if product == nil || item == nil {
		return
	}

	stockStatus := constants.ProductStockStatusInStock
	manualAvailable := 0

	item.ManualStockAvailable = manualAvailable
	item.AutoStockTotal = 0
	item.AutoStockLocked = 0
	item.AutoStockSold = 0
	item.AutoStockAvailable = 0
	item.StockStatus = stockStatus
	item.IsSoldOut = false

	fulfillmentType := strings.TrimSpace(product.FulfillmentType)
	if fulfillmentType == "" {
		fulfillmentType = constants.FulfillmentTypeManual
	}

	// upstream 类型：根据 SKU 映射中的上游库存判断
	if fulfillmentType == constants.FulfillmentTypeUpstream {
		h.decorateUpstreamStock(product, item)
		return
	}

	if fulfillmentType == constants.FulfillmentTypeManual {
		hasActiveSKU := false
		hasUnlimitedSKU := false
		skuRemaining := 0
		for _, sku := range product.SKUs {
			if !sku.IsActive {
				continue
			}
			hasActiveSKU = true
			if sku.ManualStockTotal == constants.ManualStockUnlimited {
				hasUnlimitedSKU = true
				continue
			}
			if sku.ManualStockTotal > 0 {
				skuRemaining += sku.ManualStockTotal
			}
		}
		if hasActiveSKU {
			if hasUnlimitedSKU {
				item.ManualStockAvailable = constants.ManualStockUnlimited
				item.StockStatus = constants.ProductStockStatusUnlimited
				item.IsSoldOut = false
				return
			}
			manualAvailable = skuRemaining
		} else if product.ManualStockTotal == constants.ManualStockUnlimited {
			item.ManualStockAvailable = constants.ManualStockUnlimited
			item.StockStatus = constants.ProductStockStatusUnlimited
			item.IsSoldOut = false
			return
		} else {
			manualAvailable = product.ManualStockTotal
			if manualAvailable < 0 {
				manualAvailable = 0
			}
		}
		item.ManualStockAvailable = manualAvailable
		item.StockStatus = domaincatalog.StorefrontStockPolicy().Status(int64(manualAvailable))
		item.IsSoldOut = item.StockStatus == constants.ProductStockStatusOutOfStock
		return
	}

	autoAvailable := int64(0)
	autoTotal := int64(0)
	autoLocked := int64(0)
	autoSold := int64(0)
	for _, sku := range product.SKUs {
		if !sku.IsActive {
			continue
		}
		autoAvailable += sku.AutoStockAvailable
		autoTotal += sku.AutoStockTotal
		autoLocked += sku.AutoStockLocked
		autoSold += sku.AutoStockSold
	}
	item.AutoStockAvailable = autoAvailable
	item.AutoStockTotal = autoTotal
	item.AutoStockLocked = autoLocked
	item.AutoStockSold = autoSold

	item.StockStatus = domaincatalog.StorefrontStockPolicy().Status(autoAvailable)
	item.IsSoldOut = item.StockStatus == constants.ProductStockStatusOutOfStock
}

// decorateUpstreamStock 按全部货源的上游库存填充商品及 SKU 级库存状态。
// 同一商品可能挂多家供货商，库存按 SKU 相加，任一货源无限即视为无限。
func (h *PublicHandler) decorateUpstreamStock(product *productdomain.Product, item *publicProductView) {
	mappings, err := h.mappings.ListActiveByLocalProductID(product.ID)
	if err != nil || len(mappings) == 0 {
		// 没有映射记录，降级为显示有库存（避免误售罄）
		item.Product.FulfillmentType = constants.FulfillmentTypeManual
		item.StockStatus = constants.ProductStockStatusInStock
		item.IsSoldOut = false
		return
	}

	// 展示类型跟随最优先的货源
	displayType := mappings[0].UpstreamFulfillmentType
	if displayType != constants.FulfillmentTypeAuto {
		displayType = constants.FulfillmentTypeManual
	}
	item.Product.FulfillmentType = displayType

	var allSKUMappings []mappingdomain.SKUMapping
	for _, mapping := range mappings {
		skuMappings, err := h.skuMappings.ListByProductMapping(mapping.ID)
		if err != nil {
			continue
		}
		allSKUMappings = append(allSKUMappings, skuMappings...)
	}
	aggregate := mappingdomain.AggregateStock(allSKUMappings)

	hasUnlimited := false
	totalStock := 0
	hasStock := false

	for i := range item.Product.SKUs {
		sku := &item.Product.SKUs[i]
		stock, ok := aggregate[sku.ID]
		if !ok {
			sku.UpstreamStock = 0
			continue
		}
		hasStock = true
		sku.UpstreamStock = stock

		// 根据展示类型填充对应的库存字段，让前端详情页的库存判断逻辑正确工作
		if stock < 0 {
			hasUnlimited = true
			if displayType == constants.FulfillmentTypeAuto {
				sku.AutoStockAvailable = -1 // 前端对 auto 类型 -1 不做特殊处理，但总量为负时不限购
			} else {
				sku.ManualStockTotal = constants.ManualStockUnlimited
			}
			continue
		}
		totalStock += stock
		if displayType == constants.FulfillmentTypeAuto {
			sku.AutoStockAvailable = int64(stock)
		} else {
			sku.ManualStockTotal = stock
		}
	}

	if !hasStock {
		item.StockStatus = constants.ProductStockStatusOutOfStock
		item.IsSoldOut = true
		return
	}

	if hasUnlimited {
		if displayType == constants.FulfillmentTypeAuto {
			item.AutoStockAvailable = -1
		} else {
			item.ManualStockAvailable = constants.ManualStockUnlimited
		}
		item.StockStatus = constants.ProductStockStatusUnlimited
		item.IsSoldOut = false
		return
	}

	if displayType == constants.FulfillmentTypeAuto {
		item.AutoStockAvailable = int64(totalStock)
	} else {
		item.ManualStockAvailable = totalStock
	}

	item.StockStatus = domaincatalog.StorefrontStockPolicy().Status(int64(totalStock))
	item.IsSoldOut = item.StockStatus == constants.ProductStockStatusOutOfStock
}
