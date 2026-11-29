package cardpoolapp

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/Fakaka/internal/paylink"
)

var (
	// ErrPayCredentials 表示没有可用的登录态（Cookie 或 accessToken）。
	ErrPayCredentials = errors.New("cardpool: 卡直付需要 ChatGPT 登录态（Cookie 或 accessToken）")
	// ErrProxyUnavailable 表示出口池里没有可用代理，本次不消耗卡。
	ErrProxyUnavailable = errors.New("cardpool: 出口池暂无可用代理")
	// ErrPayInvalid 表示入参或卡要素有问题（卡过期、档案不对等）。
	ErrPayInvalid = errors.New("cardpool: 直付参数不合法")
)

// paylinkBaseURLs 只给本地演练与测试注入伪后端用，生产留 nil 走官方域名。
type paylinkBaseURLs struct {
	oai    string
	stripe string
}

// DefaultPHCardAmount 是 PH 区 ChatGPT Plus 的税后金额（₱982.14，最小单位 98214）。
// 后台手工直付不传金额时用它作断言，价格一变就弃单，不会扣错金额。
const DefaultPHCardAmount int64 = 98214

// payTimeout 是单次直付的上限：12 步链路 + 3DS 等待，超过就认为卡住了。
const payTimeout = 90 * time.Second

// leaseTTL 是卡租约时长：略长于 payTimeout，保证任务跑完之前租约不会先过期。
const leaseTTL = payTimeout + 30*time.Second

// newLeaseOwner 生成租约属主 token（同一次任务内唯一，避免误释放别人的租约）。
func newLeaseOwner() string {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("lease-%d", time.Now().UnixNano())
	}
	return "lease-" + hex.EncodeToString(buf)
}

// PayRequest 是一次后台手工直付的入参。Cookie / AccessToken 只在本次调用里存在，
// 不落库、不写日志；Proxy 留空时取环境变量 PAYLINK_PROXY。
type PayRequest struct {
	CardID         string
	Cookie         string
	AccessToken    string
	ExpectedAmount int64
	Proxy          string
}

// PayResult 是直付结果摘要，字段刻意精简：不含卡号、不含 Cookie、不含原始报文。
type PayResult struct {
	OK              bool   `json:"ok"`
	Status          string `json:"status,omitempty"`
	FailureCode     string `json:"failure_code,omitempty"`
	CardRef         string `json:"card_ref"`
	CardLast4       string `json:"card_last4"`
	Amount          int64  `json:"amount"`
	AmountDisplay   string `json:"amount_display"`
	Paylink         string `json:"paylink,omitempty"`
	PaymentMethodID string `json:"payment_method_id,omitempty"`
	CheckoutID      string `json:"checkout_session_id,omitempty"`
	DurationMS      int64  `json:"duration_ms"`
	Error           string `json:"error,omitempty"`
}

// PayWithCard 用卡库里的一张卡跑完 12 步卡直付，并把结果写回卡池（成功→succeeded，
// 3DS→authentication_required，被拒→对应 decline 码）。卡库读写走同一把锁，
// 后台连续点两次也只会串行执行。
func (s *Service) PayWithCard(ctx context.Context, req PayRequest) (PayResult, error) {
	if err := requirePayCredentials(req); err != nil {
		return PayResult{}, err
	}
	store, err := s.handle()
	if err != nil {
		return PayResult{}, err
	}
	owner := newLeaseOwner()
	card, err := store.Lease(strings.TrimSpace(req.CardID), owner, leaseTTL)
	if err != nil {
		return PayResult{}, err
	}
	return s.payLeased(ctx, store, card, req, owner)
}

// requirePayCredentials 校验登录态：没有 Cookie 也没有 accessToken 时连租约都不该占。
func requirePayCredentials(req PayRequest) error {
	if strings.TrimSpace(req.Cookie) == "" && strings.TrimSpace(req.AccessToken) == "" {
		return ErrPayCredentials
	}
	return nil
}

// PayNextCard 租一张可用卡并跑完直付，供兑换链路使用（调用方不需要知道卡号）。
func (s *Service) PayNextCard(ctx context.Context, req PayRequest) (PayResult, error) {
	if err := requirePayCredentials(req); err != nil {
		return PayResult{}, err
	}
	store, err := s.handle()
	if err != nil {
		return PayResult{}, err
	}
	owner := newLeaseOwner()
	card, err := store.LeaseNext(owner, leaseTTL)
	if err != nil {
		return PayResult{}, fmt.Errorf("%w：%v", ErrNoCardAvailable, err)
	}
	return s.payLeased(ctx, store, card, req, owner)
}

