// Package paylink 实现 ChatGPT（OpenAI）结账会话到 Stripe 本地支付方式跳转链接的
// 有状态提取流程，也就是圈内所说的「提链」。
//
// 链路依据 2026 年 7-8 月的 HAR 观测整理，串行顺序固定：
//
//	1  accessToken           GET  chatgpt.com/api/auth/session
//	2  建单                  POST chatgpt.com/backend-api/payments/checkout
//	3  结账页初始化          POST api.stripe.com/v1/payment_pages/{id}/init
//	4  OpenAI 税务地址       POST chatgpt.com/backend-api/payments/checkout/{id}/taxes
//	5  Stripe 税务区域       POST api.stripe.com/v1/payment_pages/{id}/update_tax_region
//	6  Stripe 客户信息       POST api.stripe.com/v1/payment_pages/{id}/customer
//	7  OpenAI 结账快照       POST chatgpt.com/backend-api/payments/checkout/{id}/snapshot
//	8  pre_confirm           仅 kakao_pay / momo，POST .../pre_confirm
//	9  创建 PaymentMethod    POST api.stripe.com/v1/payment_methods
//	10 confirm               POST api.stripe.com/v1/payment_pages/{id}/confirm
//	11 approve               手动审批分支，POST .../approve
//	12 取 redirect_to_url    响应内联或轮询 GET .../payment_pages/{id}
//
// 两条硬约束写进了实现里：整条链路必须复用同一个 HTTP 会话与同一个代理出口 IP
// （中途换节点 Stripe 会回 invalid_request_error，所以本包不做运行期代理切换）；
// 金额核对必须取税务更新后的快照 amount_total，而不是 init 返回的裸价。
//
// 金额篡改、促销码注入、零元分支不在实现范围内：12 步流程只做原价提链。
package paylink

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// 步骤名，同时也是 Steps 覆盖表的键。
const (
	StepSession             = "session"
	StepCreateCheckout      = "create_checkout"
	StepInit                = "init"
	StepOAITaxes            = "oai_taxes"
	StepStripeTaxRegion     = "stripe_tax_region"
	StepStripeCustomer      = "stripe_customer"
	StepOAISnapshot         = "oai_snapshot"
	StepPreConfirm          = "pre_confirm"
	StepCreatePaymentMethod = "create_payment_method"
	StepConfirm             = "confirm"
	StepApprove             = "approve"
	StepRetrieve            = "retrieve"
)

const (
	defaultOAIBaseURL    = "https://chatgpt.com"
	defaultStripeBaseURL = "https://api.stripe.com"
	defaultPlanName      = "chatgptplusplan"
	defaultEntryPoint    = "all_plans_pricing_modal"
	defaultUIMode        = "custom"

	// DefaultPollTimeout 是轮询 redirect_to_url 的上限：Kakao Pay / MoMo 这类第三方
	// 钱包与 Stripe 后端握手偏慢，confirm 当场可能只返回 incomplete。
	DefaultPollTimeout  = 90 * time.Second
	DefaultPollInterval = 3 * time.Second
	DefaultTimeout      = 45 * time.Second
	// DefaultRetries 只针对 5xx / 429 的重试次数，4xx 直接返回，避免掩盖问题。
	DefaultRetries = 2
)

