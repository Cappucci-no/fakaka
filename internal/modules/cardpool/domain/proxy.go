package domain

import (
	"errors"
	"time"
)

// Proxy 是卡池出口池的一条住宅代理。租约与冷却都落在行上，保证「一单一出口」：
// 同一时刻一条代理只服务一个直付任务，失败后按次数加冷却。
type Proxy struct {
	ID             uint       `gorm:"primarykey" json:"id"`
	Label          string     `gorm:"size:64" json:"label"`
	Scheme         string     `gorm:"size:8;not null;default:'http'" json:"scheme"`
	Host           string     `gorm:"size:128;not null" json:"host"`
	Port           int        `gorm:"not null" json:"port"`
	Username       string     `gorm:"size:128" json:"username"`
	PasswordCipher string     `gorm:"type:text" json:"-"`
	Region         string     `gorm:"size:8;index" json:"region"`
	Status         string     `gorm:"size:16;not null;default:'active';index" json:"status"`
	LeasedUntil    *time.Time `gorm:"index" json:"leased_until,omitempty"`
	LeaseOwner     string     `gorm:"size:40" json:"-"`
	CooldownUntil  *time.Time `gorm:"index" json:"cooldown_until,omitempty"`
	Failures       int        `gorm:"not null;default:0" json:"failures"`
	LastOK         *time.Time `json:"last_ok,omitempty"`
	LastUsedAt     *time.Time `gorm:"index" json:"last_used_at,omitempty"`
	Notes          string     `gorm:"size:255" json:"notes,omitempty"`
	CreatedAt      time.Time  `gorm:"index" json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
}

// TableName 指定表名。
func (Proxy) TableName() string { return "card_pool_proxies" }

// 代理状态：active 可租；paused 手动停用；dead 多次失败后停用。
const (
	ProxyStatusActive = "active"
	ProxyStatusPaused = "paused"
	ProxyStatusDead   = "dead"
)

// ErrProxyUnavailable 表示池里没有可用代理；ErrProxyNotFound 表示代理不存在。
var (
	ErrProxyUnavailable = errors.New("cardpool: 没有可用代理")
	ErrProxyNotFound    = errors.New("cardpool: 代理不存在")
)

// ProxyCooldownBase 是单次失败的基础冷却，按失败次数线性放大、上限 4 倍。
const ProxyCooldownBase = 2 * time.Minute

// ProxyMaxFailures 达到后自动转 dead，不再参与调度。
const ProxyMaxFailures = 5

// ProxyLeaseTTL 是代理租约时长：略长于一次直付（90s），进程崩掉也能自动回收。
const ProxyLeaseTTL = 2 * time.Minute
