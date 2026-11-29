package paylink

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var testClock = time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)

func newTestStore(t *testing.T) *CardStore {
	t.Helper()
	path := filepath.Join(t.TempDir(), "cards.json")
	store, err := OpenCardStore(path)
	if err != nil {
		t.Fatalf("打开卡库: %v", err)
	}
	return store
}

func testCardInput() CardInput {
	return CardInput{
		Label:   "SupayCard 主卡",
		Number:  "4242 4242 4242 4242",
		Expiry:  "12/30",
		CVC:     "123",
		Holder:  "ALICE TEST",
		Status:  CardStatusActive,
		ThreeDS: ThreeDSUnknown,
		Notes:   "SupayCard 开卡 8U",
		Billing: BillingAddress{
			Country:    "us",
			State:      "Oregon",
			PostalCode: "97201",
			City:       "Portland",
			Line1:      "1000 SW Yamhill St",
		},
	}
}

func TestLuhnAndBrandDetection(t *testing.T) {
	valid := []string{"4242424242424242", "5555555555554444", "378282246310005", "6011111111111117"}
	for _, number := range valid {
		if !luhnValid(number) {
			t.Fatalf("%s 应通过 Luhn", number)
		}
	}
	if luhnValid("4242424242424241") {
		t.Fatal("抄错一位的卡号不该通过 Luhn")
	}

	brands := map[string]string{
		"4242424242424242": "visa",
		"5555555555554444": "mastercard",
		"2221000000000009": "mastercard",
		"378282246310005":  "amex",
		"6011111111111117": "discover",
		"3530111333300000": "jcb",
		"6250947000000014": "unionpay",
		"1234567890123456": "unknown",
	}
	for number, expected := range brands {
		if brand := DetectBrand(number); brand != expected {
			t.Fatalf("%s 的卡组织 = %s，期望 %s", number, brand, expected)
		}
	}
}

func TestCardStoreCreateMasksAndEncrypts(t *testing.T) {
	store := newTestStore(t)
	view, err := store.Create(testCardInput())
	if err != nil {
		t.Fatalf("新增: %v", err)
	}
	if view.ID == "" || !strings.HasPrefix(view.ID, "card_") {
		t.Fatalf("ID = %q", view.ID)
	}
	if view.Brand != "visa" || view.Bin != "424242" || view.Last4 != "4242" {
		t.Fatalf("视图字段 = %+v", view)
	}
	if view.Expiry != "12/30" || view.ExpMonth != 12 || view.ExpYear != 2030 {
		t.Fatalf("有效期 = %s (%d/%d)", view.Expiry, view.ExpMonth, view.ExpYear)
	}
	if view.Billing.Country != "US" {
		t.Fatalf("账单国家应统一大写，实际 %q", view.Billing.Country)
	}
	if !strings.Contains(view.NumberMasked, "4242") || strings.Contains(view.NumberMasked, "4242424242") {
		t.Fatalf("掩码卡号 = %q", view.NumberMasked)
	}
	if view.Status != CardStatusActive || view.ThreeDS != ThreeDSUnknown {
		t.Fatalf("默认状态 = %s / %s", view.Status, view.ThreeDS)
	}

	raw, err := os.ReadFile(store.Path())
	if err != nil {
		t.Fatalf("读取卡库: %v", err)
	}
	if strings.Contains(string(raw), "4242424242424242") {
		t.Fatal("卡库文件里出现了明文卡号")
	}
	if strings.Contains(string(raw), `"cvc":"123"`) {
		t.Fatal("卡库文件里出现了明文 CVV")
	}
	if !strings.Contains(string(raw), "number_cipher") {
		t.Fatal("卡库文件应保存密文字段")
	}
	info, err := os.Stat(store.Path())
	if err != nil {
		t.Fatalf("stat 卡库: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("卡库权限 = %o，期望 600", perm)
	}

	// 同目录 .key 存在时应能原样重开。
	reopened, err := OpenCardStore(store.Path())
	if err != nil {
		t.Fatalf("重开卡库: %v", err)
	}
	if reopened.Count() != 1 {
		t.Fatalf("重开后数量 = %d", reopened.Count())
	}
	reveal, err := reopened.Reveal(view.ID)
	if err != nil {
		t.Fatalf("重开后读取明文: %v", err)
	}
	if reveal.Number != "4242424242424242" || reveal.CVC != "123" {
		t.Fatalf("重开后明文 = %s / %s", reveal.Number, reveal.CVC)
	}
}

func TestCardStoreRejectsBadInput(t *testing.T) {
	store := newTestStore(t)
	cases := []struct {
		name   string
		mutate func(*CardInput)
		expect string
	}{
		{"luhn", func(in *CardInput) { in.Number = "4242424242424241" }, "Luhn"},
		{"expired", func(in *CardInput) { in.Expiry = "01/20" }, "过期"},
		{"bad-expiry-format", func(in *CardInput) { in.Expiry = "2028-12" }, "MM/YY"},
		{"bad-month", func(in *CardInput) { in.Expiry = "13/28" }, "月份"},
		{"cvc-digits", func(in *CardInput) { in.CVC = "12a" }, "纯数字"},
		{"cvc-length", func(in *CardInput) { in.CVC = "1234" }, "3 位"},
		{"amex-cvc", func(in *CardInput) {
			in.Number = "378282246310005"
			in.CVC = "123"
			in.Expiry = "08/31"
		}, "4 位"},
		{"holder", func(in *CardInput) { in.Holder = "  " }, "持卡人"},
		{"status", func(in *CardInput) { in.Status = "frozen" }, "卡状态"},
		{"three-ds", func(in *CardInput) { in.ThreeDS = "maybe" }, "3DS"},
		{"country", func(in *CardInput) { in.Billing.Country = "USA" }, "两位"},
		{"short-number", func(in *CardInput) { in.Number = "4242" }, "长度"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			input := testCardInput()
			testCase.mutate(&input)
			if _, err := store.Create(input); err == nil {
				t.Fatal("期望报错，实际通过")
			} else if !strings.Contains(err.Error(), testCase.expect) {
				t.Fatalf("错误信息 = %q，期望包含 %q", err.Error(), testCase.expect)
			}
		})
	}
	if store.Count() != 0 {
		t.Fatalf("非法输入不应写入卡库，当前 %d 张", store.Count())
	}
}