// Config 是一次提链任务的完整参数。
type Config struct {
	// AccessToken 可直接给定短期 JWT，跳过第 1 步的会话轮询。
	AccessToken string
	// SessionToken 是浏览器里的 __Secure-next-auth.session-token 值。
	SessionToken string
	// CookieHeader 是原始 Cookie 串，优先级高于 SessionToken。
	CookieHeader string
	// ExtraCookies 会与 CookieHeader 合并，用于补齐 cf_clearance 之类的辅助 Cookie。
	ExtraCookies map[string]string

	// Profile 是支付档案键（ideal / upi / pix / twint / kakao_pay / blik / momo / gcash）。
	Profile string
	// Country / Currency / Lang / Timezone 为空时由支付档案补齐。
	Country  string
	Currency string
	Lang     string
	Timezone string

	// BillingName / BillingEmail / BillingPostalCode 填进 Stripe customer 与快照。
	BillingName       string
	BillingEmail      string
	BillingPostalCode string
	BillingLine1      string
	BillingCity       string
	// BillingCountry / BillingState 是账单地址的国家与州/省，与结账区域 Country
	// 相互独立：PH 价 + US-OR 免税地址就是 Country=PH、BillingCountry=US 的组合。
	// 留空时回落到 Country。
	BillingCountry string
	BillingState   string

	// CardNumber / CardExpMonth / CardExpYear / CardCVC / CardHolder 是卡直付
	// （StripePMType=card）要的支付要素，明文只存在内存里，不落日志、不进结果 JSON。
	CardNumber   string
	CardExpMonth int
	CardExpYear  int
	CardCVC      string
	CardHolder   string
	// CardRef / CardLast4 只用于审计：卡库 ID 与后四位，方便把结果写回卡池。
	CardRef   string
	CardLast4 string
	// ExpectedAmount > 0 时，税务快照的 amount_total 必须完全相等才允许 confirm；
	// 0 表示不校验（只打印快照金额）。
	ExpectedAmount int64

	PlanName       string
	EntryPoint     string
	CheckoutUIMode string

	OAIBaseURL    string
	StripeBaseURL string
	Referer       string
	UserAgent     string

	Proxy          string
	ProxyPool      []string
	ProxyStatePath string
	ProxyCooldown  time.Duration

	Timeout      time.Duration
	PollTimeout  time.Duration
	PollInterval time.Duration
	Retries      int

	DryRun  bool
	Verbose bool
	// Steps 是端点 / 字段覆盖表，键为上面那组步骤常量。
	Steps map[string]StepOverride
	// Logf 是可选的调试输出，调用方负责把内容落盘或打到终端。
	Logf func(format string, args ...any)

	// cookieMerged 防止配置被 normalize 多次时把额外 Cookie 重复拼接。
	cookieMerged bool
}

// StepOverride 允许按实际抓包校正某一步的端点与额外字段。
type StepOverride struct {
	Method    string            `json:"method,omitempty"`
	Path      string            `json:"path,omitempty"`
	Enabled   *bool             `json:"enabled,omitempty"`
	Optional  *bool             `json:"optional,omitempty"`
	Headers   map[string]string `json:"headers,omitempty"`
	ExtraForm map[string]string `json:"extra_form,omitempty"`
	ExtraJSON map[string]any    `json:"extra_json,omitempty"`
}

// resolve 返回本次生效的支付档案，同时补齐国家 / 币种 / 语言 / 时区。
func (c *Config) resolve() (Profile, error) {
	profile, ok := LookupProfile(c.Profile)
	if !ok {
		if c.Profile != "" {
			return Profile{}, fmt.Errorf("未知支付档案 %q，可用：%s", c.Profile, strings.Join(ProfileKeys(), ", "))
		}
		profile = DefaultProfile()
	}
	if c.Country != "" {
		if byCountry, ok := ProfileByCountry(c.Country); ok && c.Profile == "" {
			profile = byCountry
		}
	}
	if c.Country == "" {
		c.Country = profile.Country
	}
	if c.Currency == "" {
		c.Currency = profile.Currency
	}
	if c.Lang == "" {
		c.Lang = profile.Lang
	}
	if c.Timezone == "" {
		c.Timezone = profile.Timezone
	}
	c.Country = strings.ToUpper(strings.TrimSpace(c.Country))
	c.Currency = strings.ToUpper(strings.TrimSpace(c.Currency))
	return profile, nil
}

