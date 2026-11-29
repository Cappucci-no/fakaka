package cardpoolgormstore

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	cardpooldomain "github.com/Fakaka/internal/modules/cardpool/domain"
	"github.com/Fakaka/internal/paylink"

	"gorm.io/gorm"
)

// CardStore 是卡池的库版实现：卡池从 JSON 文件搬进主站 SQLite / PostgreSQL 之后，
// 卡、审计事件、兑换码、订单都落在一个库里，只有一个写者，也就不存在双写丢更新。
//
// 加解密仍然复用 internal/paylink 的 AES-256-GCM 参数，密文与文件版完全兼容，
// 迁移时只需要逐行搬字段。
type CardStore struct {
	db     *gorm.DB
	cipher func() (*paylink.CardCipher, error)
	now    func() time.Time
}

// NewCardStore 创建卡池存储。cipher 用懒加载：主密钥只在真正读写卡数据时才解析，
// 密钥缺失时不会拖垮整个后端启动，而是让卡池接口返回「不可用」。
func NewCardStore(db *gorm.DB, cipherProvider func() (*paylink.CardCipher, error)) *CardStore {
	return &CardStore{db: db, cipher: cipherProvider, now: time.Now}
}

// Path 返回存储标识，用于后台展示"数据在哪"（按实际数据库方言输出）。
func (s *CardStore) Path() string { return s.db.Dialector.Name() + ":card_pool_cards" }

// Count 返回卡池总数。
func (s *CardStore) Count() int {
	var total int64
	if err := s.db.Model(&cardpooldomain.CardRecord{}).Count(&total).Error; err != nil {
		return 0
	}
	return int(total)
}

// Create 校验并新增一张卡，返回掩码视图。
func (s *CardStore) Create(in paylink.CardInput) (paylink.CardView, error) {
	prepared, err := paylink.PrepareCardCreate(in, s.now())
	if err != nil {
		return paylink.CardView{}, err
	}
	cipher, err := s.cipher()
	if err != nil {
		return paylink.CardView{}, err
	}
	numberCipher, err := cipher.Seal(prepared.Number)
	if err != nil {
		return paylink.CardView{}, err
	}
	cvcCipher, err := cipher.Seal(prepared.CVC)
	if err != nil {
		return paylink.CardView{}, err
	}

	now := s.now()
	record := &cardpooldomain.CardRecord{
		ID:                newCardID(),
		Label:             strings.TrimSpace(in.Label),
		Brand:             prepared.Brand,
		BIN:               prepared.BIN,
		Last4:             prepared.Last4,
		NumberCipher:      numberCipher,
		NumberHash:        paylink.NumberHash(prepared.Number),
		CVCCipher:         cvcCipher,
		ExpMonth:          prepared.ExpMonth,
		ExpYear:           prepared.ExpYear,
		Holder:            prepared.Holder,
		BillingCountry:    prepared.Billing.Country,
		BillingState:      prepared.Billing.State,
		BillingPostalCode: prepared.Billing.PostalCode,
		BillingLine1:      prepared.Billing.Line1,
		BillingCity:       prepared.Billing.City,
		BillingEmail:      prepared.Billing.Email,
		Status:            prepared.Status,
		ThreeDS:           prepared.ThreeDS,
		Notes:             strings.TrimSpace(in.Notes),
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	err = s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(record).Error; err != nil {
			if isUniqueViolation(err) {
				return fmt.Errorf("%w：后四位 %s", paylink.ErrCardDuplicate, record.Last4)
			}
			return err
		}
		return s.appendEvent(tx, record, cardpooldomain.CardEventCreated,
			fmt.Sprintf("%s %s 后四位 %s", record.Brand, record.BIN, record.Last4), now)
	})
	if err != nil {
		return paylink.CardView{}, err
	}
	return recordView(record, now), nil
}