func TestCardStoreUpdateKeepsUnsetFields(t *testing.T) {
	store := newTestStore(t)
	created, err := store.Create(testCardInput())
	if err != nil {
		t.Fatalf("新增: %v", err)
	}

	updated, err := store.Update(created.ID, CardInput{Status: CardStatusPaused, ThreeDS: "有"})
	if err != nil {
		t.Fatalf("修改状态: %v", err)
	}
	if updated.Status != CardStatusPaused || updated.ThreeDS != ThreeDSRequired {
		t.Fatalf("状态 = %s / 3DS = %s", updated.Status, updated.ThreeDS)
	}
	if updated.Last4 != "4242" || updated.Expiry != "12/30" || updated.Holder != "ALICE TEST" {
		t.Fatalf("未传字段被改动: %+v", updated)
	}

	swapped, err := store.Update(created.ID, CardInput{Number: "5555555555554444"})
	if err != nil {
		t.Fatalf("换卡号: %v", err)
	}
	if swapped.Brand != "mastercard" || swapped.Last4 != "4444" || swapped.Bin != "555555" {
		t.Fatalf("换卡号后 = %s / %s / %s", swapped.Brand, swapped.Last4, swapped.Bin)
	}
	reveal, err := store.Reveal(created.ID)
	if err != nil {
		t.Fatalf("读取明文: %v", err)
	}
	if reveal.Number != "5555555555554444" || reveal.CVC != "123" {
		t.Fatalf("换号后的明文 = %s / %s", reveal.Number, reveal.CVC)
	}

	before := store.Count()
	noop, err := store.Update(created.ID, CardInput{})
	if err != nil {
		t.Fatalf("空修改: %v", err)
	}
	if noop.Status != CardStatusPaused || store.Count() != before {
		t.Fatalf("空修改不应改动任何东西: %+v", noop)
	}
	if _, err := store.Update("card_missing", CardInput{Status: CardStatusActive}); !errors.Is(err, ErrCardNotFound) {
		t.Fatalf("修改不存在的卡错误 = %v", err)
	}
}

