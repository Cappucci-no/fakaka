package cardpoolhttp

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	cardpoolapp "github.com/Fakaka/internal/modules/cardpool/application"
	cardpooldomain "github.com/Fakaka/internal/modules/cardpool/domain"
	"github.com/Fakaka/internal/paylink"

	"github.com/gin-gonic/gin"
)

type stubRedeem struct {
	result cardpoolapp.RedeemResult
	err    error
}

func (s stubRedeem) Redeem(context.Context, cardpoolapp.RedeemRequest) (cardpoolapp.RedeemResult, error) {
	return s.result, s.err
}

type stubIssue struct {
	issue cardpoolapp.IssueResult
	codes []*cardpooldomain.ChargeCode
}

func (s stubIssue) Issue(int, string, string) (cardpoolapp.IssueResult, error) {
	return s.issue, nil
}

func (s stubIssue) List(int, int) ([]*cardpooldomain.ChargeCode, int64, error) {
	return s.codes, int64(len(s.codes)), nil
}

func (s stubIssue) Void(uint) error { return nil }

func newChargeEngine(redeem redeemService, issue issueService) *gin.Engine {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	public := engine.Group("/api/v1/public")
	admin := engine.Group("/api/v1/admin")
	RegisterPublicChargeRoutes(public, NewPublicChargeHandler(redeem))
	RegisterChargeCodeAdminRoutes(admin, NewAdminChargeCodeHandler(issue))
	return engine
}

func TestPublicRedeemSuccess(t *testing.T) {
	engine := newChargeEngine(stubRedeem{result: cardpoolapp.RedeemResult{
		OK:            true,
		Status:        "succeeded",
		FailureCode:   "succeeded",
		CardLast4:     "4242",
		AmountDisplay: "PHP 982.14",
	}}, stubIssue{})

	status, payload := doRequest(t, engine, http.MethodPost, "/api/v1/public/auto-charge/redeem", map[string]any{
		"code":    "ABCD-EFGH-JKMN-PQRS",
		"session": "__Secure-next-auth.session-token=abc",
	})
	if status != http.StatusOK || payload.StatusCode != 0 {
		t.Fatalf("兑换失败: http=%d body=%+v", status, payload)
	}
}

func TestPublicRedeemMapsErrors(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"invalid-code", cardpoolapp.ErrCodeInvalid, "兑换码"},
		{"no-card", cardpoolapp.ErrNoCardAvailable, "卡池"},
		{"no-session", cardpoolapp.ErrPayCredentials, "登录态"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			engine := newChargeEngine(stubRedeem{err: testCase.err}, stubIssue{})
			_, payload := doRequest(t, engine, http.MethodPost, "/api/v1/public/auto-charge/redeem", map[string]any{
				"code": "ABCD-EFGH-JKMN-PQRS", "session": "x",
			})
			if payload.StatusCode != 400 || !contains(payload.Msg, testCase.want) {
				t.Fatalf("响应 = %+v，期望包含 %q", payload, testCase.want)
			}
		})
	}
}

func TestAdminIssueAndListChargeCodes(t *testing.T) {
	storePath := filepath.Join(t.TempDir(), "cards.json")
	_ = storePath
	service := newTestChargeService(&memoryChargeRepo{codes: map[uint]*cardpooldomain.ChargeCode{}})
	engine := newChargeEngine(stubRedeem{}, service)

	status, payload := doRequest(t, engine, http.MethodPost, "/api/v1/admin/charge-codes", map[string]any{
		"count": 2, "note": "测试发码",
	})
	if status != http.StatusOK || payload.StatusCode != 0 {
		t.Fatalf("发码失败: http=%d body=%+v", status, payload)
	}
	_, listed := doRequest(t, engine, http.MethodGet, "/api/v1/admin/charge-codes?page=1&page_size=10", nil)
	if listed.StatusCode != 0 || listed.Pagination.Total != 2 {
		t.Fatalf("列表 = %+v", listed)
	}
}

func TestAdminIssueRejectsBadCount(t *testing.T) {
	service := newTestChargeService(&memoryChargeRepo{codes: map[uint]*cardpooldomain.ChargeCode{}})
	engine := newChargeEngine(stubRedeem{}, service)
	_, payload := doRequest(t, engine, http.MethodPost, "/api/v1/admin/charge-codes", map[string]any{"count": 0})
	if payload.StatusCode != 400 {
		t.Fatalf("数量 0 应 400: %+v", payload)
	}
}

func TestRegisterChargeRoutesRejectsNil(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, run := range []func(){
		func() { RegisterPublicChargeRoutes(nil, NewPublicChargeHandler(stubRedeem{})) },
		func() { RegisterPublicChargeRoutes(gin.New().Group(""), nil) },
		func() { RegisterChargeCodeAdminRoutes(nil, NewAdminChargeCodeHandler(stubIssue{})) },
		func() { RegisterChargeCodeAdminRoutes(gin.New().Group(""), nil) },
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Fatal("期望 panic")
				}
			}()
			run()
		}()
	}
}

func contains(value, needle string) bool { return strings.Contains(value, needle) }

// memoryChargeRepo 是最小内存实现，供 handler 测试用。
func newTestChargeService(repo *memoryChargeRepo) *cardpoolapp.ChargeCodeService {
	key := make([]byte, 32)
	for index := range key {
		key[index] = byte(index + 1)
	}
	return cardpoolapp.NewChargeCodeService(repo, &stubPayer{}, func() (*paylink.CardCipher, error) {
		return paylink.NewCardCipher(key)
	})
}

type memoryChargeRepo struct {
	codes  map[uint]*cardpooldomain.ChargeCode
	nextID uint
}

func (r *memoryChargeRepo) Create(codes []*cardpooldomain.ChargeCode) error {
	for _, code := range codes {
		r.nextID++
		code.ID = r.nextID
		r.codes[code.ID] = code
	}
	return nil
}

func (r *memoryChargeRepo) GetByHash(hash string) (*cardpooldomain.ChargeCode, error) {
	for _, code := range r.codes {
		if code.CodeHash == hash {
			return code, nil
		}
	}
	return nil, nil
}

func (r *memoryChargeRepo) Claim(string, time.Time, int) (*cardpooldomain.ChargeCode, error) {
	return nil, nil
}

func (r *memoryChargeRepo) Finalize(uint, string, string, string, time.Time) error { return nil }

func (r *memoryChargeRepo) ReserveForOrder(uint, uint, int, time.Time) ([]*cardpooldomain.ChargeCode, error) {
	return nil, cardpooldomain.ErrChargeCodeInsufficient
}

func (r *memoryChargeRepo) ListReservedByOrderItem(uint, uint) ([]*cardpooldomain.ChargeCode, error) {
	return nil, nil
}

func (r *memoryChargeRepo) VoidCode(uint, time.Time) error { return nil }

func (r *memoryChargeRepo) ReleaseOrderReservations(uint, time.Time) error { return nil }
func (r *memoryChargeRepo) VoidOrderReservations(uint, time.Time) error    { return nil }

func (r *memoryChargeRepo) List(page, pageSize int) ([]*cardpooldomain.ChargeCode, int64, error) {
	out := make([]*cardpooldomain.ChargeCode, 0, len(r.codes))
	for _, code := range r.codes {
		out = append(out, code)
	}
	return out, int64(len(out)), nil
}

type stubPayer struct{}

func (stubPayer) PayNextCard(context.Context, cardpoolapp.PayRequest) (cardpoolapp.PayResult, error) {
	return cardpoolapp.PayResult{}, errors.New("no card")
}
