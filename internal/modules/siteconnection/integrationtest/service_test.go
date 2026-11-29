package siteconnection_test

import (
	"errors"
	"strings"
	"testing"

	siteconnectionapp "github.com/Fakaka/internal/modules/siteconnection/application"
	siteconnectioncontract "github.com/Fakaka/internal/modules/siteconnection/contract"
	siteconnectiondomain "github.com/Fakaka/internal/modules/siteconnection/domain"

	"github.com/Fakaka/internal/constants"
	"github.com/Fakaka/internal/crypto"

	"github.com/shopspring/decimal"
)

func TestSiteConnectionServicePingReturnsAdapterCreationError(t *testing.T) {
	appSecretKey := "test-secret-key"
	encrypted, err := crypto.Encrypt(crypto.DeriveKey(appSecretKey), "upstream-secret")
	if err != nil {
		t.Fatalf("encrypt secret failed: %v", err)
	}
	repo := &siteConnectionRepoStub{
		conn: &siteconnectiondomain.Connection{
			ID:        1,
			Name:      "unsupported upstream",
			BaseURL:   "https://upstream.example.com",
			ApiKey:    "upstream-key",
			ApiSecret: encrypted,
			Protocol:  "unsupported-protocol",
			Status:    constants.ConnectionStatusPending,
		},
	}
	svc := siteconnectionapp.NewService(repo, appSecretKey, t.TempDir())

	result, err := svc.Ping(1)

	if err == nil {
		t.Fatalf("expected adapter creation error")
	}
	if result != nil {
		t.Fatalf("expected nil ping result, got %#v", result)
	}
	if !strings.Contains(err.Error(), "unsupported protocol") {
		t.Fatalf("expected unsupported protocol error, got %v", err)
	}
	if repo.updated {
		t.Fatalf("connection should not be updated when adapter creation fails")
	}
}

type fakeMarkupReapplier struct {
	calls      []uint
	localCalls []uint
}

func (f *fakeMarkupReapplier) ReapplyMarkup(connectionID uint) (int, error) {
	f.calls = append(f.calls, connectionID)
	return 0, nil
}

func (f *fakeMarkupReapplier) ReapplyMarkupLocal(connectionID uint) (int, error) {
	f.localCalls = append(f.localCalls, connectionID)
	return 0, nil
}

func newReapplyTestConn() *siteconnectiondomain.Connection {
	return &siteconnectiondomain.Connection{
		ID:                 7,
		Name:               "conn",
		BaseURL:            "https://up.example.com",
		ApiKey:             "key",
		Protocol:           "dujiao-next",
		Status:             constants.ConnectionStatusActive,
		ExchangeRate:       decimal.NewFromInt(1),
		PriceMarkupPercent: decimal.Zero,
		PriceRoundingMode:  "none",
	}
}

func TestSiteConnectionServiceUpdateTriggersReapplyWhenExchangeRateChanges(t *testing.T) {
	repo := &siteConnectionRepoStub{conn: newReapplyTestConn()}
	svc := siteconnectionapp.NewService(repo, "test-secret-key", t.TempDir())
	reapplier := &fakeMarkupReapplier{}
	svc.SetMarkupReapplier(reapplier)

	rate := 6.9
	if _, err := svc.Update(7, siteconnectionapp.UpdateInput{ExchangeRate: &rate}); err != nil {
		t.Fatalf("update failed: %v", err)
	}
	// 保存路径必须走不访问上游的本地重算，否则请求可能被拖到分钟级超时。
	if len(reapplier.localCalls) != 1 || reapplier.localCalls[0] != 7 {
		t.Fatalf("expected local reapply called once for conn 7, got %#v", reapplier.localCalls)
	}
	if len(reapplier.calls) != 0 {
		t.Fatalf("save must not trigger upstream reapply, got %#v", reapplier.calls)
	}
}

func TestSiteConnectionServiceUpdateSkipsReapplyWhenPriceConfigUnchanged(t *testing.T) {
	repo := &siteConnectionRepoStub{conn: newReapplyTestConn()}
	svc := siteconnectionapp.NewService(repo, "test-secret-key", t.TempDir())
	reapplier := &fakeMarkupReapplier{}
	svc.SetMarkupReapplier(reapplier)

	// 只改名字，汇率传入与现值相同的 1 → 定价配置未变，不应触发重算。
	name := "renamed"
	rate := 1.0
	if _, err := svc.Update(7, siteconnectionapp.UpdateInput{Name: name, ExchangeRate: &rate}); err != nil {
		t.Fatalf("update failed: %v", err)
	}
	if len(reapplier.calls) != 0 {
		t.Fatalf("expected no reapply when price config unchanged, got %#v", reapplier.calls)
	}
}