// Update 局部更新：空字段保持原值，卡号 / CVV / 有效期传了才替换。
func (s *CardStore) Update(id string, in paylink.CardInput) (paylink.CardView, error) {
	var view paylink.CardView
	err := s.db.Transaction(func(tx *gorm.DB) error {
		record, err := s.find(tx, id)
		if err != nil {
			return err
		}
		now := s.now()
		patch, err := paylink.PrepareCardPatch(in, record.Brand, now)
		if err != nil {
			return err
		}
		if len(patch.Changed) == 0 {
			view = recordView(record, now)
			return nil
		}
		cipher, err := s.cipher()
		if err != nil {
			return err
		}
		if patch.HasNumber {
			hash := paylink.NumberHash(patch.Number)
			var duplicate int64
			if err := tx.Model(&cardpooldomain.CardRecord{}).
				Where("number_hash = ? AND id <> ?", hash, record.ID).
				Count(&duplicate).Error; err != nil {
				return err
			}
			if duplicate > 0 {
				return fmt.Errorf("%w：后四位 %s", paylink.ErrCardDuplicate, patch.Last4)
			}
			sealed, err := cipher.Seal(patch.Number)
			if err != nil {
				return err
			}
			record.NumberCipher = sealed
			record.NumberHash = hash
			record.Brand = patch.Brand
			record.BIN = patch.BIN
			record.Last4 = patch.Last4
		}
		if patch.HasCVC {
			sealed, err := cipher.Seal(patch.CVC)
			if err != nil {
				return err
			}
			record.CVCCipher = sealed
		}
		if patch.HasExpiry {
			record.ExpMonth, record.ExpYear = patch.ExpMonth, patch.ExpYear
		}
		if patch.HasHolder {
			record.Holder = patch.Holder
		}
		if patch.HasBilling {
			mergeBilling(record, patch.Billing)
		}
		if patch.HasLabel {
			record.Label = patch.Label
		}
		if patch.HasStatus {
			record.Status = patch.Status
		}
		if patch.HasThreeDS {
			record.ThreeDS = patch.ThreeDS
		}
		if patch.HasNotes {
			record.Notes = patch.Notes
		}
		record.UpdatedAt = now
		if err := tx.Save(record).Error; err != nil {
			return err
		}
		note := strings.Join(patch.Changed, "、")
		if patch.HasNumber {
			note += "（后四位 " + record.Last4 + "）"
		}
		if err := s.appendEvent(tx, record, cardpooldomain.CardEventUpdated, note, now); err != nil {
			return err
		}
		view = recordView(record, now)
		return nil
	})
	return view, err
}

// Delete 删除一张卡（审计事件保留）。
func (s *CardStore) Delete(id string) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		record, err := s.find(tx, id)
		if err != nil {
			return err
		}
		now := s.now()
		if err := s.appendEvent(tx, record, cardpooldomain.CardEventDeleted, "删除卡片", now); err != nil {
			return err
		}
		return tx.Delete(&cardpooldomain.CardRecord{}, "id = ?", record.ID).Error
	})
}

// Reveal 解密并返回完整卡号与 CVV，同时记一条 reveal 审计。
func (s *CardStore) Reveal(id string) (paylink.CardReveal, error) {
	var reveal paylink.CardReveal
	err := s.db.Transaction(func(tx *gorm.DB) error {
		record, err := s.find(tx, id)
		if err != nil {
			return err
		}
		cipher, err := s.cipher()
		if err != nil {
			return err
		}
		number, err := cipher.Open(record.NumberCipher)
		if err != nil {
			return err
		}
		cvc, err := cipher.Open(record.CVCCipher)
		if err != nil {
			return err
		}
		now := s.now()
		if err := s.appendEvent(tx, record, cardpooldomain.CardEventReveal, "读取明文卡号", now); err != nil {
			return err
		}
		reveal = paylink.CardReveal{
			ID:       record.ID,
			Brand:    record.Brand,
			Number:   number,
			Expiry:   paylink.ExpiryString(record.ExpMonth, record.ExpYear),
			ExpMonth: record.ExpMonth,
			ExpYear:  record.ExpYear,
			CVC:      cvc,
			Holder:   record.Holder,
			Billing:  recordBilling(record),
			Status:   record.Status,
			ThreeDS:  record.ThreeDS,
		}
		return nil
	})
	return reveal, err
}

