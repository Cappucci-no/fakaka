package cardpoolgormstore

import (
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	cardpooldomain "github.com/Fakaka/internal/modules/cardpool/domain"
	"github.com/Fakaka/internal/paylink"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

var testDBCounter int64

func openTestStore(t *testing.T) (*CardStore, *gorm.DB) {
	t.Helper()
	name := fmt.Sprintf("file:cardpooltest%d?mode=memory&cache=shared", atomic.AddInt64(&testDBCounter, 1))
	db, err := gorm.Open(sqlite.Open(name), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatalf("打开测试库: %v", err)
	}
	if err := db.AutoMigrate(&cardpooldomain.CardRecord{}, &cardpooldomain.CardEventRecord{}); err != nil {
		t.Fatalf("建表: %v", err)
	}
	key := make([]byte, 32)
	for index := range key {
		key[index] = byte(index + 1)
	}
	store := NewCardStore(db, func() (*paylink.CardCipher, error) {
		return paylink.NewCardCipher(key)
	})
	store.now = func() time.Time { return time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC) }
	return store, db
}

func testCardInput() paylink.CardInput {
	return paylink.CardInput{
		Label:   "RDVCC-US-VISA",
		Number:  "4242 4242 4242 4242",
		Expiry:  "12/30",
		CVC:     "123",
		Holder:  "ALICE TEST",
		Status:  paylink.CardStatusActive,
		ThreeDS: paylink.ThreeDSUnknown,
		Notes:   "demo",
		Billing: paylink.BillingAddress{Country: "us", State: "Oregon", PostalCode: "97201", City: "Portland"},
	}
}

func TestCardStoreCRUDAndAudit(t *testing.T) {
	store, db := openTestStore(t)

	view, err := store.Create(testCardInput())
	if err != nil {
		t.Fatalf("建卡: %v", err)
	}
	if view.Bin != "424242" || view.Last4 != "4242" || view.Brand != "visa" {
		t.Fatalf("视图 = %+v", view)
	}
	if view.Expiry != "12/30" || view.Billing.Country != "US" {
		t.Fatalf("有效期/账单 = %s / %+v", view.Expiry, view.Billing)
	}

	// 库里不能有明文卡号，但必须有密文与哈希。
	var record cardpooldomain.CardRecord
	if err := db.First(&record).Error; err != nil {
		t.Fatalf("读库: %v", err)
	}
	if record.NumberCipher == "" || record.CVCCipher == "" || len(record.NumberHash) != 64 {
		t.Fatalf("加密字段 = %+v", record)
	}
	if record.NumberCipher == "4242424242424242" || record.CVCCipher == "123" {
		t.Fatal("库里出现明文")
	}

	reveal, err := store.Reveal(view.ID)
	if err != nil {
		t.Fatalf("reveal: %v", err)
	}
	if reveal.Number != "4242424242424242" || reveal.CVC != "123" {
		t.Fatalf("解密 = %+v", reveal)
	}

	// 重复卡号必须拒绝（number_hash 唯一）。
	if _, err := store.Create(testCardInput()); !errors.Is(err, paylink.ErrCardDuplicate) {
		t.Fatalf("重复卡错误 = %v", err)
	}

	// 局部更新：只改状态不动卡号。
	updated, err := store.Update(view.ID, paylink.CardInput{Status: paylink.CardStatusPaused, ThreeDS: "有"})
	if err != nil {
		t.Fatalf("更新: %v", err)
	}
	if updated.Status != paylink.CardStatusPaused || updated.ThreeDS != paylink.ThreeDSRequired {
		t.Fatalf("更新后 = %+v", updated)
	}
	if updated.Last4 != "4242" {
		t.Fatalf("卡号被意外改动: %+v", updated)
	}

	// 结果记录：被拒转 dead。
	result, err := store.RecordResult(view.ID, "card_declined", "", "declined")
	if err != nil {
		t.Fatalf("记录结果: %v", err)
	}
	if result.Status != paylink.CardStatusDead || result.UsageCount != 1 {
		t.Fatalf("结果 = %+v", result)
	}
	if _, err := store.NextActive(); err == nil {
		t.Fatal("没有可用卡时应报错")
	}

	events, err := store.Events(view.ID)
	if err != nil {
		t.Fatalf("单卡流水: %v", err)
	}
	actions := make([]string, 0, len(events))
	for _, event := range events {
		actions = append(actions, event.Action)
	}
	if got := fmt.Sprint(actions); got != "[created reveal updated result]" {
		t.Fatalf("流水 = %s", got)
	}
	if len(store.AllEvents(10)) < 3 {
		t.Fatalf("全库流水 = %d", len(store.AllEvents(10)))
	}

	if err := store.Delete(view.ID); err != nil {
		t.Fatalf("删除: %v", err)
	}
	if _, err := store.Get(view.ID); !errors.Is(err, paylink.ErrCardNotFound) {
		t.Fatalf("删除后查询 = %v", err)
	}
	if len(store.AllEvents(10)) < 4 {
		t.Fatal("删除应保留审计事件")
	}
}

