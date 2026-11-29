package application

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/Fakaka/internal/constants"
	mappingcontract "github.com/Fakaka/internal/modules/catalog/mapping/contract"
	mappingdomain "github.com/Fakaka/internal/modules/catalog/mapping/domain"
	productcontract "github.com/Fakaka/internal/modules/catalog/product/contract"
)

// 文件组织约定:
//   service.go       — 端口/错误/装配 + 基础查询与 CRUD
//   import.go        — 单品导入 + 上游元数据列表 + 图片下载
//   batch_import.go  — 批量导入与上游分类自动创建
//   sync.go          — 同步流程（单品 / 全量库存 / 下单前兜底）
//   markup.go        — 加价重算
//   pricing.go       — 汇率与加价换算

type Options struct {
	Mappings     mappingcontract.MappingRepository
	SKUMappings  mappingcontract.SKUMappingRepository
	Products     mappingcontract.ProductRepository
	SKUs         mappingcontract.SKURepository
	Categories   mappingcontract.CategoryRepository
	Connections  mappingcontract.ConnectionProvider
	Media        mappingcontract.MediaRecorder
	Transactions mappingcontract.UnitOfWork
}

// Service 承载本地商品与上游站点之间的映射用例。
type Service struct {
	mappings        mappingcontract.MappingRepository
	skuMappings     mappingcontract.SKUMappingRepository
	products        mappingcontract.ProductRepository
	skus            mappingcontract.SKURepository
	categories      mappingcontract.CategoryRepository
	connections     mappingcontract.ConnectionProvider
	media           mappingcontract.MediaRecorder
	transactions    mappingcontract.UnitOfWork
	categoryCreator mappingcontract.CategoryCreator
	settings        mappingcontract.SettingsProvider
}

func NewService(options Options) (*Service, error) {
	if options.Media == nil {
		return nil, mappingcontract.ErrMediaRecorderRequired
	}
	return &Service{
		mappings:     options.Mappings,
		skuMappings:  options.SKUMappings,
		products:     options.Products,
		skus:         options.SKUs,
		categories:   options.Categories,
		connections:  options.Connections,
		media:        options.Media,
		transactions: options.Transactions,
	}, nil
}

// SetCategoryCreator 注入分类创建端口（装配时调用）。
func (s *Service) SetCategoryCreator(creator mappingcontract.CategoryCreator) {
	s.categoryCreator = creator
}

// SetSettings 注入设置端口（用于读取上游同步动态配置）。
func (s *Service) SetSettings(settings mappingcontract.SettingsProvider) {
	s.settings = settings
}

// GetByID 获取映射详情
func (s *Service) GetByID(id uint) (*mappingdomain.Mapping, error) {
	return s.mappings.GetByID(id)
}

// List 列表查询映射
func (s *Service) List(filter mappingcontract.ListFilter) ([]mappingdomain.Mapping, int64, error) {
	return s.mappings.List(filter)
}

// SetActive 启用/禁用映射
func (s *Service) SetActive(id uint, active bool) error {
	mapping, err := s.mappings.GetByID(id)
	if err != nil {
		return err
	}
	if mapping == nil {
		return mappingcontract.ErrMappingNotFound
	}
	mapping.IsActive = active
	return s.mappings.Update(mapping)
}

// Delete 删除映射（不删除本地商品）
func (s *Service) Delete(id uint) error {
	mapping, err := s.mappings.GetByID(id)
	if err != nil {
		return err
	}
	if mapping == nil {
		return mappingcontract.ErrMappingNotFound
	}

	// 删除 SKU 映射
	if err := s.skuMappings.DeleteByProductMapping(id); err != nil {
		return err
	}
	if err := s.mappings.Delete(id); err != nil {
		return err
	}

	// 只在最后一个货源解绑后才还原商品：多货源时其余货源仍在供货。
	if mapping.LocalProductID > 0 {
		remaining, err := s.mappings.GetByLocalProductID(mapping.LocalProductID)
		if err != nil {
			return err
		}
		if remaining == nil {
			s.revertToSelfFulfilled(mapping.LocalProductID)
		}
	}
	return nil
}

// revertToSelfFulfilled 在商品没有任何货源后把它退回自营交付并下架，
// 避免买家下单后无货可采。
func (s *Service) revertToSelfFulfilled(productID uint) {
	localProduct, err := s.products.GetByID(strconv.FormatUint(uint64(productID), 10))
	if err != nil || localProduct == nil {
		return
	}
	localProduct.IsMapped = false
	if localProduct.FulfillmentType == constants.FulfillmentTypeUpstream {
		localProduct.FulfillmentType = constants.FulfillmentTypeManual
		localProduct.IsActive = false
	}
	_ = s.products.Update(localProduct)
}

// GetSKUMappings 获取映射的 SKU 映射列表
func (s *Service) GetSKUMappings(mappingID uint) ([]mappingdomain.SKUMapping, error) {
	return s.skuMappings.ListByProductMapping(mappingID)
}

// SourceView 是一条货源及其 SKU 明细。
type SourceView struct {
	Mapping     mappingdomain.Mapping
	SKUMappings []mappingdomain.SKUMapping
}