func TestCardStoreRevealRecordsAuditEvent(t *testing.T) {
	store := newTestStore(t)
	created, err := store.Create(testCardInput())
	if err != nil {
		t.Fatalf("新增: %v", err)
	}
	reveal, err := store.Reveal(created.ID)
	if err != nil {
		t.Fatalf("读取明文: %v", err)
	}
	if reveal.Number != "4242424242424242" || reveal.CVC != "123" || reveal.Holder != "ALICE TEST" {
		t.Fatalf("明文 = %+v", reveal)
	}
	raw, err := os.ReadFile(store.Path())
	if err != nil {
		t.Fatalf("读取卡库: %v", err)
	}
	var file cardStoreFile
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatalf("解析卡库: %v", err)
	}
	actions := make([]string, 0, 4)
	for _, event := range file.Cards[0].Events {
		actions = append(actions, event.Action)
	}
	if strings.Join(actions, ",") != "created,reveal" {
		t.Fatalf("审计事件 = %v", actions)
	}
}

func TestCardStoreEventsOrder(t *testing.T) {
	store := newTestStore(t)
	created, err := store.Create(testCardInput())
	if err != nil {
		t.Fatalf("新增: %v", err)
	}
	if _, err := store.Update(created.ID, CardInput{Status: CardStatusPaused}); err != nil {
		t.Fatalf("修改: %v", err)
	}
	if _, err := store.Reveal(created.ID); err != nil {
		t.Fatalf("reveal: %v", err)
	}
	events, err := store.Events(created.ID)
	if err != nil {
		t.Fatalf("读取流水: %v", err)
	}
	actions := make([]string, 0, len(events))
	for _, event := range events {
		actions = append(actions, event.Action)
	}
	if strings.Join(actions, ",") != "created,updated,reveal" {
		t.Fatalf("流水顺序 = %v", actions)
	}
	if _, err := store.Events("card_missing"); !errors.Is(err, ErrCardNotFound) {
		t.Fatalf("不存在的卡流水错误 = %v", err)
	}
}

func TestCardStoreAllEvents(t *testing.T) {
	store := newTestStore(t)
	clock := testClock
	store.now = func() time.Time { return clock }

	first, err := store.Create(testCardInput())
	if err != nil {
		t.Fatalf("新增: %v", err)
	}
	secondInput := testCardInput()
	secondInput.Number = "5555555555554444"
	secondInput.Expiry = "09/29"
	secondInput.Label = "备用卡"
	clock = clock.Add(time.Minute)
	second, err := store.Create(secondInput)
	if err != nil {
		t.Fatalf("新增第二张: %v", err)
	}
	clock = clock.Add(time.Minute)
	if _, err := store.Reveal(first.ID); err != nil {
		t.Fatalf("reveal: %v", err)
	}
	clock = clock.Add(time.Minute)
	if _, err := store.RecordResult(second.ID, "card_declined", "", "ChatGPT Plus"); err != nil {
		t.Fatalf("记录结果: %v", err)
	}

	entries := store.AllEvents(0)
	if len(entries) != 4 {
		t.Fatalf("全库流水 = %d 条", len(entries))
	}
	if entries[0].Action != "result" || entries[0].CardID != second.ID {
		t.Fatalf("最新一条 = %+v", entries[0])
	}
	if entries[0].NumberMasked == "" || entries[0].Label != "备用卡" {
		t.Fatalf("流水条目缺卡片信息: %+v", entries[0])
	}
	actions := make([]string, 0, len(entries))
	for _, entry := range entries {
		actions = append(actions, entry.Action)
	}
	if strings.Join(actions, ",") != "result,reveal,created,created" {
		t.Fatalf("流水顺序 = %v", actions)
	}
	if limited := store.AllEvents(2); len(limited) != 2 {
		t.Fatalf("limit 未生效: %d", len(limited))
	}
}

func TestCardStoreDelete(t *testing.T) {
	store := newTestStore(t)
	created, err := store.Create(testCardInput())
	if err != nil {
		t.Fatalf("新增: %v", err)
	}
	if err := store.Delete(created.ID); err != nil {
		t.Fatalf("删除: %v", err)
	}
	if store.Count() != 0 {
		t.Fatalf("删除后剩 %d 张", store.Count())
	}
	if err := store.Delete(created.ID); !errors.Is(err, ErrCardNotFound) {
		t.Fatalf("重复删除错误 = %v", err)
	}
}