func TestSiteConnectionServiceUpdateTriggersReapplyWhenCategoryMarkupsChange(t *testing.T) {
	repo := &siteConnectionRepoStub{conn: newReapplyTestConn()}
	svc := siteconnectionapp.NewService(repo, "test-secret-key", t.TempDir())
	reapplier := &fakeMarkupReapplier{}
	svc.SetMarkupReapplier(reapplier)

	// 非法键（非数字、0）和负数值会被丢弃，只保留 "5": 30。
	input := siteconnectionapp.UpdateInput{CategoryMarkups: map[string]float64{"5": 30, "abc": 10, "0": 10, "6": -1}}
	conn, err := svc.Update(7, input)
	if err != nil {
		t.Fatalf("update failed: %v", err)
	}
	if len(reapplier.localCalls) != 1 || reapplier.localCalls[0] != 7 {
		t.Fatalf("expected local reapply called once for conn 7, got %#v", reapplier.localCalls)
	}
	if len(conn.CategoryMarkups) != 1 || conn.CategoryMarkups["5"] != float64(30) {
		t.Fatalf("expected only category 5 kept with 30, got %#v", conn.CategoryMarkups)
	}

	// 再次提交相同配置：没有变化，不应再次重算。
	if _, err := svc.Update(7, siteconnectionapp.UpdateInput{CategoryMarkups: map[string]float64{"5": 30}}); err != nil {
		t.Fatalf("second update failed: %v", err)
	}
	if len(reapplier.localCalls) != 1 {
		t.Fatalf("expected no extra reapply for unchanged markups, got %#v", reapplier.localCalls)
	}

	// 字段未传（nil）不修改已有配置，也不触发重算。
	conn, err = svc.Update(7, siteconnectionapp.UpdateInput{Name: "renamed"})
	if err != nil {
		t.Fatalf("third update failed: %v", err)
	}
	if len(reapplier.localCalls) != 1 || len(conn.CategoryMarkups) != 1 {
		t.Fatalf("omitted category_markups must keep config, calls=%#v markups=%#v", reapplier.localCalls, conn.CategoryMarkups)
	}

	// 传空对象表示清空，并触发重算。
	conn, err = svc.Update(7, siteconnectionapp.UpdateInput{CategoryMarkups: map[string]float64{}})
	if err != nil {
		t.Fatalf("clear update failed: %v", err)
	}
	if len(reapplier.localCalls) != 2 || len(conn.CategoryMarkups) != 0 {
		t.Fatalf("clearing markups should reapply once more, calls=%#v markups=%#v", reapplier.localCalls, conn.CategoryMarkups)
	}
}

type siteConnectionRepoStub struct {
	conn    *siteconnectiondomain.Connection
	updated bool
}

func (r *siteConnectionRepoStub) GetByID(id uint) (*siteconnectiondomain.Connection, error) {
	if r.conn != nil && r.conn.ID == id {
		copy := *r.conn
		return &copy, nil
	}
	return nil, nil
}

func (r *siteConnectionRepoStub) GetByApiKey(apiKey string) (*siteconnectiondomain.Connection, error) {
	if r.conn != nil && r.conn.ApiKey == apiKey {
		copy := *r.conn
		return &copy, nil
	}
	return nil, nil
}

func (r *siteConnectionRepoStub) Create(conn *siteconnectiondomain.Connection) error {
	copy := *conn
	r.conn = &copy
	return nil
}

func (r *siteConnectionRepoStub) Update(conn *siteconnectiondomain.Connection) error {
	r.updated = true
	copy := *conn
	r.conn = &copy
	return nil
}

func (r *siteConnectionRepoStub) Delete(id uint) error {
	if r.conn != nil && r.conn.ID == id {
		r.conn = nil
	}
	return nil
}

func (r *siteConnectionRepoStub) List(siteconnectioncontract.ListFilter) ([]siteconnectiondomain.Connection, int64, error) {
	if r.conn == nil {
		return nil, 0, nil
	}
	return []siteconnectiondomain.Connection{*r.conn}, 1, nil
}

func (r *siteConnectionRepoStub) ListActive() ([]siteconnectiondomain.Connection, error) {
	if r.conn == nil || r.conn.Status != constants.ConnectionStatusActive {
		return nil, nil
	}
	return []siteconnectiondomain.Connection{*r.conn}, nil
}