// RecordResult 记录一次直付结果并更新卡状态（被拒转 dead，成功复活 dead 卡）。
func (s *CardStore) RecordResult(id, result, threeDS, note string) (paylink.CardView, error) {
	result = strings.TrimSpace(result)
	if result == "" {
		return paylink.CardView{}, errors.New("paylink: 结果不能为空（succeeded / card_declined / authentication_required …）")
	}
	var view paylink.CardView
	err := s.db.Transaction(func(tx *gorm.DB) error {
		record, err := s.find(tx, id)
		if err != nil {
			return err
		}
		now := s.now()
		record.UsageCount++
		record.LastResult = result
		record.LastUsedAt = &now
		record.LeasedUntil = nil
		record.LeaseOwner = ""
		if value := strings.TrimSpace(threeDS); value != "" {
			parsed, err := paylink.ParseThreeDS(value)
			if err != nil {
				return err
			}
			record.ThreeDS = parsed
		}
		switch result {
		case "card_declined", "expired_card", "lost_card", "stolen_card", "pickup_card":
			record.Status = paylink.CardStatusDead
		case "succeeded":
			if record.Status == paylink.CardStatusDead {
				record.Status = paylink.CardStatusActive
			}
		}
		record.UpdatedAt = now
		if err := tx.Save(record).Error; err != nil {
			return err
		}
		detail := result
		if record.ThreeDS != "" {
			detail += " 3DS=" + record.ThreeDS
		}
		if strings.TrimSpace(note) != "" {
			detail += " " + strings.TrimSpace(note)
		}
		if err := s.appendEvent(tx, record, cardpooldomain.CardEventResult, detail, now); err != nil {
			return err
		}
		view = recordView(record, now)
		return nil
	})
	return view, err
}

// NextActive 挑一张可用卡：active、未过期、最久未用优先。
func (s *CardStore) NextActive() (paylink.CardView, error) {
	now := s.now()
	var record cardpooldomain.CardRecord
	err := s.db.
		Where("status = ?", paylink.CardStatusActive).
		Where("(exp_year > ? OR (exp_year = ? AND exp_month >= ?))", now.Year(), now.Year(), int(now.Month())).
		Where("(leased_until IS NULL OR leased_until < ?)", now).
		Order("CASE WHEN last_used_at IS NULL THEN 0 ELSE 1 END, last_used_at ASC, created_at ASC, id ASC").
		First(&record).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return paylink.CardView{}, errors.New("paylink: 卡库里没有可用卡（active 且未过期）")
	}
	if err != nil {
		return paylink.CardView{}, err
	}
	return recordView(&record, now), nil
}

// LeaseNext 原子租一张可用卡（active、未过期、无有效租约），供一次直付任务独占。
// 租约到期自动失效，进程崩掉也不会把卡永久锁死。
func (s *CardStore) LeaseNext(owner string, ttl time.Duration) (paylink.CardView, error) {
	now := s.now()
	until := now.Add(ttl)
	available := s.db.Model(&cardpooldomain.CardRecord{}).
		Select("id").
		Where("status = ?", paylink.CardStatusActive).
		Where("(exp_year > ? OR (exp_year = ? AND exp_month >= ?))", now.Year(), now.Year(), int(now.Month())).
		Where("(leased_until IS NULL OR leased_until < ?)", now).
		Order("CASE WHEN last_used_at IS NULL THEN 0 ELSE 1 END, last_used_at ASC, created_at ASC, id ASC").
		Limit(1)

	result := s.db.Model(&cardpooldomain.CardRecord{}).
		Where("id = (?)", available).
		Where("(leased_until IS NULL OR leased_until < ?)", now).
		Updates(map[string]any{
			"leased_until": until,
			"lease_owner":  owner,
			"updated_at":   now,
		})
	if result.Error != nil {
		return paylink.CardView{}, result.Error
	}
	if result.RowsAffected == 0 {
		return paylink.CardView{}, errors.New("paylink: 卡库里没有可用卡（active、未过期且未租出）")
	}
	var record cardpooldomain.CardRecord
	if err := s.db.Where("lease_owner = ? AND leased_until = ?", owner, until).First(&record).Error; err != nil {
		return paylink.CardView{}, err
	}
	return recordView(&record, now), nil
}

