package cardpoolapp

import (
	"context"
	"errors"
	"sort"
	"testing"
	"time"

	cardpooldomain "github.com/Fakaka/internal/modules/cardpool/domain"
	"github.com/Fakaka/internal/paylink"
)

type fakeChargeRepo struct {
	codes  map[uint]*cardpooldomain.ChargeCode
	final  map[uint]string
	nextID uint
}

func newFakeChargeRepo() *fakeChargeRepo {
	return &fakeChargeRepo{codes: map[uint]*cardpooldomain.ChargeCode{}, final: map[uint]string{}}
}

func (r *fakeChargeRepo) Create(codes []*cardpooldomain.ChargeCode) error {
	for _, code := range codes {
		r.nextID++
		code.ID = r.nextID
		copied := *code
		r.codes[code.ID] = &copied
	}
	return nil
}

func (r *fakeChargeRepo) GetByHash(hash string) (*cardpooldomain.ChargeCode, error) {
	for _, code := range r.codes {
		if code.CodeHash == hash {
			return code, nil
		}
	}
	return nil, nil
}

func (r *fakeChargeRepo) Claim(hash string, now time.Time, maxAttempts int) (*cardpooldomain.ChargeCode, error) {
	for _, code := range r.codes {
		if code.CodeHash != hash {
			continue
		}
		if (code.Status != cardpooldomain.ChargeCodeUnused && code.Status != cardpooldomain.ChargeCodeReserved) || code.Attempts >= maxAttempts {
			return nil, nil
		}
		code.Status = cardpooldomain.ChargeCodeProcessing
		code.Attempts++
		code.UpdatedAt = now
		copied := *code
		return &copied, nil
	}
	return nil, nil
}

func (r *fakeChargeRepo) Finalize(id uint, status, cardRef, note string, now time.Time) error {
	code, ok := r.codes[id]
	if !ok || code.Status != cardpooldomain.ChargeCodeProcessing {
		return errors.New("not processing")
	}
	code.Status = status
	code.Note = note
	if cardRef != "" {
		code.CardRef = cardRef
	}
	code.UpdatedAt = now
	if status == cardpooldomain.ChargeCodeUsed {
		code.UsedAt = &now
	}
	r.final[id] = status
	return nil
}

func (r *fakeChargeRepo) ReserveForOrder(orderID, orderItemID uint, count int, now time.Time) ([]*cardpooldomain.ChargeCode, error) {
	ordered := make([]*cardpooldomain.ChargeCode, 0, len(r.codes))
	for _, code := range r.codes {
		ordered = append(ordered, code)
	}
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].ID < ordered[j].ID })
	candidates := make([]*cardpooldomain.ChargeCode, 0, count)
	for _, code := range ordered {
		if len(candidates) >= count {
			break
		}
		if code.Status == cardpooldomain.ChargeCodeUnused {
			candidates = append(candidates, code)
		}
	}
	if len(candidates) < count {
		return nil, cardpooldomain.ErrChargeCodeInsufficient
	}
	for _, code := range candidates {
		code.Status = cardpooldomain.ChargeCodeReserved
		code.ReservedOrderID = &orderID
		code.ReservedOrderItemID = &orderItemID
		code.UpdatedAt = now
	}
	return candidates, nil
}

