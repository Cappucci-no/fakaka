package domain

import (
	"time"

	productdomain "github.com/Fakaka/internal/modules/catalog/product/domain"
	siteconnectiondomain "github.com/Fakaka/internal/modules/siteconnection/domain"
	"github.com/Fakaka/internal/shared/money"
)

// 上游商品状态枚举（Mapping.UpstreamStatus）
const (
	UpstreamStatusActive   = "active"   // 正常在售
	UpstreamStatusInactive = "inactive" // 上游已下架，但商品仍存在
	UpstreamStatusDeleted  = "deleted"  // 上游已删除（软删），不再存在
)

// Mapping 表示一条货源：某个本地商品从某个上游商品进货。
// 同一本地商品可以有多条 Mapping（多货源），采购时按 Priority 挑选。
type Mapping struct {
	ID                      uint       `gorm:"primarykey" json:"id"`
	ConnectionID            uint       `gorm:"index;not null" json:"connection_id"`
	LocalProductID          uint       `gorm:"index;not null" json:"local_product_id"`
	UpstreamProductID       uint       `gorm:"not null" json:"upstream_product_id"`
	Priority                int        `gorm:"not null;default:100" json:"priority"`                                        // 货源优先级，数字越小越优先
	UpstreamCategoryID      uint       `gorm:"not null;default:0" json:"upstream_category_id"`                              // 上游分类 ID，用于按分类加价；0 表示未知或上游未分类
	UpstreamFulfillmentType string     `gorm:"type:varchar(20);not null;default:'manual'" json:"upstream_fulfillment_type"` // 上游原始交付类型（auto/manual）
	UpstreamStatus          string     `gorm:"type:varchar(16);not null;default:'active';index" json:"upstream_status"`     // 上游商品状态：active/inactive/deleted
	IsActive                bool       `gorm:"not null;default:true" json:"is_active"`
	LastSyncedAt            *time.Time `json:"last_synced_at,omitempty"`
	CreatedAt               time.Time  `gorm:"index" json:"created_at"`
	UpdatedAt               time.Time  `gorm:"index" json:"updated_at"`
	DeletedAt               *time.Time `gorm:"index" json:"-"`

	Connection *siteconnectiondomain.Connection `gorm:"foreignKey:ConnectionID" json:"connection,omitempty"`
	Product    *productdomain.Product           `gorm:"foreignKey:LocalProductID" json:"product,omitempty"`
}

// TableName 指定表名
func (Mapping) TableName() string {
	return "product_mappings"
}

// SKUMapping SKU 映射表
type SKUMapping struct {
	ID               uint         `gorm:"primarykey" json:"id"`
	ProductMappingID uint         `gorm:"index;not null" json:"product_mapping_id"`
	LocalSKUID       uint         `gorm:"column:local_sku_id;index;not null" json:"local_sku_id"`
	UpstreamSKUID    uint         `gorm:"column:upstream_sku_id;not null" json:"upstream_sku_id"`
	UpstreamPrice    money.Amount `gorm:"type:decimal(20,2);not null;default:0" json:"upstream_price"`
	UpstreamStock    int          `gorm:"not null;default:0" json:"upstream_stock"`
	UpstreamIsActive bool         `gorm:"not null;default:true" json:"upstream_is_active"`
	StockSyncedAt    *time.Time   `json:"stock_synced_at,omitempty"`
	CreatedAt        time.Time    `gorm:"index" json:"created_at"`
	UpdatedAt        time.Time    `gorm:"index" json:"updated_at"`
	DeletedAt        *time.Time   `gorm:"index" json:"-"`
}

// TableName 指定表名
func (SKUMapping) TableName() string {
	return "sku_mappings"
}

// StockAggregate 是某商品全部货源合并后的可售库存：localSKUID → 数量，-1 表示无限。
type StockAggregate map[uint]int

// AggregateStock 合并多货源的 SKU 映射：同一本地 SKU 的库存相加，
// 任一货源无限则结果无限。下架的货源/规格不计入。
func AggregateStock(skuMappings []SKUMapping) StockAggregate {
	aggregate := make(StockAggregate, len(skuMappings))
	for _, mapping := range skuMappings {
		if !mapping.UpstreamIsActive || mapping.UpstreamStock == 0 {
			continue
		}
		if mapping.UpstreamStock < 0 {
			aggregate[mapping.LocalSKUID] = -1
			continue
		}
		if aggregate[mapping.LocalSKUID] == -1 {
			continue
		}
		aggregate[mapping.LocalSKUID] += mapping.UpstreamStock
	}
	return aggregate
}
