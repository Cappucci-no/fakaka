package cardpoolgormstore

import (
	"errors"
	"fmt"
	"strings"
	"time"

	cardpooldomain "github.com/Fakaka/internal/modules/cardpool/domain"
	"github.com/Fakaka/internal/paylink"

	"gorm.io/gorm"
)

// ProxyStore 持久化出口代理池与租约：一条代理同一时刻只服务一个直付任务，
// 失败后按次数加冷却，达到上限转 dead。
type ProxyStore struct {
	db     *gorm.DB
	cipher func() (*paylink.CardCipher, error)
	now    func() time.Time
}

// NewProxyStore 创建代理池存储。密码与卡号共用同一套 AES-256-GCM 密钥。
func NewProxyStore(db *gorm.DB, cipher func() (*paylink.CardCipher, error)) *ProxyStore {
	return &ProxyStore{db: db, cipher: cipher, now: time.Now}
}

// Create 新增一条代理（密码加密存）。
func (s *ProxyStore) Create(proxy *cardpooldomain.Proxy, password string) error {
	if strings.TrimSpace(password) != "" {
		sealed, err := s.seal(password)
		if err != nil {
			return err
		}
		proxy.PasswordCipher = sealed
	}
	now := s.now()
	if strings.TrimSpace(proxy.Status) == "" {
		proxy.Status = cardpooldomain.ProxyStatusActive
	}
	proxy.CreatedAt = now
	proxy.UpdatedAt = now
	return s.db.Create(proxy).Error
}

// Update 局部更新：状态 / 备注 / 密码。
func (s *ProxyStore) Update(id uint, status, notes, password string) error {
	updates := map[string]any{"updated_at": s.now()}
	if strings.TrimSpace(status) != "" {
		updates["status"] = status
	}
	if strings.TrimSpace(notes) != "" {
		updates["notes"] = strings.TrimSpace(notes)
	}
	if strings.TrimSpace(password) != "" {
		sealed, err := s.seal(password)
		if err != nil {
			return err
		}
		updates["password_cipher"] = sealed
	}
	result := s.db.Model(&cardpooldomain.Proxy{}).Where("id = ?", id).Updates(updates)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return fmt.Errorf("%w：代理 %d", cardpooldomain.ErrProxyNotFound, id)
	}
	return nil
}

// Delete 删除一条代理。
func (s *ProxyStore) Delete(id uint) error {
	result := s.db.Delete(&cardpooldomain.Proxy{}, id)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return fmt.Errorf("%w：代理 %d", cardpooldomain.ErrProxyNotFound, id)
	}
	return nil
}

// List 返回代理列表（不含明文密码）。
func (s *ProxyStore) List() ([]cardpooldomain.Proxy, error) {
	var proxies []cardpooldomain.Proxy
	if err := s.db.Order("id ASC").Find(&proxies).Error; err != nil {
		return nil, err
	}
	return proxies, nil
}

// Lease 原子租一条可用代理：active、无有效租约、不在冷却中，最久未用优先。
func (s *ProxyStore) Lease(owner string, ttl time.Duration) (*cardpooldomain.Proxy, error) {
	now := s.now()
	until := now.Add(ttl)
	available := s.db.Model(&cardpooldomain.Proxy{}).
		Select("id").
		Where("status = ?", cardpooldomain.ProxyStatusActive).
		Where("(leased_until IS NULL OR leased_until < ?)", now).
		Where("(cooldown_until IS NULL OR cooldown_until < ?)", now).
		Order("CASE WHEN last_used_at IS NULL THEN 0 ELSE 1 END, last_used_at ASC, id ASC").
		Limit(1)

	result := s.db.Model(&cardpooldomain.Proxy{}).
		Where("id = (?)", available).
		Where("(leased_until IS NULL OR leased_until < ?)", now).
		Updates(map[string]any{
			"leased_until": until,
			"lease_owner":  owner,
			"last_used_at": now,
			"updated_at":   now,
		})
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected == 0 {
		return nil, cardpooldomain.ErrProxyUnavailable
	}
	var proxy cardpooldomain.Proxy
	if err := s.db.Where("lease_owner = ? AND leased_until = ?", owner, until).First(&proxy).Error; err != nil {
		return nil, err
	}
	return &proxy, nil
}

// Release 释放租约（只释放自己租的那条）。
func (s *ProxyStore) Release(id uint, owner string) error {
	return s.db.Model(&cardpooldomain.Proxy{}).
		Where("id = ? AND lease_owner = ?", id, owner).
		Updates(map[string]any{"leased_until": gorm.Expr("NULL"), "lease_owner": "", "updated_at": s.now()}).Error
}

// Report 记录一次出口结果：成功清零，失败累加并按次数加冷却，达上限转 dead。
func (s *ProxyStore) Report(id uint, ok bool) error {
	now := s.now()
	var proxy cardpooldomain.Proxy
	if err := s.db.First(&proxy, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return fmt.Errorf("%w：代理 %d", cardpooldomain.ErrProxyNotFound, id)
		}
		return err
	}
	updates := map[string]any{"updated_at": now}
	if ok {
		updates["failures"] = 0
		// 显式 NULL：map 里给 nil 在部分驱动上会被当成"未提供"而跳过。
		updates["cooldown_until"] = gorm.Expr("NULL")
		updates["last_ok"] = now
	} else {
		failures := proxy.Failures + 1
		cooldown := cardpooldomain.ProxyCooldownBase * time.Duration(failures)
		if limit := cardpooldomain.ProxyCooldownBase * 4; cooldown > limit {
			cooldown = limit
		}
		updates["failures"] = failures
		updates["cooldown_until"] = now.Add(cooldown)
		if failures >= cardpooldomain.ProxyMaxFailures {
			updates["status"] = cardpooldomain.ProxyStatusDead
		}
	}
	return s.db.Model(&cardpooldomain.Proxy{}).Where("id = ?", id).Updates(updates).Error
}

// Password 解密代理密码，供组装 DSN 使用。
func (s *ProxyStore) Password(proxy *cardpooldomain.Proxy) (string, error) {
	if proxy == nil || strings.TrimSpace(proxy.PasswordCipher) == "" {
		return "", nil
	}
	sealed, err := s.cipher()
	if err != nil {
		return "", err
	}
	return sealed.Open(proxy.PasswordCipher)
}

func (s *ProxyStore) seal(plain string) (string, error) {
	cipher, err := s.cipher()
	if err != nil {
		return "", err
	}
	return cipher.Seal(plain)
}
