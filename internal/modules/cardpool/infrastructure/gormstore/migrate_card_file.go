package cardpoolgormstore

import (
	"errors"
	"fmt"
	"os"
	"strings"

	cardpooldomain "github.com/Fakaka/internal/modules/cardpool/domain"
	"github.com/Fakaka/internal/paylink"

	"gorm.io/gorm"
)

// CardCipherProvider 返回卡池主密钥的懒加载函数：优先 PAYLINK_CARD_KEY，其次
// PAYLINK_CARD_KEY_FILE（默认 ./cards.json.key）。库版卡库不会自动生成新密钥，
// 密钥缺失就直接报错，避免拿新密钥去解旧密文。
func CardCipherProvider() func() (*paylink.CardCipher, error) {
	return func() (*paylink.CardCipher, error) {
		keyFile := strings.TrimSpace(os.Getenv("PAYLINK_CARD_KEY_FILE"))
		if keyFile == "" {
			keyFile = "cards.json.key"
		}
		key, err := paylink.LoadCardKey(keyFile)
		if err != nil {
			return nil, err
		}
		return paylink.NewCardCipher(key)
	}
}

// MigrateCardFile 把旧的 cards.json 卡库一次性导入库表。幂等：
//   - 文件不存在 → 什么都不做；
//   - 库里已有卡 → 直接跳过（避免每次启动重导）；
//   - 每张卡连同它的审计事件一起搬过去，明文重新用同一把密钥加密。
//
// 迁移完成后旧文件保留不动，作为回滚备份；迁移过程中的解密会在旧文件里补一条
// reveal 审计事件，属预期副作用。
func MigrateCardFile(db *gorm.DB, path string, cipherProvider func() (*paylink.CardCipher, error)) (int, error) {
	if db == nil {
		return 0, errors.New("cardpool: 数据库未初始化")
	}
	path = strings.TrimSpace(path)
	if path == "" {
		return 0, nil
	}
	if _, err := os.Stat(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, nil
		}
		return 0, fmt.Errorf("cardpool: 读取旧卡库 %s: %w", path, err)
	}
	var existing int64
	if err := db.Model(&cardpooldomain.CardRecord{}).Count(&existing).Error; err != nil {
		return 0, err
	}
	if existing > 0 {
		return 0, nil
	}
	cipher, err := cipherProvider()
	if err != nil {
		return 0, err
	}
	legacy, err := paylink.OpenCardStore(path)
	if err != nil {
		return 0, err
	}

	imported := 0
	views := legacy.List(paylink.CardFilter{})
	for _, view := range views {
		reveal, err := legacy.Reveal(view.ID)
		if err != nil {
			return imported, fmt.Errorf("cardpool: 解密旧卡 %s 失败: %w", view.ID, err)
		}
		numberCipher, err := cipher.Seal(reveal.Number)
		if err != nil {
			return imported, err
		}
		cvcCipher, err := cipher.Seal(reveal.CVC)
		if err != nil {
			return imported, err
		}
		record := &cardpooldomain.CardRecord{
			ID:                view.ID,
			Label:             view.Label,
			Brand:             view.Brand,
			BIN:               view.Bin,
			Last4:             view.Last4,
			NumberCipher:      numberCipher,
			NumberHash:        paylink.NumberHash(reveal.Number),
			CVCCipher:         cvcCipher,
			ExpMonth:          view.ExpMonth,
			ExpYear:           view.ExpYear,
			Holder:            view.Holder,
			BillingCountry:    view.Billing.Country,
			BillingState:      view.Billing.State,
			BillingPostalCode: view.Billing.PostalCode,
			BillingLine1:      view.Billing.Line1,
			BillingCity:       view.Billing.City,
			BillingEmail:      view.Billing.Email,
			Status:            view.Status,
			ThreeDS:           view.ThreeDS,
			Notes:             view.Notes,
			UsageCount:        view.UsageCount,
			LastResult:        view.LastResult,
			LastUsedAt:        view.LastUsedAt,
			CreatedAt:         view.CreatedAt,
			UpdatedAt:         view.UpdatedAt,
		}
		events, err := legacy.Events(view.ID)
		if err != nil {
			return imported, err
		}
		err = db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Create(record).Error; err != nil {
				return err
			}
			for _, event := range events {
				if err := tx.Create(&cardpooldomain.CardEventRecord{
					CardID:    record.ID,
					CardMask:  view.NumberMasked,
					CardLabel: record.Label,
					Action:    event.Action,
					Note:      event.Note,
					CreatedAt: event.At,
				}).Error; err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return imported, fmt.Errorf("cardpool: 导入卡 %s 失败: %w", view.ID, err)
		}
		imported++
	}
	return imported, nil
}