// Normalize 补齐默认值并合并步骤覆盖表。重复调用是幂等的。
func (c *Config) Normalize() error {
	if c.PlanName == "" {
		c.PlanName = defaultPlanName
	}
	if c.EntryPoint == "" {
		c.EntryPoint = defaultEntryPoint
	}
	if c.CheckoutUIMode == "" {
		c.CheckoutUIMode = defaultUIMode
	}
	c.OAIBaseURL = strings.TrimRight(strings.TrimSpace(c.OAIBaseURL), "/")
	if c.OAIBaseURL == "" {
		c.OAIBaseURL = defaultOAIBaseURL
	}
	c.StripeBaseURL = strings.TrimRight(strings.TrimSpace(c.StripeBaseURL), "/")
	if c.StripeBaseURL == "" {
		c.StripeBaseURL = defaultStripeBaseURL
	}
	if c.Referer == "" {
		c.Referer = c.OAIBaseURL + "/"
	}
	if c.UserAgent == "" {
		c.UserAgent = defaultUserAgent
	}
	if c.Timeout <= 0 {
		c.Timeout = DefaultTimeout
	}
	if c.PollTimeout <= 0 {
		c.PollTimeout = DefaultPollTimeout
	}
	if c.PollInterval <= 0 {
		c.PollInterval = DefaultPollInterval
	}
	if c.Retries < 0 {
		c.Retries = 0
	}
	if c.CardHolder != "" && c.BillingName == "" {
		c.BillingName = c.CardHolder
	}
	if c.ProxyCooldown <= 0 {
		c.ProxyCooldown = 10 * time.Minute
	}
	c.Steps = mergeSteps(defaultSteps(), c.Steps)
	if c.CookieHeader == "" && c.SessionToken != "" {
		c.CookieHeader = "__Secure-next-auth.session-token=" + c.SessionToken
	}
	if c.CookieHeader != "" && len(c.ExtraCookies) > 0 && !c.cookieMerged {
		parts := make([]string, 0, len(c.ExtraCookies))
		for _, key := range sortedKeys(c.ExtraCookies) {
			parts = append(parts, key+"="+c.ExtraCookies[key])
		}
		c.CookieHeader = strings.TrimRight(c.CookieHeader, "; ") + "; " + strings.Join(parts, "; ")
		c.cookieMerged = true
	}
	for _, proxy := range append([]string{c.Proxy}, c.ProxyPool...) {
		if proxy == "" {
			continue
		}
		if _, err := url.Parse(proxy); err != nil {
			return fmt.Errorf("代理地址 %q 无法解析: %w", proxy, err)
		}
	}
	return nil
}

// addressCountry 是账单地址国家：卡直付与免税地址场景通常与结账区域不同。
func (c *Config) addressCountry() string {
	if c.BillingCountry != "" {
		return strings.ToUpper(strings.TrimSpace(c.BillingCountry))
	}
	return c.Country
}

func (c *Config) logf(format string, args ...any) {
	if c.Logf == nil {
		return
	}
	c.Logf(format, args...)
}

// defaultSteps 给出按 2026-07/08 HAR 复原的默认端点。Path 支持 {session_id} 占位，
// 也可整体写成绝对 URL；Optional 的步骤在 404 / 405 时会记警告而不中断链路，
// 因为不同时间段的 OpenAI 快照接口路径确实变过，硬卡死会让整条链无法排障。
func defaultSteps() map[string]StepOverride {
	yes, no := boolPtr(true), boolPtr(false)
	return map[string]StepOverride{
		StepSession:             {Method: http.MethodGet, Path: "/api/auth/session", Enabled: yes, Optional: no},
		StepCreateCheckout:      {Method: http.MethodPost, Path: "/backend-api/payments/checkout", Enabled: yes, Optional: no},
		StepInit:                {Method: http.MethodPost, Path: "/v1/payment_pages/{session_id}/init", Enabled: yes, Optional: no},
		StepOAITaxes:            {Method: http.MethodPost, Path: "/backend-api/payments/checkout/{session_id}/taxes", Enabled: yes, Optional: yes},
		StepStripeTaxRegion:     {Method: http.MethodPost, Path: "/v1/payment_pages/{session_id}/update_tax_region", Enabled: yes, Optional: yes},
		StepStripeCustomer:      {Method: http.MethodPost, Path: "/v1/payment_pages/{session_id}/customer", Enabled: yes, Optional: yes},
		StepOAISnapshot:         {Method: http.MethodPost, Path: "/backend-api/payments/checkout/{session_id}/snapshot", Enabled: yes, Optional: yes},
		StepPreConfirm:          {Method: http.MethodPost, Path: "/v1/payment_pages/{session_id}/pre_confirm", Enabled: yes, Optional: no},
		StepCreatePaymentMethod: {Method: http.MethodPost, Path: "/v1/payment_methods", Enabled: yes, Optional: no},
		StepConfirm:             {Method: http.MethodPost, Path: "/v1/payment_pages/{session_id}/confirm", Enabled: yes, Optional: no},
		StepApprove:             {Method: http.MethodPost, Path: "/v1/payment_pages/{session_id}/approve", Enabled: yes, Optional: yes},
		StepRetrieve:            {Method: http.MethodGet, Path: "/v1/payment_pages/{session_id}", Enabled: yes, Optional: no},
	}
}

