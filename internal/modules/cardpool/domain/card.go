package domain

import "time"

// CardRecord 是主站 SQLite 里的卡池主表：卡号与 CVV 只存 AES-256-GCM 密文，
// number_hash 用来做唯一约束与去重，BIN / 后四位明文存放供列表展示。
//
// 与文件版卡库（internal/paylink/cards.go）字段一一对应，迁移时可直接搬。
type CardRecord struct {
	ID                string     `gorm:"primaryKey;size:40"`
	Label             string     `gorm:"size:64"`
	Brand             string     `gorm:"size:16;index"`
	BIN               string     `gorm:"column:bin;size:12;index"`
	Last4             string     `gorm:"size:4;index"`
	NumberCipher      string     `gorm:"type:text;not null"`
	NumberHash        string     `gorm:"size:64;uniqueIndex;not null"`
	CVCCipher         string     `gorm:"type:text;not null"`
	ExpMonth          int        `gorm:"not null"`
	ExpYear           int        `gorm:"not null;index"`
	Holder            string     `gorm:"size:64;not null"`
	BillingCountry    string     `gorm:"size:2"`
	BillingState      string     `gorm:"size:64;index"`
	BillingPostalCode string     `gorm:"size:16;index"`
	BillingLine1      string     `gorm:"size:128"`
	BillingCity       string     `gorm:"size:64"`
	BillingEmail      string     `gorm:"size:128"`
	Status            string     `gorm:"size:16;not null;index"`
	ThreeDS           string     `gorm:"size:16;not null"`
	Notes             string     `gorm:"size:255"`
	UsageCount        int        `gorm:"not null;default:0"`
	LastResult        string     `gorm:"size:32"`
	LastUsedAt        *time.Time `gorm:"index"`
	// LeasedUntil / LeaseOwner 是一次直付任务的短期租约：避免并发请求选中同一张卡。
	LeasedUntil *time.Time `gorm:"index"`
	LeaseOwner  string     `gorm:"size:40"`
	CreatedAt   time.Time  `gorm:"index"`
	UpdatedAt   time.Time
}

// TableName 指定表名。
func (CardRecord) TableName() string { return "card_pool_cards" }

// CardEventRecord 是卡池审计流水。卡片被删除后事件仍保留，因此冗余存掩码与备注名。
type CardEventRecord struct {
	ID        uint      `gorm:"primarykey"`
	CardID    string    `gorm:"size:40;index;not null"`
	CardMask  string    `gorm:"size:48"`
	CardLabel string    `gorm:"size:64"`
	Action    string    `gorm:"size:32;index;not null"`
	Note      string    `gorm:"size:255"`
	CreatedAt time.Time `gorm:"index"`
}

// TableName 指定表名。
func (CardEventRecord) TableName() string { return "card_pool_card_events" }

// 审计动作。
const (
	CardEventCreated = "created"
	CardEventUpdated = "updated"
	CardEventReveal  = "reveal"
	CardEventResult  = "result"
	CardEventExport  = "export"
	CardEventDeleted = "deleted"
)
