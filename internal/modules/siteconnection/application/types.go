package application

// 充值模式：决定交付后买家要做什么。
const (
	RedeemModeCardOnly        = "card_only"         // 只给卡密，买家自行去官网兑换
	RedeemModeCardWithSession = "card_with_session" // 卡密 + 登录态，买家提交到第三方充值平台
	RedeemModeHosted          = "hosted"            // 本站代跑自动充值
)

// RedeemGuide 是某条货源对应的充值指引。不同供货商的平台不同，
// 交付时按采购单的来源连接快照给买家，避免卡密与平台对不上。
type RedeemGuide struct {
	Mode       string `json:"mode"`        // 见 RedeemMode* 常量
	Platform   string `json:"platform"`    // 平台名，如 "AI168 充值中心"
	URL        string `json:"url"`         // 提交页地址
	FieldLabel string `json:"field_label"` // 需要买家填写的内容，如 "ChatGPT 登录态"
	Note       string `json:"note,omitempty"`
}

// CreateInput 创建对接连接输入。
type CreateInput struct {
	Name               string  `json:"name"`
	BaseURL            string  `json:"base_url"`
	ApiKey             string  `json:"api_key"`
	ApiSecret          string  `json:"api_secret"`
	Protocol           string  `json:"protocol"`
	CallbackURL        string  `json:"callback_url"`
	RetryMax           int     `json:"retry_max"`
	RetryIntervals     string  `json:"retry_intervals"`
	ExchangeRate       float64 `json:"exchange_rate"`
	PriceMarkupPercent float64 `json:"price_markup_percent"`
	PriceRoundingMode  string  `json:"price_rounding_mode"`
	AutoSyncPrice      bool    `json:"auto_sync_price"`
	// CategoryMarkups 按上游分类设置的加价百分比 {上游分类ID: 百分比}
	CategoryMarkups map[string]float64 `json:"category_markups"`
	RedeemGuide     RedeemGuide        `json:"redeem_guide"`
	// ConsoleURL 供货商后台地址，供运营工作台内嵌或新窗口打开；留空表示不提供。
	ConsoleURL string `json:"console_url"`
}

// UpdateInput 更新对接连接输入。
type UpdateInput struct {
	Name               string   `json:"name"`
	BaseURL            string   `json:"base_url"`
	ApiKey             string   `json:"api_key"`
	ApiSecret          string   `json:"api_secret"` // 为空则不更新
	Protocol           string   `json:"protocol"`
	CallbackURL        string   `json:"callback_url"`
	RetryMax           int      `json:"retry_max"`
	RetryIntervals     string   `json:"retry_intervals"`
	ExchangeRate       *float64 `json:"exchange_rate"`
	PriceMarkupPercent *float64 `json:"price_markup_percent"` // 指针类型，区分 0 和未传
	PriceRoundingMode  *string  `json:"price_rounding_mode"`
	AutoSyncPrice      *bool    `json:"auto_sync_price"`
	// CategoryMarkups 为 nil（字段未传）时不修改；传 {} 表示清空所有分类加价。
	CategoryMarkups map[string]float64 `json:"category_markups"`
	// RedeemGuide 为 nil（字段未传）时不修改。
	RedeemGuide *RedeemGuide `json:"redeem_guide"`
	// ConsoleURL 为 nil（字段未传）时不修改；传空字符串表示清空后台地址。
	ConsoleURL *string `json:"console_url"`
}

// PingResult 连接测试结果。
type PingResult struct {
	SiteName        string                 `json:"site_name"`
	ProtocolVersion string                 `json:"protocol_version"`
	UserID          uint                   `json:"user_id"`
	Balance         string                 `json:"balance"`
	Currency        string                 `json:"currency"`
	MemberLevel     map[string]interface{} `json:"member_level,omitempty"`
}
