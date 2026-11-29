package procurement_test

import (
	"fmt"
	"os"
	"testing"
	"time"

	fulfillmentdomain "github.com/Fakaka/internal/modules/fulfillment/domain"
	orderdomain "github.com/Fakaka/internal/modules/order/domain"
	ordergormstore "github.com/Fakaka/internal/modules/order/infrastructure/gormstore"

	mappingdomain "github.com/Fakaka/internal/modules/catalog/mapping/domain"

	siteconnectiondomain "github.com/Fakaka/internal/modules/siteconnection/domain"

	"github.com/Fakaka/internal/config"
	mappinggormstore "github.com/Fakaka/internal/modules/catalog/mapping/infrastructure/gormstore"
	procurementapp "github.com/Fakaka/internal/modules/procurement/application"
	procurementcontract "github.com/Fakaka/internal/modules/procurement/contract"
	procurementdomain "github.com/Fakaka/internal/modules/procurement/domain"
	procurementgormstore "github.com/Fakaka/internal/modules/procurement/infrastructure/gormstore"
	procurementmapping "github.com/Fakaka/internal/modules/procurement/infrastructure/mappingreader"
	procurementorder "github.com/Fakaka/internal/modules/procurement/infrastructure/orderreader"
	procurementupstream "github.com/Fakaka/internal/modules/procurement/infrastructure/upstreamgateway"
	siteconnectionapp "github.com/Fakaka/internal/modules/siteconnection/application"
	siteconnectiongormstore "github.com/Fakaka/internal/modules/siteconnection/infrastructure/gormstore"
	"github.com/Fakaka/internal/platform/database/gormdb"
	"github.com/Fakaka/internal/shared/jsonmap"
	"github.com/Fakaka/internal/shared/money"
	"github.com/Fakaka/internal/upstream/protocol"

	"github.com/glebarez/sqlite"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

type ListFilter = procurementcontract.ListFilter
type ProcurementOrder = procurementdomain.Order

var (
	ErrExists = procurementcontract.ErrExists
)

func newTestSiteConnectionService(db *gorm.DB, secretKey, uploadsDir string) *siteconnectionapp.Service {
	return siteconnectionapp.NewService(siteconnectiongormstore.New(db), secretKey, uploadsDir)
}

func setupProcurementTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := fmt.Sprintf("file:procurement_test_%d?mode=memory&cache=shared", time.Now().UnixNano())
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{
		DisableForeignKeyConstraintWhenMigrating: true,
	})
	if err != nil {
		t.Fatalf("open sqlite failed: %v", err)
	}
	if err := db.AutoMigrate(
		&orderdomain.Order{},
		&orderdomain.OrderItem{},
		&orderdomain.OrderRefundRecord{},
		&fulfillmentdomain.Fulfillment{},
		&procurementdomain.Order{},
		&siteconnectiondomain.Connection{},
		&mappingdomain.Mapping{},
		&mappingdomain.SKUMapping{},
	); err != nil {
		t.Fatalf("auto migrate failed: %v", err)
	}
	gormdb.DB = db
	return db
}

func createProcTestOrder(t *testing.T, db *gorm.DB, orderNo, status, fulfillmentType string) *orderdomain.Order {
	t.Helper()
	order := &orderdomain.Order{
		OrderNo:        orderNo,
		UserID:         1,
		Status:         status,
		Currency:       "CNY",
		OriginalAmount: money.FromDecimal(decimal.NewFromInt(100)),
		TotalAmount:    money.FromDecimal(decimal.NewFromInt(100)),
	}
	if err := db.Create(order).Error; err != nil {
		t.Fatalf("create order failed: %v", err)
	}
	item := &orderdomain.OrderItem{
		OrderID:         order.ID,
		ProductID:       1,
		SKUID:           1,
		Quantity:        1,
		FulfillmentType: fulfillmentType,
		TitleJSON:       jsonmap.JSON{"zh-CN": "Test Product"},
		UnitPrice:       money.FromDecimal(decimal.NewFromInt(100)),
		TotalPrice:      money.FromDecimal(decimal.NewFromInt(100)),
	}
	if err := db.Create(item).Error; err != nil {
		t.Fatalf("create order item failed: %v", err)
	}
	var loaded orderdomain.Order
	if err := db.Preload("Items").First(&loaded, order.ID).Error; err != nil {
		t.Fatalf("reload order failed: %v", err)
	}
	return &loaded
}

func createTestProcurementOrder(t *testing.T, db *gorm.DB, connID, localOrderID uint, localOrderNo, status string) *ProcurementOrder {
	t.Helper()
	// 采购单要带上货源 ID：提交时按「货源 + 本地 SKU」取上游 SKU，多货源下不能只靠连接。
	var mappingID uint
	db.Model(&mappingdomain.Mapping{}).
		Where("connection_id = ? AND deleted_at IS NULL", connID).
		Order("priority ASC, id ASC").Limit(1).Pluck("id", &mappingID)

	order := &ProcurementOrder{
		ConnectionID:     connID,
		ProductMappingID: mappingID,
		LocalOrderID:     localOrderID,
		LocalOrderNo:     localOrderNo,
		Status:           status,
		LocalSellAmount:  money.FromDecimal(decimal.NewFromInt(100)),
		Currency:         "CNY",
		TraceID:          "test-trace-id",
	}
	if err := db.Create(order).Error; err != nil {
		t.Fatalf("create procurement order failed: %v", err)
	}
	return order
}

func newTestProcurementService(db *gorm.DB, connections *siteconnectionapp.Service) *procurementapp.Service {
	orders := ordergormstore.New(db, "test-guest-credential-secret-with-32-bytes")
	return procurementapp.NewService(procurementapp.Options{
		Repository:      procurementgormstore.New(db),
		Orders:          procurementorder.New(orders),
		ProductMappings: procurementmapping.NewProducts(mappinggormstore.NewMappingStore(db), mappinggormstore.NewSKUMappingStore(db)),
		SKUMappings:     procurementmapping.NewSKUs(mappinggormstore.NewSKUMappingStore(db)),
		Connections:     procurementupstream.New(connections),
		OrderLifecycle:  procurementgormstore.NewLifecycle(db, nil, nil, config.EmailConfig{}),
	})
}

// 本包的巡检用例会向上游测试服务器发数百次请求，客户端节流会让整个包跑上几分钟。
// 这里统一关闭节流；限速逻辑本身由 internal/upstream 的用例覆盖。
func TestMain(m *testing.M) {
	restore := protocol.SetRequestPacing(0, 0)
	code := m.Run()
	restore()
	os.Exit(code)
}
