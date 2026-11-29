package cardpoolapp

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	cardpooldomain "github.com/Fakaka/internal/modules/cardpool/domain"
	"github.com/Fakaka/internal/paylink"
)

var (
	// ErrCodeInvalid 表示兑换码不存在、已用或已被占用。
	ErrCodeInvalid = errors.New("cardpool: 兑换码不存在或已失效")
	// ErrNoCardAvailable 表示卡池里没有可用卡，本次不消耗兑换码。
	ErrNoCardAvailable = errors.New("cardpool: 卡池暂无可用卡，请稍后重试")
	// ErrChargeCodeInsufficient 表示兑换码库存不足，无法交付这一单。
	ErrChargeCodeInsufficient = cardpooldomain.ErrChargeCodeInsufficient
)

// ChargeCodeRepository 是兑换码的持久化端口。
type ChargeCodeRepository interface {
	Create(codes []*cardpooldomain.ChargeCode) error
	Claim(hash string, now time.Time, maxAttempts int) (*cardpooldomain.ChargeCode, error)
	Finalize(id uint, status, cardRef, note string, now time.Time) error
	List(page, pageSize int) ([]*cardpooldomain.ChargeCode, int64, error)
	VoidCode(id uint, now time.Time) error
	ReserveForOrder(orderID, orderItemID uint, count int, now time.Time) ([]*cardpooldomain.ChargeCode, error)
	ListReservedByOrderItem(orderID, orderItemID uint) ([]*cardpooldomain.ChargeCode, error)
	ReleaseOrderReservations(orderID uint, now time.Time) error
	VoidOrderReservations(orderID uint, now time.Time) error
}

// OrderStatusReader 让兑换时能确认「这张码所属订单没有退款/取消」。
type OrderStatusReader interface {
	OrderStatus(orderID uint) (string, error)
}

// CardPayer 是自动充值要用的卡池能力：租一张可用卡并直付，调用方不需要知道卡号。
type CardPayer interface {
	PayNextCard(ctx context.Context, req PayRequest) (PayResult, error)
}

// ChargeCodeService 负责发码与兑换：一次兑换 = 一次卡直付。
type ChargeCodeService struct {
	repo   ChargeCodeRepository
	cards  CardPayer
	cipher func() (*paylink.CardCipher, error)
	orders OrderStatusReader
	now    func() time.Time
}

// NewChargeCodeService 装配兑换码用例层。cipher 用于兑换码明文的加解密。
func NewChargeCodeService(repo ChargeCodeRepository, cards CardPayer, cipher func() (*paylink.CardCipher, error)) *ChargeCodeService {
	return &ChargeCodeService{repo: repo, cards: cards, cipher: cipher, now: time.Now}
}

// SetOrderStatusReader 注入订单状态读取能力（兑换前校验订单未被退款）。
func (s *ChargeCodeService) SetOrderStatusReader(reader OrderStatusReader) { s.orders = reader }

// IssueResult 是发码结果：明文码只在这里出现一次。
type IssueResult struct {
	Product string   `json:"product"`
	Codes   []string `json:"codes"`
}

// Issue 生成 count 个一次性兑换码并落库（仅存哈希）。
func (s *ChargeCodeService) Issue(count int, product, note string) (IssueResult, error) {
	if count <= 0 || count > cardpooldomain.MaxChargeCodeIssueBatch {
		return IssueResult{}, fmt.Errorf("%w: 发码数量需在 1–%d 之间", ErrPayInvalid, cardpooldomain.MaxChargeCodeIssueBatch)
	}
	if strings.TrimSpace(product) == "" {
		product = cardpooldomain.ProductChatGPTPlusPH
	}
	cipher, err := s.cipher()
	if err != nil {
		return IssueResult{}, err
	}
	now := s.now()
	plain := make([]string, 0, count)
	codes := make([]*cardpooldomain.ChargeCode, 0, count)
	for i := 0; i < count; i++ {
		code, err := newChargeCode()
		if err != nil {
			return IssueResult{}, err
		}
		sealed, err := cipher.Seal(code)
		if err != nil {
			return IssueResult{}, err
		}
		plain = append(plain, code)
		codes = append(codes, &cardpooldomain.ChargeCode{
			CodeHash:   hashChargeCode(code),
			CodeCipher: sealed,
			CodeMask:   cardpooldomain.MaskChargeCode(code),
			Product:    product,
			Status:     cardpooldomain.ChargeCodeUnused,
			Note:       strings.TrimSpace(note),
			CreatedAt:  now,
			UpdatedAt:  now,
		})
	}
	if err := s.repo.Create(codes); err != nil {
		return IssueResult{}, err
	}
	return IssueResult{Product: product, Codes: plain}, nil
}