// Lease 租下一张指定的卡；已被其它未过期租约占用时返回 ErrCardLeased。
func (s *CardStore) Lease(id, owner string, ttl time.Duration) (paylink.CardView, error) {
	now := s.now()
	until := now.Add(ttl)
	result := s.db.Model(&cardpooldomain.CardRecord{}).
		Where("id = ?", strings.TrimSpace(id)).
		Where("status = ?", paylink.CardStatusActive).
		Where("(leased_until IS NULL OR leased_until < ?)", now).
		Updates(map[string]any{
			"leased_until": until,
			"lease_owner":  owner,
			"updated_at":   now,
		})
	if result.Error != nil {
		return paylink.CardView{}, result.Error
	}
	if result.RowsAffected == 0 {
		if _, err := s.Get(id); err != nil {
			return paylink.CardView{}, err
		}
		return paylink.CardView{}, fmt.Errorf("%w：%s", paylink.ErrCardLeased, id)
	}
	var record cardpooldomain.CardRecord
	if err := s.db.Where("lease_owner = ? AND leased_until = ?", owner, until).First(&record).Error; err != nil {
		return paylink.CardView{}, err
	}
	return recordView(&record, now), nil
}

// ReleaseIfOwner 释放租约：只有租约仍属于本次任务时才清，避免误释放别人的租约。// ReleaseIfOwner 释放租约：只有租约仍属于本次任务时才清，避免误释放别人的租约。
func (s *CardStore) ReleaseIfOwner(id, owner string) error {
	now := s.now()
	return s.db.Model(&cardpooldomain.CardRecord{}).
		Where("id = ? AND lease_owner = ?", strings.TrimSpace(id), owner).
		Updates(map[string]any{"leased_until": nil, "lease_owner": "", "updated_at": now}).Error
}

// Get 按 ID 返回掩码视图。// Get 按 ID 返回掩码视图。
func (s *CardStore) Get(id string) (paylink.CardView, error) {
	record, err := s.find(s.db, id)
	if err != nil {
		return paylink.CardView{}, err
	}
	return recordView(record, s.now()), nil
}

// List 返回掩码视图，支持状态与关键字过滤。
func (s *CardStore) List(filter paylink.CardFilter) []paylink.CardView {
	query := s.db.Model(&cardpooldomain.CardRecord{})
	if status := strings.TrimSpace(filter.Status); status != "" {
		query = query.Where("status = ?", status)
	}
	if keyword := strings.ToLower(strings.TrimSpace(filter.Query)); keyword != "" {
		like := "%" + keyword + "%"
		query = query.Where(
			"LOWER(label) LIKE ? OR LOWER(holder) LIKE ? OR LOWER(notes) LIKE ? OR LOWER(billing_state) LIKE ? OR LOWER(billing_postal_code) LIKE ? OR bin LIKE ? OR last4 LIKE ?",
			like, like, like, like, like, like, like,
		)
	}
	var records []cardpooldomain.CardRecord
	if err := query.Order("created_at DESC").Find(&records).Error; err != nil {
		return nil
	}
	now := s.now()
	views := make([]paylink.CardView, 0, len(records))
	for index := range records {
		views = append(views, recordView(&records[index], now))
	}
	return views
}

// Events 返回单卡审计流水（旧 → 新）。
func (s *CardStore) Events(id string) ([]paylink.CardEvent, error) {
	if _, err := s.find(s.db, id); err != nil {
		return nil, err
	}
	var records []cardpooldomain.CardEventRecord
	if err := s.db.Where("card_id = ?", strings.TrimSpace(id)).Order("id ASC").Find(&records).Error; err != nil {
		return nil, err
	}
	events := make([]paylink.CardEvent, 0, len(records))
	for _, record := range records {
		events = append(events, paylink.CardEvent{At: record.CreatedAt, Action: record.Action, Note: record.Note})
	}
	return events, nil
}

