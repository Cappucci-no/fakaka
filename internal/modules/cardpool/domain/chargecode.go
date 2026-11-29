package domain

import (
	"errors"
	"time"
)

// ChargeCode 是一次性充值兑换码：用户买东西拿到码，把码 + ChatGPT 登录态粘到
// 兑换页，后台就用卡池的卡自动跑一次卡直付。
//
// 库里只存 SHA-256 哈希与前缀掩码，明文码只在生成的那一刻返回一次；这样即使
// 库被拖走也没法直接拿去兑换。
type ChargeCode struct {
	ID       uint   `gorm:"primarykey" json:"id"`
	CodeHash string `gorm:"size:64;uniqueIndex;not null" json:"-"`
	// CodeCipher 是兑换码明文的 AES-256-GCM 密文：只在发给用户/展示订单时需要解出，
	// 校验仍然走 CodeHash，库里不存明文。
	CodeCipher string `gorm:"type:text" json:"-"`
	CodeMask   string `gorm:"size:48;not null" json:"code_mask"`
	Product    string `gorm:"size:64;index;not null" json:"product"`
	Status     string `gorm:"size:16;index;not null" json:"status"`
	Attempts   int    `gorm:"not null;default:0" json:"attempts"`
	CardRef    string `gorm:"size:64" json:"card_ref,omitempty"`
	// ReservedOrderID / ReservedOrderItemID 记录这张码卖给了哪一笔订单项，用于幂等发码
	// 与退款后禁止兑换。
	ReservedOrderID     *uint      `gorm:"index" json:"reserved_order_id,omitempty"`
	ReservedOrderItemID *uint      `gorm:"index" json:"reserved_order_item_id,omitempty"`
	Note                string     `gorm:"size:255" json:"note,omitempty"`
	UsedAt              *time.Time `json:"used_at,omitempty"`
	CreatedAt           time.Time  `gorm:"index" json:"created_at"`
	UpdatedAt           time.Time  `json:"updated_at"`
}

// TableName 指定表名。
func (ChargeCode) TableName() string { return "card_pool_charge_codes" }

// 兑换码状态：unused 库存；reserved 已随订单卖出；processing 正在跑直付；
// used 已兑换成功；failed 已作废（退款或人工）。
const (
	ChargeCodeUnused     = "unused"
	ChargeCodeReserved   = "reserved"
	ChargeCodeProcessing = "processing"
	ChargeCodeUsed       = "used"
	ChargeCodeFailed     = "failed"
)

// 兑换码商品类型：目前只做 PH 区 ChatGPT Plus 代充。
const (
	ProductChatGPTPlusPH = "chatgpt_plus_ph"
)

// ErrChargeCodeVoided 表示这张码已经被使用或已经作废，不能再作废。
var ErrChargeCodeVoided = errors.New("cardpool: 兑换码已使用或已作废")

// ErrChargeCodeInsufficient 表示库存不足以交付这一单。
var ErrChargeCodeInsufficient = errors.New("cardpool: 兑换码库存不足")

// MaxChargeCodeAttempts 是同一个码允许的直付尝试次数（被拒/3DS 不消耗，但要防刷）。
const MaxChargeCodeAttempts = 3

// MaxChargeCodeIssueBatch 是单次发码上限，避免一个请求把库塞爆。
const MaxChargeCodeIssueBatch = 500

// MaskChargeCode 只保留前缀与后四位，用于列表展示与审计。
func MaskChargeCode(code string) string {
	if len(code) <= 8 {
		return "****"
	}
	return code[:4] + "-****-" + code[len(code)-4:]
}