// stripeStep 标记走 api.stripe.com 的步骤，用于挑 base URL 与默认头。
var stripeStep = map[string]bool{
	StepInit:                true,
	StepStripeTaxRegion:     true,
	StepStripeCustomer:      true,
	StepPreConfirm:          true,
	StepCreatePaymentMethod: true,
	StepConfirm:             true,
	StepApprove:             true,
	StepRetrieve:            true,
}

func mergeSteps(base, override map[string]StepOverride) map[string]StepOverride {
	out := make(map[string]StepOverride, len(base))
	for name, step := range base {
		out[name] = step
	}
	for name, step := range override {
		current, exists := out[name]
		if !exists {
			out[name] = step
			continue
		}
		if step.Method != "" {
			current.Method = step.Method
		}
		if step.Path != "" {
			current.Path = step.Path
		}
		if step.Enabled != nil {
			current.Enabled = step.Enabled
		}
		if step.Optional != nil {
			current.Optional = step.Optional
		}
		if len(step.Headers) > 0 {
			merged := map[string]string{}
			for key, value := range current.Headers {
				merged[key] = value
			}
			for key, value := range step.Headers {
				merged[key] = value
			}
			current.Headers = merged
		}
		if len(step.ExtraForm) > 0 {
			merged := map[string]string{}
			for key, value := range current.ExtraForm {
				merged[key] = value
			}
			for key, value := range step.ExtraForm {
				merged[key] = value
			}
			current.ExtraForm = merged
		}
		if len(step.ExtraJSON) > 0 {
			merged := map[string]any{}
			for key, value := range current.ExtraJSON {
				merged[key] = value
			}
			for key, value := range step.ExtraJSON {
				merged[key] = value
			}
			current.ExtraJSON = merged
		}
		out[name] = current
	}
	return out
}

// LoadStepsFile 读取端点覆盖表，格式为 {"init": {"path": "..."}, ...}。
func LoadStepsFile(path string) (map[string]StepOverride, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取步骤覆盖表 %s: %w", path, err)
	}
	steps := map[string]StepOverride{}
	if err := json.Unmarshal(raw, &steps); err != nil {
		return nil, fmt.Errorf("解析步骤覆盖表 %s: %w", path, err)
	}
	return steps, nil
}

func (c *Config) stepEnabled(name string) bool {
	step, ok := c.Steps[name]
	if !ok {
		return false
	}
	return step.Enabled == nil || *step.Enabled
}

func (c *Config) stepOptional(name string) bool {
	step, ok := c.Steps[name]
	if !ok {
		return false
	}
	return step.Optional != nil && *step.Optional
}

func (c *Config) stepHeaders(name string) map[string]string {
	return c.Steps[name].Headers
}

func boolPtr(value bool) *bool { return &value }

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	for i := 1; i < len(keys); i++ {
		for j := i; j > 0 && keys[j] < keys[j-1]; j-- {
			keys[j], keys[j-1] = keys[j-1], keys[j]
		}
	}
	return keys
}