// 协议名写错时应在写入前拒绝，而不是等到「测试连接」才发现适配器建不出来。
func TestSiteConnectionServiceCreateRejectsUnknownProtocol(t *testing.T) {
	svc := siteconnectionapp.NewService(&siteConnectionRepoStub{}, "test-secret-key", t.TempDir())

	_, err := svc.Create(siteconnectionapp.CreateInput{
		Name:      "typo",
		BaseURL:   "https://upstream.example.com",
		ApiKey:    "key",
		ApiSecret: "secret",
		Protocol:  "kfk-shop",
	})
	if err == nil {
		t.Fatal("expected unknown protocol to be rejected")
	}
	if !errors.Is(err, siteconnectioncontract.ErrInvalid) {
		t.Fatalf("expected ErrInvalid, got %v", err)
	}
	if !strings.Contains(err.Error(), "kfk-shop") {
		t.Fatalf("error should name the offending protocol: %v", err)
	}
}

// 工作台的后台地址是运营手填的，必须挡住写错的协议；空格要归一化，否则前端比对与打开都会失败。
func TestSiteConnectionServiceCreateNormalizesConsoleURL(t *testing.T) {
	repo := &siteConnectionRepoStub{}
	svc := siteconnectionapp.NewService(repo, "test-secret-key", t.TempDir())

	conn, err := svc.Create(siteconnectionapp.CreateInput{
		Name:       "up",
		BaseURL:    "https://up.example.com",
		ApiKey:     "key",
		ApiSecret:  "secret",
		Protocol:   "dujiao-next",
		ConsoleURL: "  https://up.example.com/admin  ",
	})
	if err != nil {
		t.Fatalf("create failed: %v", err)
	}
	if conn.ConsoleURL != "https://up.example.com/admin" {
		t.Fatalf("expected trimmed console url, got %q", conn.ConsoleURL)
	}

	badRepo := &siteConnectionRepoStub{}
	badSvc := siteconnectionapp.NewService(badRepo, "test-secret-key", t.TempDir())
	if _, err := badSvc.Create(siteconnectionapp.CreateInput{
		Name:       "bad",
		BaseURL:    "https://up.example.com",
		ApiKey:     "key",
		ApiSecret:  "secret",
		Protocol:   "dujiao-next",
		ConsoleURL: "ftp://up.example.com",
	}); !errors.Is(err, siteconnectioncontract.ErrInvalid) {
		t.Fatalf("expected invalid console url error, got %v", err)
	}
	if badRepo.conn != nil {
		t.Fatalf("invalid console url must not create connection")
	}
}

// 更新语义：传值覆盖、不传保持不变、传空字符串清空 —— 否则配错的后台地址永远删不掉。
func TestSiteConnectionServiceUpdateConsoleURLPatchSemantics(t *testing.T) {
	repo := &siteConnectionRepoStub{conn: newReapplyTestConn()}
	svc := siteconnectionapp.NewService(repo, "test-secret-key", t.TempDir())

	consoleURL := "https://up.example.com/admin"
	conn, err := svc.Update(7, siteconnectionapp.UpdateInput{ConsoleURL: &consoleURL})
	if err != nil {
		t.Fatalf("update failed: %v", err)
	}
	if conn.ConsoleURL != consoleURL {
		t.Fatalf("expected console url %q, got %q", consoleURL, conn.ConsoleURL)
	}

	conn, err = svc.Update(7, siteconnectionapp.UpdateInput{Name: "renamed"})
	if err != nil {
		t.Fatalf("update failed: %v", err)
	}
	if conn.ConsoleURL != consoleURL {
		t.Fatalf("omitting the field must keep console url, got %q", conn.ConsoleURL)
	}

	empty := ""
	conn, err = svc.Update(7, siteconnectionapp.UpdateInput{ConsoleURL: &empty})
	if err != nil {
		t.Fatalf("update failed: %v", err)
	}
	if conn.ConsoleURL != "" {
		t.Fatalf("empty string must clear console url, got %q", conn.ConsoleURL)
	}

	invalid := "up.example.com/admin"
	if _, err := svc.Update(7, siteconnectionapp.UpdateInput{ConsoleURL: &invalid}); !errors.Is(err, siteconnectioncontract.ErrInvalid) {
		t.Fatalf("expected invalid console url error, got %v", err)
	}
}