func TestCardStoreNextActivePrefersLeastRecentlyUsed(t *testing.T) {
	store, _ := openTestStore(t)
	clock := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)
	store.now = func() time.Time { return clock }

	first, err := store.Create(testCardInput())
	if err != nil {
		t.Fatalf("建卡 1: %v", err)
	}
	clock = clock.Add(time.Minute)
	secondInput := testCardInput()
	secondInput.Number = "5555555555554444"
	secondInput.Expiry = "09/29"
	if _, err := store.Create(secondInput); err != nil {
		t.Fatalf("建卡 2: %v", err)
	}

	picked, err := store.NextActive()
	if err != nil {
		t.Fatalf("选卡: %v", err)
	}
	if picked.ID != first.ID {
		t.Fatalf("首次应挑最早未用的卡，实际 %s", picked.ID)
	}
	if _, err := store.RecordResult(first.ID, "authentication_required", paylink.ThreeDSRequired, ""); err != nil {
		t.Fatalf("记录: %v", err)
	}
	picked, err = store.NextActive()
	if err != nil {
		t.Fatalf("再选卡: %v", err)
	}
	if picked.Last4 != "4444" {
		t.Fatalf("应轮换到另一张，实际 %s", picked.Last4)
	}
}

func TestCardStoreLease(t *testing.T) {
	store, _ := openTestStore(t)
	clock := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)
	store.now = func() time.Time { return clock }

	first, err := store.Create(testCardInput())
	if err != nil {
		t.Fatalf("建卡 1: %v", err)
	}
	clock = clock.Add(time.Minute)
	secondInput := testCardInput()
	secondInput.Number = "5555555555554444"
	secondInput.Expiry = "09/29"
	second, err := store.Create(secondInput)
	if err != nil {
		t.Fatalf("建卡 2: %v", err)
	}

	leased, err := store.LeaseNext("owner-1", 5*time.Minute)
	if err != nil {
		t.Fatalf("租卡: %v", err)
	}
	if leased.ID != first.ID {
		t.Fatalf("首次应租最早未用的卡，实际 %s", leased.ID)
	}
	// 第二张租约拿不到同一张。
	next, err := store.LeaseNext("owner-2", 5*time.Minute)
	if err != nil {
		t.Fatalf("再租: %v", err)
	}
	if next.ID != second.ID {
		t.Fatalf("应租第二张，实际 %s", next.ID)
	}
	if _, err := store.LeaseNext("owner-3", 5*time.Minute); err == nil {
		t.Fatal("两张都租出后不应再租到卡")
	}

	// 指定卡被占用时 Lease 返回 ErrCardLeased。
	if _, err := store.Lease(first.ID, "owner-x", time.Minute); !errors.Is(err, paylink.ErrCardLeased) {
		t.Fatalf("重复租同一张 = %v", err)
	}
	// 属主不匹配时释放无效。
	if err := store.ReleaseIfOwner(first.ID, "owner-x"); err != nil {
		t.Fatalf("释放: %v", err)
	}
	if _, err := store.Lease(first.ID, "owner-1", time.Minute); !errors.Is(err, paylink.ErrCardLeased) {
		t.Fatal("错误的属主不应释放租约")
	}
	// 正确属主释放后可再租。
	if err := store.ReleaseIfOwner(first.ID, "owner-1"); err != nil {
		t.Fatalf("释放: %v", err)
	}
	if _, err := store.Lease(first.ID, "owner-4", time.Minute); err != nil {
		t.Fatalf("释放后应能再租: %v", err)
	}

	// 租约到期自动失效。
	clock = clock.Add(10 * time.Minute)
	if _, err := store.Lease(second.ID, "owner-5", time.Minute); err != nil {
		t.Fatalf("租约到期后应可再租: %v", err)
	}
}

func TestCardStoreFilterAndCount(t *testing.T) {
	store, _ := openTestStore(t)
	if _, err := store.Create(testCardInput()); err != nil {
		t.Fatalf("建卡: %v", err)
	}
	if store.Count() != 1 {
		t.Fatalf("总数 = %d", store.Count())
	}
	if got := store.List(paylink.CardFilter{Query: "oregon"}); len(got) != 1 {
		t.Fatalf("关键字过滤 = %d", len(got))
	}
	if got := store.List(paylink.CardFilter{Status: paylink.CardStatusDead}); len(got) != 0 {
		t.Fatalf("状态过滤 = %d", len(got))
	}
}

func TestCardStoreKeyMismatchSurfaces(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(fmt.Sprintf("file:cardpoolkey%d?mode=memory&cache=shared", atomic.AddInt64(&testDBCounter, 1))), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatalf("打开测试库: %v", err)
	}
	if err := db.AutoMigrate(&cardpooldomain.CardRecord{}, &cardpooldomain.CardEventRecord{}); err != nil {
		t.Fatalf("建表: %v", err)
	}
	keyA := make([]byte, 32)
	keyB := make([]byte, 32)
	for index := range keyB {
		keyB[index] = byte(200 - index)
	}
	storeA := NewCardStore(db, func() (*paylink.CardCipher, error) { return paylink.NewCardCipher(keyA) })
	view, err := storeA.Create(testCardInput())
	if err != nil {
		t.Fatalf("建卡: %v", err)
	}

	storeB := NewCardStore(db, func() (*paylink.CardCipher, error) { return paylink.NewCardCipher(keyB) })
	if _, err := storeB.Reveal(view.ID); !errors.Is(err, paylink.ErrCardKeyMismatch) {
		t.Fatalf("换密钥后 reveal 错误 = %v", err)
	}
}