// ListSources 返回某商品的全部货源（含已停用）及其 SKU 明细，按优先级升序。
// 后台货源管理一次读全，省掉逐条拉明细。
func (s *Service) ListSources(productID uint) ([]SourceView, error) {
	mappings, _, err := s.List(mappingcontract.ListFilter{LocalProductID: productID})
	if err != nil || len(mappings) == 0 {
		return nil, err
	}
	ids := make([]uint, 0, len(mappings))
	for _, mapping := range mappings {
		ids = append(ids, mapping.ID)
	}
	skuMappings, err := s.skuMappings.ListByProductMappingIDs(ids)
	if err != nil {
		return nil, err
	}
	grouped := make(map[uint][]mappingdomain.SKUMapping, len(mappings))
	for _, skuMapping := range skuMappings {
		grouped[skuMapping.ProductMappingID] = append(grouped[skuMapping.ProductMappingID], skuMapping)
	}
	views := make([]SourceView, len(mappings))
	for index, mapping := range mappings {
		views[index] = SourceView{Mapping: mapping, SKUMappings: grouped[mapping.ID]}
	}
	return views, nil
}

// GetMappedUpstreamIDs 获取指定连接下所有已映射的上游商品 ID
func (s *Service) GetMappedUpstreamIDs(connectionID uint) ([]uint, error) {
	return s.mappings.ListUpstreamIDsByConnection(connectionID)
}

// SetPriority 调整货源优先级，数字越小越优先。
func (s *Service) SetPriority(id uint, priority int) error {
	mapping, err := s.mappings.GetByID(id)
	if err != nil {
		return err
	}
	if mapping == nil {
		return mappingcontract.ErrMappingNotFound
	}
	mapping.Priority = priority
	return s.mappings.Update(mapping)
}

// AttachSource 把一个上游商品挂到已有本地商品上，作为它的又一条货源。
//
// 与导入的区别：不新建本地商品，也不改写文案与售价 —— 只建立货源与 SKU 映射。
// priority <= 0 时排在现有货源之后。
func (s *Service) AttachSource(connectionID, upstreamProductID, localProductID uint, priority int) (*mappingdomain.Mapping, error) {
	if connectionID == 0 || upstreamProductID == 0 || localProductID == 0 {
		return nil, mappingcontract.ErrInvalidSource
	}
	if err := s.ensureNoMapping(connectionID, upstreamProductID); err != nil {
		return nil, err
	}

	localProduct, err := s.products.GetByID(strconv.FormatUint(uint64(localProductID), 10))
	if err != nil {
		return nil, err
	}
	if localProduct == nil {
		return nil, productcontract.ErrNotFound
	}

	conn, err := s.connections.GetByID(connectionID)
	if err != nil {
		return nil, err
	}
	if conn == nil {
		return nil, mappingcontract.ErrInvalidSource
	}
	adapter, err := s.connections.GetAdapter(conn)
	if err != nil {
		return nil, err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	upProduct, err := adapter.GetProduct(ctx, upstreamProductID)
	if err != nil {
		return nil, fmt.Errorf("load upstream product: %w", err)
	}

	localSKUs, err := s.skus.ListByProduct(localProductID, false)
	if err != nil {
		return nil, err
	}

	if priority <= 0 {
		priority = s.nextSourcePriority(localProductID)
	}

	now := time.Now()
	mapping := &mappingdomain.Mapping{
		ConnectionID:            connectionID,
		LocalProductID:          localProductID,
		UpstreamProductID:       upProduct.ID,
		Priority:                priority,
		UpstreamCategoryID:      upProduct.CategoryID,
		UpstreamFulfillmentType: normalizeFulfillmentType(upProduct.FulfillmentType),
		IsActive:                true,
		LastSyncedAt:            &now,
	}
	skuMappings := buildSKUMappings(0, localSKUs, upProduct.SKUs)
	if len(localSKUs) > 0 && len(skuMappings) == 0 {
		// 规格对不上就挂不上去：宁可报错，也不要留一条永远选不中的货源。
		return nil, mappingcontract.ErrSourceSKUMismatch
	}

	if err := s.transactions.WithinTransaction(func(repos mappingcontract.ImportRepositories) error {
		if err := repos.Mappings.Create(mapping); err != nil {
			return err
		}
		for _, skuMapping := range skuMappings {
			skuMapping.ProductMappingID = mapping.ID
			if err := repos.SKUMappings.Create(skuMapping); err != nil {
				return err
			}
		}
		// 自建商品挂上游货源后要转成上游交付，否则订单不会进入采购链路。
		fields := map[string]interface{}{}
		if localProduct.FulfillmentType != constants.FulfillmentTypeUpstream {
			fields["fulfillment_type"] = constants.FulfillmentTypeUpstream
		}
		if !localProduct.IsMapped {
			fields["is_mapped"] = true
		}
		if len(fields) == 0 {
			return nil
		}
		return repos.Products.QuickUpdate(strconv.FormatUint(uint64(localProductID), 10), fields)
	}); err != nil {
		return nil, err
	}
	return mapping, nil
}

// nextSourcePriority 让新货源排在现有货源之后。
func (s *Service) nextSourcePriority(localProductID uint) int {
	mappings, err := s.mappings.ListActiveByLocalProductID(localProductID)
	if err != nil {
		return 100
	}
	priority := 0
	for _, mapping := range mappings {
		if mapping.Priority > priority {
			priority = mapping.Priority
		}
	}
	return priority + 10
}

func normalizeFulfillmentType(value string) string {
	if value == constants.FulfillmentTypeAuto {
		return constants.FulfillmentTypeAuto
	}
	return constants.FulfillmentTypeManual
}
