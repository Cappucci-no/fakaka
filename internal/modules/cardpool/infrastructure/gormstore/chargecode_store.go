package cardpoolgormstore

import (
	"errors"
	"time"

	cardpooldomain "github.com/Fakaka/internal/modules/cardpool/domain"

	"gorm.io/gorm"
)

// ChargeCodeStore 持久化一次性充值兑换码。
type ChargeCodeStore struct {
	db *gorm.DB
}

// NewChargeCodeStore 创建兑换码存储。
func NewChargeCodeStore(db *gorm.DB) *ChargeCodeStore {
	return &ChargeCodeStore{db: db}
}

// Create 批量写入兑换码（只存哈希）。
func (s *ChargeCodeStore) Create(codes []*cardpooldomain.ChargeCode) error {
	if len(codes) == 0 {
		return nil
	}
	return s.db.CreateInBatches(codes, 100).Error
}

// GetByHash 按哈希取码。
func (s *ChargeCodeStore) GetByHash(hash string) (*cardpooldomain.ChargeCode, error) {
	var code cardpooldomain.ChargeCode
	err := s.db.Where("code_hash = ?", hash).First(&code).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &code, nil
}

// Claim 原子地把 unused 码占成 processing 并 attempts+1；返回 nil 表示不可领取
// （不存在、已被消耗或尝试次数超限）。单条 UPDATE 保证 SQLite 下的并发安全。
func (s *ChargeCodeStore) Claim(hash string, now time.Time, maxAttempts int) (*cardpooldomain.ChargeCode, error) {
	result := s.db.Model(&cardpooldomain.ChargeCode{}).
		Where("code_hash = ? AND status IN ? AND attempts < ?",
			hash, []string{cardpooldomain.ChargeCodeUnused, cardpooldomain.ChargeCodeReserved}, maxAttempts).
		Updates(map[string]any{
			"status":     cardpooldomain.ChargeCodeProcessing,
			"attempts":   gorm.Expr("attempts + 1"),
			"updated_at": now,
		})
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected == 0 {
		return nil, nil
	}
	return s.GetByHash(hash)
}

// ReserveForOrder 把 count 张库存码原子地绑定到订单项上；数量不足时整体回滚。
func (s *ChargeCodeStore) ReserveForOrder(orderID, orderItemID uint, count int, now time.Time) ([]*cardpooldomain.ChargeCode, error) {
	if count <= 0 {
		return nil, nil
	}
	var reserved []*cardpooldomain.ChargeCode
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var candidates []cardpooldomain.ChargeCode
		if err := tx.Where("status = ?", cardpooldomain.ChargeCodeUnused).
			Order("id ASC").
			Limit(count).
			Find(&candidates).Error; err != nil {
			return err
		}
		if len(candidates) < count {
			return cardpooldomain.ErrChargeCodeInsufficient
		}
		ids := make([]uint, 0, len(candidates))
		for _, code := range candidates {
			ids = append(ids, code.ID)
		}
		result := tx.Model(&cardpooldomain.ChargeCode{}).
			Where("id IN ? AND status = ?", ids, cardpooldomain.ChargeCodeUnused).
			Updates(map[string]any{
				"status":                 cardpooldomain.ChargeCodeReserved,
				"reserved_order_id":      orderID,
				"reserved_order_item_id": orderItemID,
				"updated_at":             now,
			})
		if result.Error != nil {
			return result.Error
		}
		if int(result.RowsAffected) != count {
			return cardpooldomain.ErrChargeCodeInsufficient
		}
		return tx.Where("reserved_order_id = ? AND reserved_order_item_id = ?", orderID, orderItemID).
			Order("id ASC").
			Find(&reserved).Error
	})
	return reserved, err
}

// ListReservedByOrderItem 返回某个订单项已预留的码（幂等发码用）。
func (s *ChargeCodeStore) ListReservedByOrderItem(orderID, orderItemID uint) ([]*cardpooldomain.ChargeCode, error) {
	var codes []*cardpooldomain.ChargeCode
	err := s.db.Where("reserved_order_id = ? AND reserved_order_item_id = ?", orderID, orderItemID).
		Order("id ASC").Find(&codes).Error
	return codes, err
}

// ReleaseOrderReservations 把某订单预留但未兑换的码退回库存（交付失败回滚）。
func (s *ChargeCodeStore) ReleaseOrderReservations(orderID uint, now time.Time) error {
	return s.db.Model(&cardpooldomain.ChargeCode{}).
		Where("reserved_order_id = ? AND status IN ?", orderID,
			[]string{cardpooldomain.ChargeCodeReserved}).
		Updates(map[string]any{
			"status":                 cardpooldomain.ChargeCodeUnused,
			"reserved_order_id":      nil,
			"reserved_order_item_id": nil,
			"updated_at":             now,
		}).Error
}

// VoidOrderReservations 作废某订单预留且未兑换的码（退款后禁止再兑换）。
func (s *ChargeCodeStore) VoidOrderReservations(orderID uint, now time.Time) error {
	return s.db.Model(&cardpooldomain.ChargeCode{}).
		Where("reserved_order_id = ? AND status IN ?", orderID,
			[]string{cardpooldomain.ChargeCodeReserved}).
		Updates(map[string]any{
			"status":     cardpooldomain.ChargeCodeFailed,
			"updated_at": now,
		}).Error
}

// VoidCode 单张作废：unused / reserved → failed。
func (s *ChargeCodeStore) VoidCode(id uint, now time.Time) error {
	result := s.db.Model(&cardpooldomain.ChargeCode{}).
		Where("id = ? AND status IN ?", id,
			[]string{cardpooldomain.ChargeCodeUnused, cardpooldomain.ChargeCodeReserved}).
		Updates(map[string]any{
			"status":     cardpooldomain.ChargeCodeFailed,
			"updated_at": now,
		})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return cardpooldomain.ErrChargeCodeVoided
	}
	return nil
}

// Finalize 把占用中的码结算成终态（used / unused / failed）。
func (s *ChargeCodeStore) Finalize(id uint, status, cardRef, note string, now time.Time) error {
	updates := map[string]any{
		"status":     status,
		"updated_at": now,
	}
	if cardRef != "" {
		updates["card_ref"] = cardRef
	}
	if note != "" {
		updates["note"] = note
	}
	if status == cardpooldomain.ChargeCodeUsed {
		updates["used_at"] = now
	}
	result := s.db.Model(&cardpooldomain.ChargeCode{}).
		Where("id = ? AND status = ?", id, cardpooldomain.ChargeCodeProcessing).
		Updates(updates)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return errors.New("cardpool: 兑换码状态已被其它请求改动")
	}
	return nil
}

// List 按创建时间倒序分页。
func (s *ChargeCodeStore) List(page, pageSize int) ([]*cardpooldomain.ChargeCode, int64, error) {
	if page <= 0 {
		page = 1
	}
	if pageSize <= 0 {
		pageSize = 20
	}
	var total int64
	if err := s.db.Model(&cardpooldomain.ChargeCode{}).Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var codes []*cardpooldomain.ChargeCode
	err := s.db.Order("id DESC").Limit(pageSize).Offset((page - 1) * pageSize).Find(&codes).Error
	if err != nil {
		return nil, 0, err
	}
	return codes, total, nil
}