// payLeased 在租约保护下跑一次卡直付：无论成功失败都会释放租约，结果照旧回写卡池。
func (s *Service) payLeased(ctx context.Context, store CardRepository, card paylink.CardView, req PayRequest, owner string) (PayResult, error) {
	defer func() { _ = store.ReleaseIfOwner(card.ID, owner) }()

	// Reveal 会记一条审计事件：每跑一次直付，卡库都能看出「这张卡被谁用过」。
	reveal, err := store.Reveal(card.ID)
	if err != nil {
		return PayResult{}, err
	}

	amount := req.ExpectedAmount
	if amount <= 0 {
		amount = DefaultPHCardAmount
	}

	lease, err := s.leaseProxy(owner, req)
	if err != nil {
		return PayResult{}, err
	}
	defer s.proxies.Release(lease)

	cfg := &paylink.Config{
		Profile:           "ph_card",
		CookieHeader:      strings.TrimSpace(req.Cookie),
		AccessToken:       strings.TrimSpace(req.AccessToken),
		CardNumber:        reveal.Number,
		CardExpMonth:      reveal.ExpMonth,
		CardExpYear:       reveal.ExpYear,
		CardCVC:           reveal.CVC,
		CardHolder:        reveal.Holder,
		CardRef:           reveal.ID,
		BillingName:       reveal.Holder,
		BillingCountry:    reveal.Billing.Country,
		BillingState:      reveal.Billing.State,
		BillingPostalCode: reveal.Billing.PostalCode,
		BillingLine1:      reveal.Billing.Line1,
		BillingCity:       reveal.Billing.City,
		BillingEmail:      reveal.Billing.Email,
		ExpectedAmount:    amount,
		Proxy:             lease.DSN,
		Timeout:           paylink.DefaultTimeout,
		Retries:           paylink.DefaultRetries,
	}

	if s.baseURLs != nil {
		cfg.OAIBaseURL = s.baseURLs.oai
		cfg.StripeBaseURL = s.baseURLs.stripe
	}

	// 外部 HTTP 请求绝不在任何事务里：这里本来就没有事务，显式记一笔是为了后来者。
	payCtx, cancel := context.WithTimeout(ctx, payTimeout)
	defer cancel()
	extractor, err := paylink.NewExtractor(cfg, nil)
	if err != nil {
		return PayResult{}, fmt.Errorf("%w: %v", ErrPayInvalid, err)
	}
	defer extractor.Close()

	result, runErr := extractor.Run(payCtx)
	if result == nil {
		return PayResult{}, ErrPayInvalid
	}
	s.recordOutcome(store, result)

	summary := PayResult{
		OK:              result.OK,
		Status:          result.Status,
		FailureCode:     result.FailureCode,
		CardRef:         result.CardRef,
		CardLast4:       result.CardLast4,
		Amount:          result.ExpectedAmount,
		AmountDisplay:   result.AmountDisplay,
		Paylink:         result.Paylink,
		PaymentMethodID: result.PaymentMethodID,
		CheckoutID:      result.CheckoutSessionID,
		DurationMS:      result.DurationMS,
	}
	if runErr != nil {
		summary.Error = paylink.Redact(runErr.Error())
	}
	// 出口只要跑完链路就算可用：金额/通道问题不是代理的锅。
	s.proxies.Report(lease, proxySucceeded(result, runErr))
	return summary, nil
}

// proxySucceeded 判断这次失败该不该算在代理头上：只有"发不出请求"（传输层错误）
// 才降级代理；Stripe/OpenAI 已经回了 HTTP 错误说明出口是通的。
func proxySucceeded(result *paylink.Result, runErr error) bool {
	if result == nil {
		return false
	}
	if result.OK || result.FailureCode == paylink.FailurePriceMismatch ||
		result.FailureCode == paylink.FailureChannelClosed ||
		result.FailureCode == paylink.FailureAuthenticationRequired {
		return true
	}
	var httpErr *paylink.HTTPError
	return errors.As(runErr, &httpErr)
}

// leaseProxy 选出口：显式 -proxy 优先；否则从池里租一条；未配置池时回落到
// PAYLINK_PROXY 环境变量（兼容旧部署）。池配置了但没可用代理时直接报错，
// 不会静默直连把卡打死。
func (s *Service) leaseProxy(owner string, req PayRequest) (*ProxyLease, error) {
	if explicit := strings.TrimSpace(req.Proxy); explicit != "" {
		return NewLegacyLease(explicit), nil
	}
	if s.proxies != nil {
		lease, err := s.proxies.Lease(owner)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrProxyUnavailable, err)
		}
		return lease, nil
	}
	return NewLegacyLease(os.Getenv("PAYLINK_PROXY")), nil
}

// recordOutcome 把结果写回卡池；金额断言失败 / 通道未开放不是卡的问题，不回写。
func (s *Service) recordOutcome(store CardRepository, result *paylink.Result) {
	if store == nil || result == nil || strings.TrimSpace(result.CardRef) == "" {
		return
	}
	code := result.FailureCode
	if result.OK {
		code = paylink.FailureSucceeded
	}
	switch code {
	case "", paylink.FailurePriceMismatch, paylink.FailureChannelClosed:
		return
	}
	threeDS := ""
	switch code {
	case paylink.FailureSucceeded:
		threeDS = paylink.ThreeDSNone
	case paylink.FailureAuthenticationRequired:
		threeDS = paylink.ThreeDSRequired
	}
	note := fmt.Sprintf("admin pay profile=%s status=%s amount=%d", result.Profile, result.Status, result.ExpectedAmount)
	_, _ = store.RecordResult(result.CardRef, code, threeDS, note)
}