func TestChargeCodeReserveForOrder(t *testing.T) {
	store, db := openTestStore(t)
	codes := NewChargeCodeStore(db)
	if err := db.AutoMigrate(&cardpooldomain.ChargeCode{}); err != nil {
		t.Fatalf("建兑换码表: %v", err)
	}
	now := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)
	batch := make([]*cardpooldomain.ChargeCode, 0, 5)
	for index := 0; index < 5; index++ {
		batch = append(batch, &cardpooldomain.ChargeCode{
			CodeHash:  fmt.Sprintf("hash-%d", index),
			CodeMask:  fmt.Sprintf("CODE-****-%04d", index),
			Product:   cardpooldomain.ProductChatGPTPlusPH,
			Status:    cardpooldomain.ChargeCodeUnused,
			CreatedAt: now,
			UpdatedAt: now,
		})
	}
	if err := codes.Create(batch); err != nil {
		t.Fatalf("写码: %v", err)
	}
	_ = store

	reserved, err := codes.ReserveForOrder(1001, 11, 2, now)
	if err != nil {
		t.Fatalf("预留: %v", err)
	}
	if len(reserved) != 2 {
		t.Fatalf("预留数量 = %d", len(reserved))
	}
	for _, code := range reserved {
		if code.Status != cardpooldomain.ChargeCodeReserved ||
			code.ReservedOrderID == nil || *code.ReservedOrderID != 1001 {
			t.Fatalf("预留结果 = %+v", code)
		}
	}
	listed, err := codes.ListReservedByOrderItem(1001, 11)
	if err != nil || len(listed) != 2 {
		t.Fatalf("查预留 = %d, %v", len(listed), err)
	}

	// 库存只剩 3 张，申请 4 张必须整体失败且不改动已有数据。
	if _, err := codes.ReserveForOrder(1002, 22, 4, now); !errors.Is(err, cardpooldomain.ErrChargeCodeInsufficient) {
		t.Fatalf("超量预留错误 = %v", err)
	}
	var unused int64
	db.Model(&cardpooldomain.ChargeCode{}).Where("status = ?", cardpooldomain.ChargeCodeUnused).Count(&unused)
	if unused != 3 {
		t.Fatalf("失败预留后 unused = %d", unused)
	}

	// 回滚把预留退回库存。
	if err := codes.ReleaseOrderReservations(1001, now); err != nil {
		t.Fatalf("回滚: %v", err)
	}
	db.Model(&cardpooldomain.ChargeCode{}).Where("status = ?", cardpooldomain.ChargeCodeUnused).Count(&unused)
	if unused != 5 {
		t.Fatalf("回滚后 unused = %d", unused)
	}

	// 作废把预留置 failed。
	if _, err := codes.ReserveForOrder(1003, 33, 2, now); err != nil {
		t.Fatalf("再预留: %v", err)
	}
	if err := codes.VoidOrderReservations(1003, now); err != nil {
		t.Fatalf("作废: %v", err)
	}
	var failed int64
	db.Model(&cardpooldomain.ChargeCode{}).Where("status = ?", cardpooldomain.ChargeCodeFailed).Count(&failed)
	if failed != 2 {
		t.Fatalf("作废数量 = %d", failed)
	}
}

func TestMigrateCardFile(t *testing.T) {
	store, db := openTestStore(t)

	// 准备一个旧的 cards.json 卡库。
	dir := t.TempDir()
	legacyPath := dir + "/cards.json"
	legacy, err := paylink.OpenCardStore(legacyPath)
	if err != nil {
		t.Fatalf("打开旧卡库: %v", err)
	}
	input := testCardInput()
	if _, err := legacy.Create(input); err != nil {
		t.Fatalf("写旧卡库: %v", err)
	}

	provider := func() (*paylink.CardCipher, error) {
		key := make([]byte, 32)
		for index := range key {
			key[index] = byte(index + 1)
		}
		return paylink.NewCardCipher(key)
	}
	imported, err := MigrateCardFile(db, legacyPath, provider)
	if err != nil {
		t.Fatalf("迁移: %v", err)
	}
	if imported != 1 {
		t.Fatalf("迁移数量 = %d", imported)
	}
	if store.Count() != 1 {
		t.Fatalf("迁移后总数 = %d", store.Count())
	}
	if views := store.List(paylink.CardFilter{}); len(views) != 1 || views[0].Last4 != "4242" {
		t.Fatalf("迁移结果 = %+v", views)
	}
	// 幂等：再跑一次不重复导入。
	if imported, err := MigrateCardFile(db, legacyPath, provider); err != nil || imported != 0 {
		t.Fatalf("重复迁移 = %d, %v", imported, err)
	}
}
