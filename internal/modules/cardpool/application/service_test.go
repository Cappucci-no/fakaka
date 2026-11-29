package cardpoolapp

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Fakaka/internal/paylink"
)

func newTestService(t *testing.T) (*Service, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "cards.json")
	return NewService(path), path
}

func validInput() paylink.CardInput {
	return paylink.CardInput{
		Label:   "SupayCard 主卡",
		Number:  "4242 4242 4242 4242",
		Expiry:  "12/30",
		CVC:     "123",
		Holder:  "ALICE TEST",
		Status:  paylink.CardStatusActive,
		ThreeDS: paylink.ThreeDSUnknown,
		Billing: paylink.BillingAddress{Country: "US", State: "Oregon", PostalCode: "97201"},
	}
}

func TestServiceCreateListAndSelect(t *testing.T) {
	service, path := newTestService(t)
	view, err := service.Create(validInput())
	if err != nil {
		t.Fatalf("新增: %v", err)
	}
	if view.Bin != "424242" || view.Last4 != "4242" {
		t.Fatalf("视图 = %+v", view)
	}

	views, total, err := service.List(paylink.CardFilter{})
	if err != nil {
		t.Fatalf("列表: %v", err)
	}
	if len(views) != 1 || total != 1 {
		t.Fatalf("列表 = %d / 总数 %d", len(views), total)
	}

	next, err := service.NextActive()
	if err != nil {
		t.Fatalf("选卡: %v", err)
	}
	if next.ID != view.ID {
		t.Fatalf("选到 %s，期望 %s", next.ID, view.ID)
	}

	second, err := service.Create(validInput())
	if err == nil {
		t.Fatalf("重复卡号应被拒：%+v", second)
	}
	if !strings.Contains(err.Error(), "Luhn") && !strings.Contains(err.Error(), "已存在") {
		t.Logf("重复卡号错误信息 = %v", err)
	}

	if _, err := service.Reveal(view.ID); err != nil {
		t.Fatalf("reveal: %v", err)
	}
	events, err := service.AllEvents(10)
	if err != nil {
		t.Fatalf("流水: %v", err)
	}
	if len(events) != 2 {
		t.Fatalf("流水条数 = %d", len(events))
	}
	if !strings.HasSuffix(path, "cards.json") {
		t.Fatalf("卡库路径 = %s", service.Path())
	}
}

func TestServiceUnavailableStore(t *testing.T) {
	dir := t.TempDir()
	// 指向目录：OpenCardStore 会把 ReadFile 的 "is a directory" 包成错误。
	service := NewService(dir)
	if _, _, err := service.List(paylink.CardFilter{}); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("错误 = %v，期望 ErrUnavailable", err)
	}
	if _, err := service.NextActive(); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("next 错误 = %v", err)
	}
}

func TestServiceDeleteAndMissing(t *testing.T) {
	service, _ := newTestService(t)
	view, err := service.Create(validInput())
	if err != nil {
		t.Fatalf("新增: %v", err)
	}
	if err := service.Delete(view.ID); err != nil {
		t.Fatalf("删除: %v", err)
	}
	if err := service.Delete(view.ID); !errors.Is(err, paylink.ErrCardNotFound) {
		t.Fatalf("重复删除 = %v", err)
	}
	if _, err := service.Get("card_missing"); !errors.Is(err, paylink.ErrCardNotFound) {
		t.Fatalf("查询缺失卡 = %v", err)
	}
}