// RedeemRequest 是用户兑换时提交的内容。Session 可以是 session-token Cookie 串，
// 也可以是 eyJ 开头的 accessToken；只在本次调用里用掉，不落库。
type RedeemRequest struct {
	Code    string
	Session string
}

// RedeemResult 是兑换结果摘要，不含卡号、不含登录态。
type RedeemResult struct {
	OK            bool   `json:"ok"`
	Status        string `json:"status,omitempty"`
	FailureCode   string `json:"failure_code,omitempty"`
	CardLast4     string `json:"card_last4,omitempty"`
	AmountDisplay string `json:"amount_display,omitempty"`
}

// Redeem 校验兑换码 → 选一张可用卡 → 跑卡直付 → 按结果决定是否消耗兑换码。
//
// 兑换码只有在扣款成功时才转 used；被拒 / 3DS / 通道关闭都不消耗，用户可重试
// （同一码最多 MaxChargeCodeAttempts 次，防刷）。卡池空时不消耗，直接提示稍后再试。
func (s *ChargeCodeService) Redeem(ctx context.Context, req RedeemRequest) (RedeemResult, error) {
	canonical := canonicalChargeCode(req.Code)
	if len(canonical) < 12 {
		return RedeemResult{}, ErrCodeInvalid
	}
	if strings.TrimSpace(req.Session) == "" {
		return RedeemResult{}, ErrPayCredentials
	}

	claim, err := s.repo.Claim(hashChargeCode(canonical), s.now(), cardpooldomain.MaxChargeCodeAttempts)
	if err != nil {
		return RedeemResult{}, err
	}
	if claim == nil {
		return RedeemResult{}, ErrCodeInvalid
	}
	if claim.ReservedOrderID != nil && s.orders != nil {
		status, err := s.orders.OrderStatus(*claim.ReservedOrderID)
		if err != nil {
			s.finalize(claim, cardpooldomain.ChargeCodeReserved, "", "订单状态读取失败")
			return RedeemResult{}, err
		}
		if !orderAllowsRedeem(status) {
			s.finalize(claim, cardpooldomain.ChargeCodeFailed, "", "订单已退款或取消")
			return RedeemResult{}, ErrCodeInvalid
		}
	}

	pay, payErr := s.cards.PayNextCard(ctx, buildRedeemPayment(req.Session))
	if payErr != nil {
		s.finalize(claim, cardpooldomain.ChargeCodeUnused, "", "直付未执行："+truncateNote(payErr.Error()))
		return RedeemResult{}, payErr
	}

	result := RedeemResult{
		OK:            pay.OK,
		Status:        pay.Status,
		FailureCode:   pay.FailureCode,
		CardLast4:     pay.CardLast4,
		AmountDisplay: pay.AmountDisplay,
	}
	switch pay.FailureCode {
	case paylink.FailureSucceeded:
		s.finalize(claim, cardpooldomain.ChargeCodeUsed, pay.CardRef, "直付成功")
	case paylink.FailurePriceMismatch, paylink.FailureChannelClosed:
		s.finalize(claim, cardpooldomain.ChargeCodeUnused, pay.CardRef, "区域或价格不符，未消耗")
	default:
		// 被拒 / 3DS / 余额不足：不消耗兑换码，用户可换一张卡重试。
		s.finalize(claim, cardpooldomain.ChargeCodeUnused, pay.CardRef, "直付失败："+truncateNote(pay.FailureCode))
	}
	return result, nil
}