// AllEvents 返回全库审计流水（时间倒序）。
func (s *CardStore) AllEvents(limit int) []paylink.CardEventEntry {
	if limit <= 0 {
		limit = 200
	}
	var records []cardpooldomain.CardEventRecord
	if err := s.db.Order("id DESC").Limit(limit).Find(&records).Error; err != nil {
		return nil
	}
	entries := make([]paylink.CardEventEntry, 0, len(records))
	for _, record := range records {
		entries = append(entries, paylink.CardEventEntry{
			CardID:       record.CardID,
			Label:        record.CardLabel,
			NumberMasked: record.CardMask,
			At:           record.CreatedAt,
			Action:       record.Action,
			Note:         record.Note,
		})
	}
	return entries
}

func (s *CardStore) find(tx *gorm.DB, id string) (*cardpooldomain.CardRecord, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, errors.New("paylink: 缺少卡片 ID")
	}
	var record cardpooldomain.CardRecord
	if err := tx.Where("id = ?", id).First(&record).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, fmt.Errorf("%w：%s", paylink.ErrCardNotFound, id)
		}
		return nil, err
	}
	return &record, nil
}

func (s *CardStore) appendEvent(tx *gorm.DB, record *cardpooldomain.CardRecord, action, note string, now time.Time) error {
	return tx.Create(&cardpooldomain.CardEventRecord{
		CardID:    record.ID,
		CardMask:  paylink.MaskCardNumber(record.Brand, record.Last4),
		CardLabel: record.Label,
		Action:    action,
		Note:      note,
		CreatedAt: now,
	}).Error
}

func recordView(record *cardpooldomain.CardRecord, now time.Time) paylink.CardView {
	expired := paylink.ValidateExpiry(record.ExpMonth, record.ExpYear, now) != nil
	return paylink.CardView{
		ID:           record.ID,
		Label:        record.Label,
		Brand:        record.Brand,
		Bin:          record.BIN,
		Last4:        record.Last4,
		NumberMasked: paylink.MaskCardNumber(record.Brand, record.Last4),
		ExpMonth:     record.ExpMonth,
		ExpYear:      record.ExpYear,
		Expiry:       paylink.ExpiryString(record.ExpMonth, record.ExpYear),
		Expired:      expired,
		Holder:       record.Holder,
		Billing:      recordBilling(record),
		Status:       record.Status,
		ThreeDS:      record.ThreeDS,
		Notes:        record.Notes,
		UsageCount:   record.UsageCount,
		LastResult:   record.LastResult,
		LastUsedAt:   record.LastUsedAt,
		CreatedAt:    record.CreatedAt,
		UpdatedAt:    record.UpdatedAt,
	}
}

func recordBilling(record *cardpooldomain.CardRecord) paylink.BillingAddress {
	return paylink.BillingAddress{
		Country:    record.BillingCountry,
		State:      record.BillingState,
		PostalCode: record.BillingPostalCode,
		Line1:      record.BillingLine1,
		City:       record.BillingCity,
		Email:      record.BillingEmail,
	}
}

func mergeBilling(record *cardpooldomain.CardRecord, patch paylink.BillingAddress) {
	if patch.Country != "" {
		record.BillingCountry = patch.Country
	}
	if patch.State != "" {
		record.BillingState = patch.State
	}
	if patch.PostalCode != "" {
		record.BillingPostalCode = patch.PostalCode
	}
	if patch.Line1 != "" {
		record.BillingLine1 = patch.Line1
	}
	if patch.City != "" {
		record.BillingCity = patch.City
	}
	if patch.Email != "" {
		record.BillingEmail = patch.Email
	}
}

func newCardID() string {
	buf := make([]byte, 6)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("card_%d", time.Now().UnixNano())
	}
	return "card_" + hex.EncodeToString(buf)
}

// isUniqueViolation 用错误文本判断唯一约束冲突：SQLite 与 PostgreSQL 的驱动返回
// 不同错误类型，文本匹配是跨数据库唯一不引依赖的做法。
func isUniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	text := strings.ToLower(err.Error())
	return strings.Contains(text, "unique") || strings.Contains(text, "duplicate key")
}