func (r *fakeChargeRepo) ListReservedByOrderItem(orderID, orderItemID uint) ([]*cardpooldomain.ChargeCode, error) {
	out := make([]*cardpooldomain.ChargeCode, 0)
	for _, code := range r.codes {
		if code.ReservedOrderID != nil && *code.ReservedOrderID == orderID &&
			code.ReservedOrderItemID != nil && *code.ReservedOrderItemID == orderItemID {
			out = append(out, code)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (r *fakeChargeRepo) VoidCode(id uint, now time.Time) error {
	code, ok := r.codes[id]
	if !ok || code.Status == cardpooldomain.ChargeCodeUsed || code.Status == cardpooldomain.ChargeCodeFailed {
		return cardpooldomain.ErrChargeCodeVoided
	}
	code.Status = cardpooldomain.ChargeCodeFailed
	code.UpdatedAt = now
	return nil
}

func (r *fakeChargeRepo) ReleaseOrderReservations(orderID uint, now time.Time) error {
	for _, code := range r.codes {
		if code.ReservedOrderID != nil && *code.ReservedOrderID == orderID && code.Status == cardpooldomain.ChargeCodeReserved {
			code.Status = cardpooldomain.ChargeCodeUnused
			code.ReservedOrderID = nil
			code.ReservedOrderItemID = nil
			code.UpdatedAt = now
		}
	}
	return nil
}

func (r *fakeChargeRepo) VoidOrderReservations(orderID uint, now time.Time) error {
	for _, code := range r.codes {
		if code.ReservedOrderID != nil && *code.ReservedOrderID == orderID && code.Status == cardpooldomain.ChargeCodeReserved {
			code.Status = cardpooldomain.ChargeCodeFailed
			code.UpdatedAt = now
		}
	}
	return nil
}

func (r *fakeChargeRepo) List(page, pageSize int) ([]*cardpooldomain.ChargeCode, int64, error) {
	out := make([]*cardpooldomain.ChargeCode, 0, len(r.codes))
	for _, code := range r.codes {
		out = append(out, code)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, int64(len(out)), nil
}

type fakeCardPayer struct {
	pay    PayResult
	payErr error
	reqs   []PayRequest
}

func (f *fakeCardPayer) PayNextCard(_ context.Context, req PayRequest) (PayResult, error) {
	f.reqs = append(f.reqs, req)
	return f.pay, f.payErr
}

func testChargeCipher() func() (*paylink.CardCipher, error) {
	key := make([]byte, 32)
	for index := range key {
		key[index] = byte(index + 1)
	}
	return func() (*paylink.CardCipher, error) { return paylink.NewCardCipher(key) }
}

func newChargeService(t *testing.T, payer *fakeCardPayer) (*ChargeCodeService, *fakeChargeRepo) {
	t.Helper()
	repo := newFakeChargeRepo()
	service := NewChargeCodeService(repo, payer, testChargeCipher())
	service.now = func() time.Time { return time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC) }
	return service, repo
}

func issueOne(t *testing.T, service *ChargeCodeService) string {
	t.Helper()
	result, err := service.Issue(1, cardpooldomain.ProductChatGPTPlusPH, "测试")
	if err != nil {
		t.Fatalf("发码: %v", err)
	}
	if len(result.Codes) != 1 {
		t.Fatalf("发码数量 = %d", len(result.Codes))
	}
	return result.Codes[0]
}

func TestIssueStoresHashOnly(t *testing.T) {
	service, repo := newChargeService(t, &fakeCardPayer{})
	result, err := service.Issue(2, "", "seed")
	if err != nil {
		t.Fatalf("发码: %v", err)
	}
	if len(result.Codes) != 2 {
		t.Fatalf("结果 = %+v", result)
	}
	if result.Product != cardpooldomain.ProductChatGPTPlusPH {
		t.Fatalf("商品 = %q", result.Product)
	}
	for _, code := range result.Codes {
		if len(code) != 19 || code[4] != '-' {
			t.Fatalf("码格式 = %q", code)
		}
	}
	for _, stored := range repo.codes {
		if stored.CodeHash == "" || len(stored.CodeHash) != 64 {
			t.Fatalf("未存 SHA-256 哈希: %+v", stored)
		}
		if stored.Status != cardpooldomain.ChargeCodeUnused {
			t.Fatalf("初始状态 = %q", stored.Status)
		}
		for _, plain := range result.Codes {
			if stored.CodeHash == plain {
				t.Fatal("库里存了明文码")
			}
		}
	}
	if _, err := service.Issue(0, "", ""); err == nil {
		t.Fatal("0 张应报错")
	}
}

func TestRedeemSucceededConsumesCode(t *testing.T) {
	payer := &fakeCardPayer{
		pay: PayResult{OK: true, Status: "succeeded", FailureCode: paylink.FailureSucceeded, AmountDisplay: "PHP 982.14", CardLast4: "4242", CardRef: "card_1"},
	}
	service, repo := newChargeService(t, payer)
	code := issueOne(t, service)

	result, err := service.Redeem(context.Background(), RedeemRequest{
		Code:    " " + code + " ",
		Session: "__Secure-next-auth.session-token=abc",
	})
	if err != nil {
		t.Fatalf("兑换: %v", err)
	}
	if !result.OK || result.FailureCode != paylink.FailureSucceeded {
		t.Fatalf("结果 = %+v", result)
	}
	if len(payer.reqs) != 1 {
		t.Fatalf("直付请求 = %+v", payer.reqs)
	}
	if payer.reqs[0].Cookie == "" || payer.reqs[0].AccessToken != "" {
		t.Fatalf("session 应作为 cookie 传入: %+v", payer.reqs[0])
	}
	for _, stored := range repo.codes {
		if stored.Status != cardpooldomain.ChargeCodeUsed || stored.UsedAt == nil {
			t.Fatalf("成功应消耗兑换码: %+v", stored)
		}
	}
	if _, err := service.Redeem(context.Background(), RedeemRequest{Code: code, Session: "x"}); !errors.Is(err, ErrCodeInvalid) {
		t.Fatalf("重复兑换错误 = %v", err)
	}
}

func TestRedeemAcceptsAccessToken(t *testing.T) {
	payer := &fakeCardPayer{pay: PayResult{OK: true, FailureCode: paylink.FailureSucceeded, CardRef: "card_1"}}
	service, _ := newChargeService(t, payer)
	code := issueOne(t, service)
	if _, err := service.Redeem(context.Background(), RedeemRequest{Code: code, Session: "eyJhbGciOiJSUzI1NiJ9.eyJzdWIiOiJ0In0.c2ln"}); err != nil {
		t.Fatalf("兑换: %v", err)
	}
	if payer.reqs[0].AccessToken == "" || payer.reqs[0].Cookie != "" {
		t.Fatalf("eyJ 开头应作为 accessToken: %+v", payer.reqs[0])
	}
}

func TestRedeemThreeDSKeepsCodeUnused(t *testing.T) {
	payer := &fakeCardPayer{pay: PayResult{OK: false, Status: "requires_action", FailureCode: paylink.FailureAuthenticationRequired, CardRef: "card_1"}}
	service, repo := newChargeService(t, payer)
	code := issueOne(t, service)
	result, err := service.Redeem(context.Background(), RedeemRequest{Code: code, Session: "cookie"})
	if err != nil {
		t.Fatalf("兑换: %v", err)
	}
	if result.OK || result.FailureCode != paylink.FailureAuthenticationRequired {
		t.Fatalf("结果 = %+v", result)
	}
	if result.FailureCode != paylink.FailureAuthenticationRequired {
		t.Fatalf("失败码 = %q", result.FailureCode)
	}
	for _, stored := range repo.codes {
		if stored.Status != cardpooldomain.ChargeCodeUnused || stored.Attempts != 1 {
			t.Fatalf("3DS 不该消耗码: %+v", stored)
		}
	}
}

func TestRedeemNoCardKeepsCodeUnused(t *testing.T) {
	payer := &fakeCardPayer{payErr: errors.Join(ErrNoCardAvailable, errors.New("卡库里没有可用卡"))}
	service, repo := newChargeService(t, payer)
	code := issueOne(t, service)
	if _, err := service.Redeem(context.Background(), RedeemRequest{Code: code, Session: "cookie"}); !errors.Is(err, ErrNoCardAvailable) {
		t.Fatalf("错误 = %v", err)
	}
	for _, stored := range repo.codes {
		if stored.Status != cardpooldomain.ChargeCodeUnused {
			t.Fatalf("卡池空不该消耗码: %+v", stored)
		}
	}
}

func TestRedeemBlocksAfterMaxAttempts(t *testing.T) {
	payer := &fakeCardPayer{pay: PayResult{OK: false, FailureCode: paylink.FailureCardDeclined, CardRef: "card_1"}}
	service, _ := newChargeService(t, payer)
	code := issueOne(t, service)
	for i := 0; i < cardpooldomain.MaxChargeCodeAttempts; i++ {
		if _, err := service.Redeem(context.Background(), RedeemRequest{Code: code, Session: "cookie"}); err != nil {
			t.Fatalf("第 %d 次兑换: %v", i+1, err)
		}
	}
	if _, err := service.Redeem(context.Background(), RedeemRequest{Code: code, Session: "cookie"}); !errors.Is(err, ErrCodeInvalid) {
		t.Fatalf("超限后错误 = %v", err)
	}
}

type fakeOrderStatus struct {
	status string
	err    error
}

func (f fakeOrderStatus) OrderStatus(uint) (string, error) { return f.status, f.err }

func TestReserveForOrderIsIdempotent(t *testing.T) {
	service, repo := newChargeService(t, &fakeCardPayer{})
	if result, err := service.Issue(3, "", "seed"); err != nil || len(result.Codes) != 3 {
		t.Fatalf("发码: %v %+v", err, result)
	}

	first, err := service.ReserveForOrder(1001, 11, 2)
	if err != nil {
		t.Fatalf("预留: %v", err)
	}
	if len(first) != 2 {
		t.Fatalf("预留数量 = %d", len(first))
	}
	again, err := service.ReserveForOrder(1001, 11, 2)
	if err != nil {
		t.Fatalf("重复预留: %v", err)
	}
	if len(again) != 2 || again[0] != first[0] || again[1] != first[1] {
		t.Fatalf("重复预留应返回同一批: %v vs %v", again, first)
	}
	reserved := 0
	for _, code := range repo.codes {
		if code.Status == cardpooldomain.ChargeCodeReserved && code.CodeCipher != "" {
			reserved++
		}
	}
	if reserved != 2 {
		t.Fatalf("reserved 数量 = %d", reserved)
	}
	if _, err := service.ReserveForOrder(1002, 22, 5); !errors.Is(err, cardpooldomain.ErrChargeCodeInsufficient) {
		t.Fatalf("超量预留错误 = %v", err)
	}
	if err := service.ReleaseForOrder(1001); err != nil {
		t.Fatalf("回滚: %v", err)
	}
	unused := 0
	for _, code := range repo.codes {
		if code.Status == cardpooldomain.ChargeCodeUnused {
			unused++
		}
	}
	if unused != 3 {
		t.Fatalf("回滚后 unused 数量 = %d", unused)
	}
}

func TestRedeemReservedCodeChecksOrderStatus(t *testing.T) {
	payer := &fakeCardPayer{pay: PayResult{OK: true, FailureCode: paylink.FailureSucceeded, CardRef: "card_1"}}
	service, _ := newChargeService(t, payer)
	if result, err := service.Issue(1, "", "seed"); err != nil || len(result.Codes) != 1 {
		t.Fatalf("发码: %v", err)
	}
	codes, err := service.ReserveForOrder(2001, 31, 1)
	if err != nil {
		t.Fatalf("预留: %v", err)
	}
	service.SetOrderStatusReader(fakeOrderStatus{status: "refunded"})
	if _, err := service.Redeem(context.Background(), RedeemRequest{Code: codes[0], Session: "cookie"}); !errors.Is(err, ErrCodeInvalid) {
		t.Fatalf("退款订单兑换错误 = %v", err)
	}

	// 换成已付款订单，同一个码（还在 reserved 且未被消耗）可以兑换。
	payer2 := &fakeCardPayer{pay: PayResult{OK: true, FailureCode: paylink.FailureSucceeded, CardRef: "card_1"}}
	service2, _ := newChargeService(t, payer2)
	service2.SetOrderStatusReader(fakeOrderStatus{status: "paid"})
	if result, err := service2.Issue(1, "", "seed2"); err != nil || len(result.Codes) != 1 {
		t.Fatalf("发码: %v", err)
	}
	codes2, err := service2.ReserveForOrder(2002, 32, 1)
	if err != nil {
		t.Fatalf("预留: %v", err)
	}
	if result, err := service2.Redeem(context.Background(), RedeemRequest{Code: codes2[0], Session: "cookie"}); err != nil || !result.OK {
		t.Fatalf("已付款订单兑换: %v %+v", err, result)
	}
}

func TestVoidByOrderMarksReservedCodeFailed(t *testing.T) {
	service, repo := newChargeService(t, &fakeCardPayer{})
	if result, err := service.Issue(1, "", "seed"); err != nil || len(result.Codes) != 1 {
		t.Fatalf("发码: %v", err)
	}
	if _, err := service.ReserveForOrder(3001, 41, 1); err != nil {
		t.Fatalf("预留: %v", err)
	}
	if err := service.VoidByOrder(3001); err != nil {
		t.Fatalf("作废: %v", err)
	}
	for _, code := range repo.codes {
		if code.Status != cardpooldomain.ChargeCodeFailed {
			t.Fatalf("作废后状态 = %s", code.Status)
		}
	}
}

func TestRedeemRejectsBadInput(t *testing.T) {
	service, _ := newChargeService(t, &fakeCardPayer{})
	if _, err := service.Redeem(context.Background(), RedeemRequest{Code: "abc", Session: "cookie"}); !errors.Is(err, ErrCodeInvalid) {
		t.Fatalf("短码错误 = %v", err)
	}
	code := issueOne(t, service)
	if _, err := service.Redeem(context.Background(), RedeemRequest{Code: code}); !errors.Is(err, ErrPayCredentials) {
		t.Fatalf("缺登录态错误 = %v", err)
	}
}

func TestCanonicalChargeCodeIgnoresSeparators(t *testing.T) {
	cases := []string{"ABCD-EFGH-JKMN-PQRS", "abcdefghjkmnpqrs", "ABCD EFGH JKMN PQRS", "  abcd-efgh-jkmn-pqrs  "}
	want := canonicalChargeCode(cases[0])
	for _, raw := range cases {
		if got := canonicalChargeCode(raw); got != want {
			t.Fatalf("canonical(%q) = %q，期望 %q", raw, got, want)
		}
	}
}