// ReserveForOrder 为订单项预留兑换码并返回明文（幂等：已预留的会直接返回同一批）。
func (s *ChargeCodeService) ReserveForOrder(orderID, orderItemID uint, quantity int) ([]string, error) {
	if quantity <= 0 {
		return nil, nil
	}
	existing, err := s.repo.ListReservedByOrderItem(orderID, orderItemID)
	if err != nil {
		return nil, err
	}
	codes := existing
	if len(codes) < quantity {
		reserved, err := s.repo.ReserveForOrder(orderID, orderItemID, quantity-len(codes), s.now())
		if err != nil {
			return nil, err
		}
		codes = append(codes, reserved...)
	}
	cipher, err := s.cipher()
	if err != nil {
		return nil, err
	}
	plain := make([]string, 0, len(codes))
	for _, code := range codes {
		decoded, err := cipher.Open(code.CodeCipher)
		if err != nil {
			return nil, err
		}
		plain = append(plain, decoded)
	}
	return plain, nil
}

// ReleaseForOrder 回滚某订单的预留（交付失败时把码退回库存）。
func (s *ChargeCodeService) ReleaseForOrder(orderID uint) error {
	return s.repo.ReleaseOrderReservations(orderID, s.now())
}

// VoidByOrder 作废某订单预留但未兑换的码（退款后禁止再兑换）。
func (s *ChargeCodeService) VoidByOrder(orderID uint) error {
	return s.repo.VoidOrderReservations(orderID, s.now())
}

// Void 单张作废（运营应急：码泄露、发错）。
func (s *ChargeCodeService) Void(id uint) error {
	if id == 0 {
		return ErrPayInvalid
	}
	return s.repo.VoidCode(id, s.now())
}

// List 兑换码列表（后台查看）。
func (s *ChargeCodeService) List(page, pageSize int) ([]*cardpooldomain.ChargeCode, int64, error) {
	return s.repo.List(page, pageSize)
}

func (s *ChargeCodeService) finalize(code *cardpooldomain.ChargeCode, status, cardRef, note string) {
	if code == nil {
		return
	}
	_ = s.repo.Finalize(code.ID, status, cardRef, note, s.now())
}

func buildRedeemPayment(session string) PayRequest {
	trimmed := strings.TrimSpace(session)
	req := PayRequest{}
	if strings.HasPrefix(trimmed, "eyJ") {
		req.AccessToken = trimmed
	} else {
		req.Cookie = trimmed
	}
	return req
}

// canonicalChargeCode 去掉分隔符并大写，让用户怎么粘贴都能命中同一个哈希。
func canonicalChargeCode(raw string) string {
	var builder strings.Builder
	for _, char := range strings.ToUpper(strings.TrimSpace(raw)) {
		if (char >= 'A' && char <= 'Z') || (char >= '0' && char <= '9') {
			builder.WriteRune(char)
		}
	}
	return builder.String()
}

func hashChargeCode(code string) string {
	sum := sha256.Sum256([]byte(canonicalChargeCode(code)))
	return hex.EncodeToString(sum[:])
}

// newChargeCode 生成 XXXX-XXXX-XXXX-XXXX 形式的一次性兑换码（Crockford Base32，
// 不出现 0/O/1/I 这类易混字符）。
func newChargeCode() (string, error) {
	encoding := base32.NewEncoding("0123456789ABCDEFGHJKMNPQRSTVWXYZ").WithPadding(base32.NoPadding)
	buf := make([]byte, 10)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("cardpool: 生成兑换码失败: %w", err)
	}
	raw := encoding.EncodeToString(buf) // 16 字符
	if len(raw) < 16 {
		return "", errors.New("cardpool: 兑换码长度异常")
	}
	return raw[0:4] + "-" + raw[4:8] + "-" + raw[8:12] + "-" + raw[12:16], nil
}

// orderAllowsRedeem 只允许在已付款/已完成的订单上兑换，退款或取消后码作废。
func orderAllowsRedeem(status string) bool {
	switch status {
	case "paid", "fulfilling", "delivered", "completed":
		return true
	default:
		return false
	}
}

func truncateNote(value string) string {
	value = strings.TrimSpace(value)
	if len(value) <= 120 {
		return value
	}
	return value[:120] + "…"
}