func TestCardStoreWrongKeyDetected(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cards.json")
	store, err := OpenCardStore(path)
	if err != nil {
		t.Fatalf("打开卡库: %v", err)
	}
	if _, err := store.Create(testCardInput()); err != nil {
		t.Fatalf("新增: %v", err)
	}
	other := make([]byte, cardKeySize)
	for i := range other {
		other[i] = byte(i + 1)
	}
	if _, err := OpenCardStoreWithKey(path, other); !errors.Is(err, ErrCardKeyMismatch) {
		t.Fatalf("换密钥后错误 = %v", err)
	}
}

func TestCardStoreRecordResultBranches(t *testing.T) {
	store := newTestStore(t)
	created, err := store.Create(testCardInput())
	if err != nil {
		t.Fatalf("新增: %v", err)
	}
	if _, err := store.RecordResult(created.ID, "", "", ""); err == nil {
		t.Fatal("空结果应报错")
	}

	declined, err := store.RecordResult(created.ID, "card_declined", "", "ChatGPT Plus")
	if err != nil {
		t.Fatalf("记录被拒: %v", err)
	}
	if declined.Status != CardStatusDead || declined.UsageCount != 1 || declined.LastResult != "card_declined" {
		t.Fatalf("被拒后 = %+v", declined)
	}

	required, err := store.RecordResult(created.ID, "authentication_required", ThreeDSRequired, "")
	if err != nil {
		t.Fatalf("记录 3DS: %v", err)
	}
	if required.ThreeDS != ThreeDSRequired || required.UsageCount != 2 {
		t.Fatalf("3DS 分支 = %+v", required)
	}

	paused, err := store.Update(created.ID, CardInput{Status: CardStatusPaused})
	if err != nil {
		t.Fatalf("改状态: %v", err)
	}
	ok, err := store.RecordResult(created.ID, "succeeded", ThreeDSNone, "ChatGPT Plus 成功")
	if err != nil {
		t.Fatalf("记录成功: %v", err)
	}
	if ok.Status != CardStatusPaused || paused.Status != CardStatusPaused {
		t.Fatalf("成功不该覆盖手动停用: %+v", ok)
	}

	revived, err := store.Update(created.ID, CardInput{Status: CardStatusDead})
	if err != nil {
		t.Fatalf("改回 dead: %v", err)
	}
	if revived.Status != CardStatusDead {
		t.Fatalf("期望 dead，实际 %s", revived.Status)
	}
	if back, err := store.RecordResult(created.ID, "succeeded", "", ""); err != nil {
		t.Fatalf("复活: %v", err)
	} else if back.Status != CardStatusActive {
		t.Fatalf("成功应复活 dead 卡，实际 %s", back.Status)
	}
}

func TestCardStoreNextActiveSkipsUnusable(t *testing.T) {
	store := newTestStore(t)
	clock := testClock
	store.now = func() time.Time { return clock }

	first, err := store.Create(testCardInput())
	if err != nil {
		t.Fatalf("新增: %v", err)
	}
	secondInput := testCardInput()
	secondInput.Number = "5555555555554444"
	secondInput.Expiry = "09/29"
	secondInput.Label = "备用卡"
	if _, err := store.Create(secondInput); err != nil {
		t.Fatalf("新增第二张: %v", err)
	}

	picked, err := store.NextActive()
	if err != nil {
		t.Fatalf("选卡: %v", err)
	}
	if picked.ID != first.ID {
		t.Fatalf("首次应挑最早未用的卡，实际 %s", picked.ID)
	}
	if _, err := store.RecordResult(first.ID, "authentication_required", ThreeDSRequired, ""); err != nil {
		t.Fatalf("记录使用: %v", err)
	}
	picked, err = store.NextActive()
	if err != nil {
		t.Fatalf("再选卡: %v", err)
	}
	if picked.Last4 != "4444" {
		t.Fatalf("应轮换到另一张，实际 %s", picked.Last4)
	}

	if _, err := store.Update(picked.ID, CardInput{Status: CardStatusPaused}); err != nil {
		t.Fatalf("停用: %v", err)
	}
	picked, err = store.NextActive()
	if err != nil {
		t.Fatalf("停用后再选卡: %v", err)
	}
	if picked.Last4 != "4242" {
		t.Fatalf("应回到唯一可用卡，实际 %s", picked.Last4)
	}

	if _, err := store.Update(picked.ID, CardInput{Status: CardStatusDead}); err != nil {
		t.Fatalf("置为 dead: %v", err)
	}
	if _, err := store.NextActive(); err == nil {
		t.Fatal("没有可用卡时应报错")
	}
}

