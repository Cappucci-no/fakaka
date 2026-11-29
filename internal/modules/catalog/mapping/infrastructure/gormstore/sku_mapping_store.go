package gormstore

import (
	"errors"
	"time"

	mappingcontract "github.com/Fakaka/internal/modules/catalog/mapping/contract"
	mappingdomain "github.com/Fakaka/internal/modules/catalog/mapping/domain"

	"gorm.io/gorm"
)

// SKUMappingStore 是 Catalog 上游 SKU 映射端口的 GORM 实现。
type SKUMappingStore struct {
	db *gorm.DB
}

var _ mappingcontract.SKUMappingRepository = (*SKUMappingStore)(nil)

func NewSKUMappingStore(db *gorm.DB) *SKUMappingStore {
	return &SKUMappingStore{db: db}
}

// WithTx 绑定事务
func (r *SKUMappingStore) WithTx(tx *gorm.DB) *SKUMappingStore {
	if tx == nil {
		return r
	}
	return NewSKUMappingStore(tx)
}

// BindTx 将事务内 store 暴露为导入用例所需的窄写入端口。
func (r *SKUMappingStore) BindTx(tx *gorm.DB) mappingcontract.SKUMappingRepository {
	return r.WithTx(tx)
}

func (r *SKUMappingStore) GetByLocalSKUID(skuID uint) (*mappingdomain.SKUMapping, error) {
	var m mappingdomain.SKUMapping
	if err := r.byLocalSKU(skuID).Take(&m).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &m, nil
}

func (r *SKUMappingStore) ListByLocalSKUID(skuID uint) ([]mappingdomain.SKUMapping, error) {
	var mappings []mappingdomain.SKUMapping
	if err := r.byLocalSKU(skuID).Find(&mappings).Error; err != nil {
		return nil, err
	}
	return mappings, nil
}

// byLocalSKU 按本地 SKU 查映射，并按所属货源优先级排序，
// 让「取第一条」的旧语义自然退化为「最优先货源」。
func (r *SKUMappingStore) byLocalSKU(skuID uint) *gorm.DB {
	return r.db.Table("sku_mappings").
		Select("sku_mappings.*").
		Joins("JOIN product_mappings ON product_mappings.id = sku_mappings.product_mapping_id AND product_mappings.deleted_at IS NULL").
		Where("sku_mappings.deleted_at IS NULL AND sku_mappings.local_sku_id = ?", skuID).
		Order("product_mappings.priority ASC, product_mappings.id ASC, sku_mappings.id ASC")
}

func (r *SKUMappingStore) ListByProductMapping(productMappingID uint) ([]mappingdomain.SKUMapping, error) {
	var mappings []mappingdomain.SKUMapping
	if err := r.db.Where("deleted_at IS NULL AND product_mapping_id = ?", productMappingID).Find(&mappings).Error; err != nil {
		return nil, err
	}
	return mappings, nil
}

// GetByProductMappingAndLocalSKU 在指定货源下查本地 SKU 的上游映射。
func (r *SKUMappingStore) GetByProductMappingAndLocalSKU(productMappingID, localSKUID uint) (*mappingdomain.SKUMapping, error) {
	var m mappingdomain.SKUMapping
	if err := r.db.Where("deleted_at IS NULL AND product_mapping_id = ? AND local_sku_id = ?", productMappingID, localSKUID).
		First(&m).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &m, nil
}

func (r *SKUMappingStore) ListByProductMappingIDs(productMappingIDs []uint) ([]mappingdomain.SKUMapping, error) {
	if len(productMappingIDs) == 0 {
		return nil, nil
	}
	var mappings []mappingdomain.SKUMapping
	if err := r.db.Where("deleted_at IS NULL AND product_mapping_id IN ?", productMappingIDs).Find(&mappings).Error; err != nil {
		return nil, err
	}
	return mappings, nil
}

func (r *SKUMappingStore) Create(mapping *mappingdomain.SKUMapping) error {
	return r.db.Create(mapping).Error
}

func (r *SKUMappingStore) Update(mapping *mappingdomain.SKUMapping) error {
	return r.db.Save(mapping).Error
}

func (r *SKUMappingStore) DeleteByProductMapping(productMappingID uint) error {
	return r.db.Model(&mappingdomain.SKUMapping{}).
		Where("deleted_at IS NULL AND product_mapping_id = ?", productMappingID).
		Update("deleted_at", time.Now()).Error
}
