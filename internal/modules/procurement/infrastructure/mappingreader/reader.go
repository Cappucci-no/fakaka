package mappingreader

import (
	mappingdomain "github.com/Fakaka/internal/modules/catalog/mapping/domain"
	procurementcontract "github.com/Fakaka/internal/modules/procurement/contract"
)

type ProductSource interface {
	ListActiveByLocalProductID(productID uint) ([]mappingdomain.Mapping, error)
}

type SKUReaderSource interface {
	ListByProductMapping(productMappingID uint) ([]mappingdomain.SKUMapping, error)
	GetByProductMappingAndLocalSKU(productMappingID, localSKUID uint) (*mappingdomain.SKUMapping, error)
}

type ProductReader struct {
	source  ProductSource
	skuRepo SKUReaderSource
}

type SKUReader struct{ source SKUReaderSource }

var _ procurementcontract.ProductMappingReader = (*ProductReader)(nil)
var _ procurementcontract.SKUMappingReader = (*SKUReader)(nil)

func NewProducts(source ProductSource, skuRepo SKUReaderSource) *ProductReader {
	return &ProductReader{source: source, skuRepo: skuRepo}
}

func NewSKUs(source SKUReaderSource) *SKUReader { return &SKUReader{source: source} }

// ListSources 把该商品的每条货源连同 SKU 映射一次取出，供采购侧选源。
func (r *ProductReader) ListSources(productID uint) ([]procurementcontract.ProductSource, error) {
	mappings, err := r.source.ListActiveByLocalProductID(productID)
	if err != nil || len(mappings) == 0 {
		return nil, err
	}

	sources := make([]procurementcontract.ProductSource, 0, len(mappings))
	for _, m := range mappings {
		skuMappings, err := r.skuRepo.ListByProductMapping(m.ID)
		if err != nil {
			return nil, err
		}
		skus := make([]procurementcontract.SourceSKU, 0, len(skuMappings))
		for _, sm := range skuMappings {
			skus = append(skus, procurementcontract.SourceSKU{
				LocalSKUID:    sm.LocalSKUID,
				UpstreamSKUID: sm.UpstreamSKUID,
				Price:         sm.UpstreamPrice,
				Stock:         sm.UpstreamStock,
				Active:        sm.UpstreamIsActive,
			})
		}
		sources = append(sources, procurementcontract.ProductSource{
			MappingID:         m.ID,
			ConnectionID:      m.ConnectionID,
			UpstreamProductID: m.UpstreamProductID,
			Priority:          m.Priority,
			SKUs:              skus,
		})
	}
	return sources, nil
}

func (r *SKUReader) FindUpstreamSKUID(mappingID, localSKUID uint) (uint, bool, error) {
	mapping, err := r.source.GetByProductMappingAndLocalSKU(mappingID, localSKUID)
	if err != nil || mapping == nil {
		return 0, false, err
	}
	return mapping.UpstreamSKUID, true, nil
}