func TestCardStoreListFilters(t *testing.T) {
	store := newTestStore(t)
	store.now = func() time.Time { return testClock }

	visa, err := store.Create(testCardInput())
	if err != nil {
		t.Fatalf("新增: %v", err)
	}
	masterInput := testCardInput()
	masterInput.Number = "5555555555554444"
	masterInput.Expiry = "09/29"
	masterInput.Holder = "BOB TEST"
	if _, err := store.Create(masterInput); err != nil {
		t.Fatalf("新增第二张: %v", err)
	}
	if _, err := store.Update(visa.ID, CardInput{Status: CardStatusPaused}); err != nil {
		t.Fatalf("停用: %v", err)
	}

	if cards := store.List(CardFilter{Status: CardStatusPaused}); len(cards) != 1 || cards[0].Last4 != "4242" {
		t.Fatalf("状态过滤 = %+v", cards)
	}
	if cards := store.List(CardFilter{Query: "bob"}); len(cards) != 1 || cards[0].Last4 != "4444" {
		t.Fatalf("搜索过滤 = %+v", cards)
	}
	if cards := store.List(CardFilter{}); len(cards) != 2 {
		t.Fatalf("全量 = %d 张", len(cards))
	}
}

func TestCardStoreExportWritesPlaintext(t *testing.T) {
	store := newTestStore(t)
	if _, err := store.Create(testCardInput()); err != nil {
		t.Fatalf("新增: %v", err)
	}
	out := filepath.Join(t.TempDir(), "plain.json")
	count, err := store.Export(out)
	if err != nil {
		t.Fatalf("导出: %v", err)
	}
	if count != 1 {
		t.Fatalf("导出数量 = %d", count)
	}
	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatalf("读取导出: %v", err)
	}
	if !strings.Contains(string(raw), "4242424242424242") {
		t.Fatal("导出文件应含明文卡号")
	}
	info, err := os.Stat(out)
	if err != nil {
		t.Fatalf("stat 导出: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("导出权限 = %o，期望 600", perm)
	}
	if _, err := store.Export(""); err == nil {
		t.Fatal("空导出路径应报错")
	}
}

func TestCardKeyParsing(t *testing.T) {
	key := make([]byte, cardKeySize)
	for i := range key {
		key[i] = byte(i)
	}
	hexKey := ""
	for _, value := range key {
		hexKey += hex.EncodeToString([]byte{value})
	}
	for _, raw := range []string{hexKey, "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8=", string(key)} {
		parsed, err := parseCardKey(raw)
		if err != nil {
			t.Fatalf("解析 %q: %v", raw, err)
		}
		if string(parsed) != string(key) {
			t.Fatalf("解析 %q 结果不一致", raw)
		}
	}
	if _, err := parseCardKey("too-short"); err == nil {
		t.Fatal("非法密钥应报错")
	}
}

func TestResolveExpiryFormats(t *testing.T) {
	cases := []struct {
		expiry string
		month  int
		year   int
	}{
		{"12/28", 12, 2028},
		{"12/2028", 12, 2028},
		{"01/30", 1, 2030},
	}
	for _, testCase := range cases {
		month, year, ok, err := resolveExpiry(CardInput{Expiry: testCase.expiry})
		if err != nil || !ok {
			t.Fatalf("%s 解析失败: %v", testCase.expiry, err)
		}
		if month != testCase.month || year != testCase.year {
			t.Fatalf("%s → %d/%d", testCase.expiry, month, year)
		}
	}
	if _, _, _, err := resolveExpiry(CardInput{Expiry: "12-28"}); err == nil {
		t.Fatal("错误格式应报错")
	}
	if month, year, ok, err := resolveExpiry(CardInput{}); err != nil || ok || month != 0 || year != 0 {
		t.Fatalf("空有效期应返回 ok=false，实际 %d/%d %v %v", month, year, ok, err)
	}
}
