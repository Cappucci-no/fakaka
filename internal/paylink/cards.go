package paylink

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// 卡库解决的是「卡号到底存在哪、谁能看、用哪张」这一层，不参与提链本身。
// 后续 card 直付（建 PaymentMethod → confirm → 3DS 分支）只消费这里的数据。
//
// 三条底线：
//
//  1. 卡号与 CVV 只以 AES-256-GCM 密文落盘，BIN / 后四位明文存放，够列表展示和
//     对账用，又不至于把整张卡摊在文件里。
//  2. 任何列表 / 日志输出都走 CardView（掩码后的视图），明文只在 Reveal 时返回，
//     并记一条审计事件。
//  3. 卡库文件与密钥文件都是 0600，写入走「临时文件 + rename」，避免写一半坏库。

const (
	// CardStatusActive 表示这张卡可以拿去跑直付；paused 是手动停用；dead 是被拒 /
	// 被风控后的终态，保留记录用于复盘，不再参与选卡。
	CardStatusActive = "active"
	CardStatusPaused = "paused"
	CardStatusDead   = "dead"

	// ThreeDSUnknown 是没测过，none 是实测无 3DS 直过，required 是实测会弹验证。
	ThreeDSUnknown  = "unknown"
	ThreeDSNone     = "none"
	ThreeDSRequired = "required"

	// CardKeyEnv 允许用环境变量注入卡库主密钥，优先级高于同目录的 .key 文件。
	CardKeyEnv = "PAYLINK_CARD_KEY"

	cardFileVersion = 1
	cardEventLimit  = 100
	cardKeySize     = 32
)

var (
	// ErrCardNotFound 表示卡库里没有这个 ID。
	ErrCardNotFound = errors.New("paylink: 卡不存在")
	// ErrCardKeyMismatch 表示密钥与卡库里的密文对不上，通常是换了密钥文件。
	ErrCardKeyMismatch = errors.New("paylink: 卡库密钥与现有记录不匹配")
	// ErrCardDuplicate 表示同一张卡已经录进卡库，避免重复卡被反复拿去跑链路。
	ErrCardDuplicate = errors.New("paylink: 该卡号已在卡库中")
	// ErrCardLeased 表示这张卡正被另一次直付任务占用（租约未过期）。
	ErrCardLeased = errors.New("paylink: 该卡正被其它任务占用")
)

// BillingAddress 是卡上登记的账单地址。直付时这些字段直接映射到
// billing_details[address][...]，所以单独成结构而不是拍平进 Card。
type BillingAddress struct {
	Country    string `json:"country,omitempty"`
	State      string `json:"state,omitempty"`
	PostalCode string `json:"postal_code,omitempty"`
	Line1      string `json:"line1,omitempty"`
	City       string `json:"city,omitempty"`
	Email      string `json:"email,omitempty"`
}

// IsZero 判断账单地址是否为空，用于 Update 时区分「没传」和「传了空」。
func (a BillingAddress) IsZero() bool {
	return a.Country == "" && a.State == "" && a.PostalCode == "" &&
		a.Line1 == "" && a.City == "" && a.Email == ""
}

// CardEvent 是单张卡的操作流水，管理后台与 CLI 都会往上写。
type CardEvent struct {
	At     time.Time `json:"at"`
	Action string    `json:"action"`
	Note   string    `json:"note,omitempty"`
}

// Card 是卡库里的落盘记录。NumberCipher / CVCCipher 是 base64(nonce||ciphertext)。
type Card struct {
	ID           string         `json:"id"`
	Label        string         `json:"label,omitempty"`
	Brand        string         `json:"brand"`
	Bin          string         `json:"bin"`
	Last4        string         `json:"last4"`
	NumberCipher string         `json:"number_cipher"`
	CVCCipher    string         `json:"cvc_cipher"`
	ExpMonth     int            `json:"exp_month"`
	ExpYear      int            `json:"exp_year"`
	Holder       string         `json:"holder"`
	Billing      BillingAddress `json:"billing,omitempty"`
	Status       string         `json:"status"`
	ThreeDS      string         `json:"three_ds"`
	Notes        string         `json:"notes,omitempty"`
	UsageCount   int            `json:"usage_count"`
	LastResult   string         `json:"last_result,omitempty"`
	LastUsedAt   *time.Time     `json:"last_used_at,omitempty"`
	CreatedAt    time.Time      `json:"created_at"`
	UpdatedAt    time.Time      `json:"updated_at"`
	Events       []CardEvent    `json:"events,omitempty"`
}

// CardView 是给列表 / API 用的掩码视图，任何时候都不含完整卡号与 CVV。
type CardView struct {
	ID           string         `json:"id"`
	Label        string         `json:"label,omitempty"`
	Brand        string         `json:"brand"`
	Bin          string         `json:"bin"`
	Last4        string         `json:"last4"`
	NumberMasked string         `json:"number_masked"`
	ExpMonth     int            `json:"exp_month"`
	ExpYear      int            `json:"exp_year"`
	Expiry       string         `json:"expiry"`
	Expired      bool           `json:"expired"`
	Holder       string         `json:"holder"`
	Billing      BillingAddress `json:"billing,omitempty"`
	Status       string         `json:"status"`
	ThreeDS      string         `json:"three_ds"`
	Notes        string         `json:"notes,omitempty"`
	UsageCount   int            `json:"usage_count"`
	LastResult   string         `json:"last_result,omitempty"`
	LastUsedAt   *time.Time     `json:"last_used_at,omitempty"`
	CreatedAt    time.Time      `json:"created_at"`
	UpdatedAt    time.Time      `json:"updated_at"`
}

// CardReveal 是完整卡信息，只在显式 Reveal 时返回，调用方负责不落日志。
type CardReveal struct {
	ID       string         `json:"id"`
	Brand    string         `json:"brand"`
	Number   string         `json:"number"`
	Expiry   string         `json:"expiry"`
	ExpMonth int            `json:"exp_month"`
	ExpYear  int            `json:"exp_year"`
	CVC      string         `json:"cvc"`
	Holder   string         `json:"holder"`
	Billing  BillingAddress `json:"billing,omitempty"`
	Status   string         `json:"status"`
	ThreeDS  string         `json:"three_ds"`
}

// CardInput 是新建 / 修改的入参。修改时留空的字段表示「保持原值」。
type CardInput struct {
	ID         string
	Label      string
	Number     string
	Expiry     string
	ExpMonth   int
	ExpYear    int
	CVC        string
	Holder     string
	Billing    BillingAddress
	Status     string
	ThreeDS    string
	Notes      string
	MarkResult string
}

// ParseExpiry 把卡面上的 MM/YY 或 MM/YYYY 解析成月份与四位年份。
func ParseExpiry(raw string) (month, year int, err error) {
	month, year, ok, err := resolveExpiry(CardInput{Expiry: raw})
	if err != nil {
		return 0, 0, err
	}
	if !ok {
		return 0, 0, errors.New("paylink: 有效期不能为空（MM/YY）")
	}
	return month, year, nil
}

// NormalizeCardNumber 去掉空格与连字符并做 Luhn 校验，返回纯数字卡号。
func NormalizeCardNumber(raw string) (string, error) { return normalizeCardNumber(raw) }

// NormalizeCVC 按卡组织校验 CVV 位数（Amex 4 位，其余 3 位）。
func NormalizeCVC(raw, brand string) (string, error) { return normalizeCVC(raw, brand) }

// CardFilter 是列表过滤条件，空字段表示不过滤。
type CardFilter struct {
	Status string
	Query  string
}

// CardStore 是卡库句柄，并发安全。所有方法内部持锁，调用方不需要额外同步。
type CardStore struct {
	path   string
	cipher *CardCipher
	mu     sync.Mutex
	cards  []*Card
	now    func() time.Time
}

// cardStoreFile 是落盘格式，带版本号方便以后迁移。
type cardStoreFile struct {
	Version int     `json:"version"`
	Cards   []*Card `json:"cards"`
}

// OpenCardStore 打开（或新建）卡库。密钥来源优先级：环境变量 PAYLINK_CARD_KEY >
// 卡库同目录的 <file>.key 文件 > 自动生成一份 0600 的新密钥。
func OpenCardStore(path string) (*CardStore, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("paylink: 卡库路径为空")
	}
	if raw := strings.TrimSpace(os.Getenv(CardKeyEnv)); raw != "" {
		key, err := parseCardKey(raw)
		if err != nil {
			return nil, err
		}
		return openCardStore(path, key)
	}
	keyPath := path + ".key"
	key, err := loadOrCreateCardKey(keyPath)
	if err != nil {
		return nil, err
	}
	return openCardStore(path, key)
}

// OpenCardStoreWithKey 用给定密钥打开卡库，主要给测试与外部密钥管理使用。
func OpenCardStoreWithKey(path string, key []byte) (*CardStore, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("paylink: 卡库路径为空")
	}
	if len(key) != cardKeySize {
		return nil, fmt.Errorf("paylink: 卡库密钥长度必须是 %d 字节，当前 %d", cardKeySize, len(key))
	}
	return openCardStore(path, key)
}

// DefaultCardStorePath 给出 CLI 未显式指定 -cards 时使用的路径。
func DefaultCardStorePath() string {
	if raw := strings.TrimSpace(os.Getenv("PAYLINK_CARDS")); raw != "" {
		return raw
	}
	return "cards.json"
}

func openCardStore(path string, key []byte) (*CardStore, error) {
	cipher, err := NewCardCipher(key)
	if err != nil {
		return nil, err
	}
	store := &CardStore{path: path, cipher: cipher, now: time.Now}
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return store, nil
		}
		return nil, fmt.Errorf("读取卡库 %s: %w", path, err)
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return store, nil
	}
	var file cardStoreFile
	if err := json.Unmarshal(raw, &file); err != nil {
		// 兼容早期直接把 []Card 写盘的手工文件。
		var legacy []*Card
		if legacyErr := json.Unmarshal(raw, &legacy); legacyErr != nil {
			return nil, fmt.Errorf("解析卡库 %s: %w", path, err)
		}
		file.Cards = legacy
	}
	for _, card := range file.Cards {
		if card != nil {
			store.cards = append(store.cards, card)
		}
	}
	if len(store.cards) > 0 {
		if _, err := store.cipher.Open(store.cards[0].NumberCipher); err != nil {
			return nil, fmt.Errorf("%w：%s", ErrCardKeyMismatch, path)
		}
	}
	return store, nil
}

// Path 返回卡库文件路径，供 CLI / 后台展示。
func (s *CardStore) Path() string { return s.path }

// Count 返回卡库里的卡片数量。
func (s *CardStore) Count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.cards)
}

// List 返回按创建时间倒序排列的掩码视图。
func (s *CardStore) List(filter CardFilter) []CardView {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	query := strings.ToLower(strings.TrimSpace(filter.Query))
	out := make([]CardView, 0, len(s.cards))
	for _, card := range s.cards {
		if filter.Status != "" && card.Status != filter.Status {
			continue
		}
		if query != "" && !card.matches(query) {
			continue
		}
		out = append(out, card.view(now))
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out
}

// LeaseNext 在文件版卡库里退化为普通选卡：CLI 与后台不同时运行，
// 跨进程租约由库版实现负责。
func (s *CardStore) LeaseNext(_ string, _ time.Duration) (CardView, error) { return s.NextActive() }

// Lease 在文件版卡库里只做可用性校验，不维护租约状态。
func (s *CardStore) Lease(id, _ string, _ time.Duration) (CardView, error) {
	view, err := s.Get(id)
	if err != nil {
		return CardView{}, err
	}
	if view.Status != CardStatusActive || view.Expired {
		return CardView{}, fmt.Errorf("%w：%s", ErrCardLeased, id)
	}
	return view, nil
}

// ReleaseIfOwner 在文件版卡库里没有实际租约可释放。
func (s *CardStore) ReleaseIfOwner(_, _ string) error { return nil }

// Get 按 ID 返回掩码视图。// Get 按 ID 返回掩码视图。
func (s *CardStore) Get(id string) (CardView, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	card, err := s.findLocked(id)
	if err != nil {
		return CardView{}, err
	}
	return card.view(s.now()), nil
}

// Events 返回单卡的审计流水（旧 → 新），供后台与 CLI 复盘。
func (s *CardStore) Events(id string) ([]CardEvent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	card, err := s.findLocked(id)
	if err != nil {
		return nil, err
	}
	out := make([]CardEvent, len(card.Events))
	copy(out, card.Events)
	return out, nil
}

// CardEventEntry 是跨卡聚合后的流水条目，供后台「审计流水」视图使用。
type CardEventEntry struct {
	CardID       string    `json:"card_id"`
	Label        string    `json:"label,omitempty"`
	NumberMasked string    `json:"number_masked"`
	At           time.Time `json:"at"`
	Action       string    `json:"action"`
	Note         string    `json:"note,omitempty"`
}

// AllEvents 把所有卡的审计流水按时间倒序合并，limit <= 0 时默认 200 条。
func (s *CardStore) AllEvents(limit int) []CardEventEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	if limit <= 0 {
		limit = 200
	}
	entries := make([]CardEventEntry, 0, limit)
	for _, card := range s.cards {
		masked := MaskCardNumber(card.Brand, card.Last4)
		for _, event := range card.Events {
			entries = append(entries, CardEventEntry{
				CardID:       card.ID,
				Label:        card.Label,
				NumberMasked: masked,
				At:           event.At,
				Action:       event.Action,
				Note:         event.Note,
			})
		}
	}
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].At.After(entries[j].At) })
	if len(entries) > limit {
		entries = entries[:limit]
	}
	return entries
}

// PreparedCard 是新建卡片的规范化结果。文件版与库版卡池共用这一套校验与派生，
// 避免两个存储实现各写一遍 Luhn / 有效期 / CVV / 卡组织规则。
type PreparedCard struct {
	Number   string
	Brand    string
	BIN      string
	Last4    string
	CVC      string
	ExpMonth int
	ExpYear  int
	Holder   string
	Status   string
	ThreeDS  string
	Billing  BillingAddress
}

// PrepareCardCreate 校验新卡必填项并派生品牌、BIN、后四位；now 用于过期判断。
func PrepareCardCreate(in CardInput, now time.Time) (PreparedCard, error) {
	number, err := normalizeCardNumber(in.Number)
	if err != nil {
		return PreparedCard{}, err
	}
	month, year, ok, err := resolveExpiry(in)
	if err != nil {
		return PreparedCard{}, err
	}
	if !ok {
		return PreparedCard{}, errors.New("paylink: 有效期不能为空（MM/YY）")
	}
	if err := validateExpiry(month, year, now); err != nil {
		return PreparedCard{}, err
	}
	brand := DetectBrand(number)
	cvc, err := normalizeCVC(in.CVC, brand)
	if err != nil {
		return PreparedCard{}, err
	}
	holder := strings.TrimSpace(in.Holder)
	if holder == "" {
		return PreparedCard{}, errors.New("paylink: 持卡人姓名不能为空（卡面印的拼音）")
	}
	status, err := parseCardStatus(in.Status)
	if err != nil {
		return PreparedCard{}, err
	}
	threeDS, err := parseThreeDS(in.ThreeDS)
	if err != nil {
		return PreparedCard{}, err
	}
	billing := in.Billing.cleaned()
	if billing.Country != "" && len(billing.Country) != 2 {
		return PreparedCard{}, fmt.Errorf("paylink: 账单国家必须是两位 ISO 码，当前 %q", billing.Country)
	}
	return PreparedCard{
		Number:   number,
		Brand:    brand,
		BIN:      binOf(number),
		Last4:    last4Of(number),
		CVC:      cvc,
		ExpMonth: month,
		ExpYear:  year,
		Holder:   holder,
		Status:   status,
		ThreeDS:  threeDS,
		Billing:  billing,
	}, nil
}

// CardPatch 是局部更新的规范化结果：只描述用户显式传入的字段，两个存储实现
// 各自把 patch 应用到自己的记录上，不再各自重新实现一遍校验。
type CardPatch struct {
	HasNumber bool
	Number    string
	Brand     string
	BIN       string
	Last4     string

	HasCVC bool
	CVC    string

	HasExpiry bool
	ExpMonth  int
	ExpYear   int

	HasHolder bool
	Holder    string

	HasBilling bool
	Billing    BillingAddress

	HasLabel bool
	Label    string

	HasStatus bool
	Status    string

	HasThreeDS bool
	ThreeDS    string

	HasNotes bool
	Notes    string

	// Changed 是给审计流水用的字段名清单（"卡号、状态=paused"）。
	Changed []string
}

// PrepareCardPatch 校验局部更新入参。currentBrand 用于未换卡号时的 CVV 位数判断。
func PrepareCardPatch(in CardInput, currentBrand string, now time.Time) (CardPatch, error) {
	patch := CardPatch{}
	if raw := strings.TrimSpace(in.Number); raw != "" {
		number, err := normalizeCardNumber(raw)
		if err != nil {
			return CardPatch{}, err
		}
		patch.HasNumber = true
		patch.Number = number
		patch.Brand = DetectBrand(number)
		patch.BIN = binOf(number)
		patch.Last4 = last4Of(number)
		patch.Changed = append(patch.Changed, "卡号")
	}
	cvcBrand := currentBrand
	if patch.HasNumber {
		cvcBrand = patch.Brand
	}
	if raw := strings.TrimSpace(in.CVC); raw != "" {
		cvc, err := normalizeCVC(raw, cvcBrand)
		if err != nil {
			return CardPatch{}, err
		}
		patch.HasCVC = true
		patch.CVC = cvc
		patch.Changed = append(patch.Changed, "CVV")
	}
	if month, year, ok, err := resolveExpiry(in); err != nil {
		return CardPatch{}, err
	} else if ok {
		if err := validateExpiry(month, year, now); err != nil {
			return CardPatch{}, err
		}
		patch.HasExpiry = true
		patch.ExpMonth, patch.ExpYear = month, year
		patch.Changed = append(patch.Changed, "有效期")
	}
	if value := strings.TrimSpace(in.Holder); value != "" {
		patch.HasHolder = true
		patch.Holder = value
		patch.Changed = append(patch.Changed, "持卡人")
	}
	if !in.Billing.IsZero() {
		patch.HasBilling = true
		patch.Billing = in.Billing.cleaned()
		patch.Changed = append(patch.Changed, "账单地址")
	}
	if value := strings.TrimSpace(in.Label); value != "" {
		patch.HasLabel = true
		patch.Label = value
		patch.Changed = append(patch.Changed, "备注名")
	}
	if value := strings.TrimSpace(in.Status); value != "" {
		status, err := parseCardStatus(value)
		if err != nil {
			return CardPatch{}, err
		}
		patch.HasStatus = true
		patch.Status = status
		patch.Changed = append(patch.Changed, "状态="+status)
	}
	if value := strings.TrimSpace(in.ThreeDS); value != "" {
		threeDS, err := parseThreeDS(value)
		if err != nil {
			return CardPatch{}, err
		}
		patch.HasThreeDS = true
		patch.ThreeDS = threeDS
		patch.Changed = append(patch.Changed, "3DS="+threeDS)
	}
	if value := strings.TrimSpace(in.Notes); value != "" {
		patch.HasNotes = true
		patch.Notes = value
		patch.Changed = append(patch.Changed, "备注")
	}
	return patch, nil
}

// Create 校验并新增一张卡，落盘成功后才返回视图。
func (s *CardStore) Create(in CardInput) (CardView, error) {
	prepared, err := PrepareCardCreate(in, s.now())
	if err != nil {
		return CardView{}, err
	}
	numberCipher, err := s.cipher.Seal(prepared.Number)
	if err != nil {
		return CardView{}, err
	}
	cvcCipher, err := s.cipher.Seal(prepared.CVC)
	if err != nil {
		return CardView{}, err
	}
	now := s.now()
	card := &Card{
		ID:           newCardID(),
		Label:        strings.TrimSpace(in.Label),
		Brand:        prepared.Brand,
		Bin:          prepared.BIN,
		Last4:        prepared.Last4,
		NumberCipher: numberCipher,
		CVCCipher:    cvcCipher,
		ExpMonth:     prepared.ExpMonth,
		ExpYear:      prepared.ExpYear,
		Holder:       prepared.Holder,
		Billing:      prepared.Billing,
		Status:       prepared.Status,
		ThreeDS:      prepared.ThreeDS,
		Notes:        strings.TrimSpace(in.Notes),
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	card.appendEvent(now, "created", fmt.Sprintf("%s %s 后四位 %s", card.Brand, card.Bin, card.Last4))

	s.mu.Lock()
	defer s.mu.Unlock()
	if duplicate, err := s.duplicateLocked(prepared.Number, ""); err != nil {
		return CardView{}, err
	} else if duplicate != nil {
		return CardView{}, fmt.Errorf("%w：%s（%s 后四位 %s）", ErrCardDuplicate, duplicate.ID, duplicate.Brand, duplicate.Last4)
	}
	s.cards = append(s.cards, card)
	if err := s.saveLocked(); err != nil {
		s.cards = s.cards[:len(s.cards)-1]
		return CardView{}, err
	}
	return card.view(now), nil
}

// duplicateLocked 用明文卡号与库内其它卡比对；skipID 用于排除正在修改的卡自己。
func (s *CardStore) duplicateLocked(number, skipID string) (*Card, error) {
	for _, existing := range s.cards {
		if existing.ID == skipID {
			continue
		}
		plain, err := s.cipher.Open(existing.NumberCipher)
		if err != nil {
			return nil, err
		}
		if plain == number {
			return existing, nil
		}
	}
	return nil, nil
}

// Update 局部更新：空字段保持原值，卡号 / CVV / 有效期传了才替换。
func (s *CardStore) Update(id string, in CardInput) (CardView, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	card, err := s.findLocked(id)
	if err != nil {
		return CardView{}, err
	}
	now := s.now()
	patch, err := PrepareCardPatch(in, card.Brand, now)
	if err != nil {
		return CardView{}, err
	}
	if len(patch.Changed) == 0 {
		return card.view(now), nil
	}
	if patch.HasNumber {
		if duplicate, err := s.duplicateLocked(patch.Number, card.ID); err != nil {
			return CardView{}, err
		} else if duplicate != nil {
			return CardView{}, fmt.Errorf("%w：%s（%s 后四位 %s）", ErrCardDuplicate, duplicate.ID, duplicate.Brand, duplicate.Last4)
		}
		sealed, err := s.cipher.Seal(patch.Number)
		if err != nil {
			return CardView{}, err
		}
		card.NumberCipher = sealed
		card.Brand = patch.Brand
		card.Bin = patch.BIN
		card.Last4 = patch.Last4
	}
	if patch.HasCVC {
		sealed, err := s.cipher.Seal(patch.CVC)
		if err != nil {
			return CardView{}, err
		}
		card.CVCCipher = sealed
	}
	if patch.HasExpiry {
		card.ExpMonth, card.ExpYear = patch.ExpMonth, patch.ExpYear
	}
	if patch.HasHolder {
		card.Holder = patch.Holder
	}
	if patch.HasBilling {
		card.Billing = mergeBilling(card.Billing, patch.Billing)
	}
	if patch.HasLabel {
		card.Label = patch.Label
	}
	if patch.HasStatus {
		card.Status = patch.Status
	}
	if patch.HasThreeDS {
		card.ThreeDS = patch.ThreeDS
	}
	if patch.HasNotes {
		card.Notes = patch.Notes
	}
	card.UpdatedAt = now
	note := strings.Join(patch.Changed, "、")
	if patch.HasNumber {
		note += "（后四位 " + card.Last4 + "）"
	}
	card.appendEvent(now, "updated", note)
	if err := s.saveLocked(); err != nil {
		return CardView{}, err
	}
	return card.view(now), nil
}

// Delete 从卡库移除一张卡。
func (s *CardStore) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	index := -1
	for i, card := range s.cards {
		if card.ID == id {
			index = i
			break
		}
	}
	if index < 0 {
		return fmt.Errorf("%w：%s", ErrCardNotFound, id)
	}
	removed := s.cards[index]
	s.cards = append(s.cards[:index], s.cards[index+1:]...)
	if err := s.saveLocked(); err != nil {
		s.cards = append(s.cards[:index], append([]*Card{removed}, s.cards[index:]...)...)
		return err
	}
	return nil
}

// Reveal 返回完整卡号与 CVV，并记一条 reveal 事件。调用方必须保证不落日志。
func (s *CardStore) Reveal(id string) (CardReveal, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	card, err := s.findLocked(id)
	if err != nil {
		return CardReveal{}, err
	}
	number, err := s.cipher.Open(card.NumberCipher)
	if err != nil {
		return CardReveal{}, err
	}
	cvc, err := s.cipher.Open(card.CVCCipher)
	if err != nil {
		return CardReveal{}, err
	}
	now := s.now()
	card.appendEvent(now, "reveal", "读取明文卡号")
	card.UpdatedAt = now
	if err := s.saveLocked(); err != nil {
		return CardReveal{}, err
	}
	return CardReveal{
		ID:       card.ID,
		Brand:    card.Brand,
		Number:   number,
		Expiry:   card.expiry(),
		ExpMonth: card.ExpMonth,
		ExpYear:  card.ExpYear,
		CVC:      cvc,
		Holder:   card.Holder,
		Billing:  card.Billing,
		Status:   card.Status,
		ThreeDS:  card.ThreeDS,
	}, nil
}

// RecordResult 记录一次直付结果：成功、被拒、3DS 分支都走这里，供后续挑卡与复盘。
func (s *CardStore) RecordResult(id, result, threeDS, note string) (CardView, error) {
	result = strings.TrimSpace(result)
	if result == "" {
		return CardView{}, errors.New("paylink: 结果不能为空（succeeded / card_declined / authentication_required …）")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	card, err := s.findLocked(id)
	if err != nil {
		return CardView{}, err
	}
	now := s.now()
	card.UsageCount++
	card.LastResult = result
	card.LastUsedAt = &now
	if value := strings.TrimSpace(threeDS); value != "" {
		parsed, err := parseThreeDS(value)
		if err != nil {
			return CardView{}, err
		}
		card.ThreeDS = parsed
	}
	// 被拒的卡直接转 dead，避免后面选卡时又把它拖进链路；成功只复活原本是 dead 的
	// 卡，手动 paused 的卡不会被一次成功悄悄改回可用。
	switch result {
	case "card_declined", "expired_card", "lost_card", "stolen_card", "pickup_card":
		card.Status = CardStatusDead
	case "succeeded":
		if card.Status == CardStatusDead {
			card.Status = CardStatusActive
		}
	}
	card.UpdatedAt = now
	detail := result
	if card.ThreeDS != "" {
		detail += " 3DS=" + card.ThreeDS
	}
	if strings.TrimSpace(note) != "" {
		detail += " " + strings.TrimSpace(note)
	}
	card.appendEvent(now, "result", detail)
	if err := s.saveLocked(); err != nil {
		return CardView{}, err
	}
	return card.view(now), nil
}

// NextActive 挑一张可用的卡：状态 active、未过期，按最久未用优先。
func (s *CardStore) NextActive() (CardView, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	var chosen *Card
	for _, card := range s.cards {
		if card.Status != CardStatusActive {
			continue
		}
		if validateExpiry(card.ExpMonth, card.ExpYear, now) != nil {
			continue
		}
		if chosen == nil {
			chosen = card
			continue
		}
		if chosen.LastUsedAt == nil {
			continue
		}
		if card.LastUsedAt == nil || card.LastUsedAt.Before(*chosen.LastUsedAt) {
			chosen = card
		}
	}
	if chosen == nil {
		return CardView{}, errors.New("paylink: 卡库里没有可用卡（active 且未过期）")
	}
	return chosen.view(now), nil
}

// Export 把明文卡库导出到 path（0600），供直付脚本读取；导出本身也记事件。
func (s *CardStore) Export(path string) (int, error) {
	if strings.TrimSpace(path) == "" {
		return 0, errors.New("paylink: 导出路径为空")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	type exportCard struct {
		ID      string         `json:"id"`
		Label   string         `json:"label,omitempty"`
		Brand   string         `json:"brand"`
		Bin     string         `json:"bin"`
		Number  string         `json:"number"`
		Expiry  string         `json:"expiry"`
		CVC     string         `json:"cvc"`
		Holder  string         `json:"holder"`
		Billing BillingAddress `json:"billing,omitempty"`
		Status  string         `json:"status"`
		ThreeDS string         `json:"three_ds"`
	}
	out := make([]exportCard, 0, len(s.cards))
	for _, card := range s.cards {
		number, err := s.cipher.Open(card.NumberCipher)
		if err != nil {
			return 0, err
		}
		cvc, err := s.cipher.Open(card.CVCCipher)
		if err != nil {
			return 0, err
		}
		out = append(out, exportCard{
			ID: card.ID, Label: card.Label, Brand: card.Brand, Bin: card.Bin,
			Number: number, Expiry: card.expiry(), CVC: cvc, Holder: card.Holder,
			Billing: card.Billing, Status: card.Status, ThreeDS: card.ThreeDS,
		})
		card.appendEvent(now, "export", filepath.Base(path))
		card.UpdatedAt = now
	}
	raw, err := json.MarshalIndent(struct {
		Version    int          `json:"version"`
		ExportedAt time.Time    `json:"exported_at"`
		Cards      []exportCard `json:"cards"`
	}{Version: cardFileVersion, ExportedAt: now, Cards: out}, "", "  ")
	if err != nil {
		return 0, fmt.Errorf("编码导出结果: %w", err)
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return 0, fmt.Errorf("创建导出目录 %s: %w", dir, err)
		}
	}
	if err := writeFileAtomic(path, append(raw, '\n')); err != nil {
		return 0, err
	}
	if err := s.saveLocked(); err != nil {
		return 0, err
	}
	return len(out), nil
}

func (s *CardStore) findLocked(id string) (*Card, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, errors.New("paylink: 缺少卡片 ID")
	}
	for _, card := range s.cards {
		if card.ID == id {
			return card, nil
		}
	}
	return nil, fmt.Errorf("%w：%s", ErrCardNotFound, id)
}

func (s *CardStore) saveLocked() error {
	file := cardStoreFile{Version: cardFileVersion, Cards: s.cards}
	raw, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		return fmt.Errorf("编码卡库: %w", err)
	}
	if dir := filepath.Dir(s.path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("创建卡库目录 %s: %w", dir, err)
		}
	}
	if err := writeFileAtomic(s.path, append(raw, '\n')); err != nil {
		return err
	}
	return nil
}

func (c *Card) view(now time.Time) CardView {
	return CardView{
		ID:           c.ID,
		Label:        c.Label,
		Brand:        c.Brand,
		Bin:          c.Bin,
		Last4:        c.Last4,
		NumberMasked: MaskCardNumber(c.Brand, c.Last4),
		ExpMonth:     c.ExpMonth,
		ExpYear:      c.ExpYear,
		Expiry:       c.expiry(),
		Expired:      validateExpiry(c.ExpMonth, c.ExpYear, now) != nil,
		Holder:       c.Holder,
		Billing:      c.Billing,
		Status:       c.Status,
		ThreeDS:      c.ThreeDS,
		Notes:        c.Notes,
		UsageCount:   c.UsageCount,
		LastResult:   c.LastResult,
		LastUsedAt:   c.LastUsedAt,
		CreatedAt:    c.CreatedAt,
		UpdatedAt:    c.UpdatedAt,
	}
}

func (c *Card) expiry() string {
	return fmt.Sprintf("%02d/%02d", c.ExpMonth, c.ExpYear%100)
}

func (c *Card) matches(query string) bool {
	for _, field := range []string{c.ID, c.Label, c.Bin, c.Last4, c.Holder, c.Notes, c.Billing.State, c.Billing.PostalCode} {
		if strings.Contains(strings.ToLower(field), query) {
			return true
		}
	}
	return false
}

func (c *Card) appendEvent(now time.Time, action, note string) {
	c.Events = append(c.Events, CardEvent{At: now, Action: action, Note: note})
	if len(c.Events) > cardEventLimit {
		c.Events = c.Events[len(c.Events)-cardEventLimit:]
	}
}

// normalizeCardNumber 去掉空格与连字符，校验纯数字、长度与 Luhn。
func normalizeCardNumber(raw string) (string, error) {
	var digits strings.Builder
	for _, char := range raw {
		switch {
		case char >= '0' && char <= '9':
			digits.WriteRune(char)
		case char == ' ' || char == '-' || char == '\t':
			continue
		default:
			return "", fmt.Errorf("paylink: 卡号含非法字符 %q", char)
		}
	}
	number := digits.String()
	if len(number) < 12 || len(number) > 19 {
		return "", fmt.Errorf("paylink: 卡号长度异常（%d 位）", len(number))
	}
	if !luhnValid(number) {
		return "", errors.New("paylink: 卡号未通过 Luhn 校验，检查是否抄错")
	}
	return number, nil
}

func normalizeCVC(raw, brand string) (string, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return "", errors.New("paylink: CVV 不能为空")
	}
	for _, char := range value {
		if char < '0' || char > '9' {
			return "", fmt.Errorf("paylink: CVV 必须是纯数字，当前 %q", value)
		}
	}
	if brand == "amex" {
		if len(value) != 4 {
			return "", fmt.Errorf("paylink: American Express 的 CVV 是 4 位，当前 %d 位", len(value))
		}
		return value, nil
	}
	if len(value) != 3 {
		return "", fmt.Errorf("paylink: CVV 是 3 位，当前 %d 位", len(value))
	}
	return value, nil
}

// resolveExpiry 支持 MM/YY、MM/YYYY 两种写法，也接受显式的 ExpMonth / ExpYear。
func resolveExpiry(in CardInput) (month, year int, ok bool, err error) {
	if in.ExpMonth != 0 || in.ExpYear != 0 {
		if in.ExpMonth < 1 || in.ExpMonth > 12 {
			return 0, 0, false, fmt.Errorf("paylink: 有效期月份非法 %d", in.ExpMonth)
		}
		year = in.ExpYear
		if year < 100 {
			year += 2000
		}
		if year < 2000 || year > 2100 {
			return 0, 0, false, fmt.Errorf("paylink: 有效期年份非法 %d", in.ExpYear)
		}
		return in.ExpMonth, year, true, nil
	}
	raw := strings.TrimSpace(in.Expiry)
	if raw == "" {
		return 0, 0, false, nil
	}
	raw = strings.ReplaceAll(raw, " ", "")
	parts := strings.Split(raw, "/")
	if len(parts) != 2 {
		return 0, 0, false, fmt.Errorf("paylink: 有效期格式应为 MM/YY，当前 %q", in.Expiry)
	}
	monthValue, err := strconv.Atoi(parts[0])
	if err != nil || monthValue < 1 || monthValue > 12 {
		return 0, 0, false, fmt.Errorf("paylink: 有效期月份非法 %q", parts[0])
	}
	yearValue, err := strconv.Atoi(parts[1])
	if err != nil {
		return 0, 0, false, fmt.Errorf("paylink: 有效期年份非法 %q", parts[1])
	}
	switch len(parts[1]) {
	case 2:
		yearValue += 2000
	case 4:
	default:
		return 0, 0, false, fmt.Errorf("paylink: 有效期年份应为 2 位或 4 位，当前 %q", parts[1])
	}
	if yearValue < 2000 || yearValue > 2100 {
		return 0, 0, false, fmt.Errorf("paylink: 有效期年份非法 %d", yearValue)
	}
	return monthValue, yearValue, true, nil
}

func validateExpiry(month, year int, now time.Time) error {
	if month < 1 || month > 12 {
		return fmt.Errorf("paylink: 有效期月份非法 %d", month)
	}
	if year < now.Year() || (year == now.Year() && month < int(now.Month())) {
		return fmt.Errorf("paylink: 卡已过期（%02d/%02d）", month, year%100)
	}
	return nil
}

// DetectBrand 按 IIN 段判卡组织，判不出的返回 unknown（不影响后续手填）。
func DetectBrand(number string) string {
	digits := onlyDigits(number)
	if len(digits) < 4 {
		return "unknown"
	}
	if strings.HasPrefix(digits, "4") {
		return "visa"
	}
	head2, _ := strconv.Atoi(digits[:2])
	head4, _ := strconv.Atoi(digits[:4])
	switch {
	case head2 >= 51 && head2 <= 55, head4 >= 2221 && head4 <= 2720:
		return "mastercard"
	case head2 == 34 || head2 == 37:
		return "amex"
	case head4 >= 3528 && head4 <= 3589:
		return "jcb"
	case head2 == 62:
		return "unionpay"
	case head2 == 65, strings.HasPrefix(digits, "6011"), head4 >= 6440 && head4 <= 6499:
		return "discover"
	case head2 == 36 || head2 == 38:
		return "diners"
	default:
		return "unknown"
	}
}

// MaskCardNumber 生成列表展示用的掩码卡号，例：mastercard •••• •••• •••• 4242。
func MaskCardNumber(brand, last4 string) string {
	groups := "•••• •••• •••• "
	if brand == "amex" {
		groups = "•••• •••••• •"
	}
	if last4 == "" {
		last4 = "----"
	}
	return groups + last4
}

func binOf(number string) string {
	if len(number) <= 6 {
		return number
	}
	return number[:6]
}

func last4Of(number string) string {
	if len(number) <= 4 {
		return number
	}
	return number[len(number)-4:]
}

func onlyDigits(raw string) string {
	var out strings.Builder
	for _, char := range raw {
		if char >= '0' && char <= '9' {
			out.WriteRune(char)
		}
	}
	return out.String()
}

// luhnValid 是标准 Luhn 校验，抄错一位通常就过不了。
func luhnValid(number string) bool {
	sum := 0
	double := false
	for i := len(number) - 1; i >= 0; i-- {
		digit := int(number[i] - '0')
		if double {
			digit *= 2
			if digit > 9 {
				digit -= 9
			}
		}
		sum += digit
		double = !double
	}
	return sum%10 == 0
}

func (a BillingAddress) cleaned() BillingAddress {
	a.Country = strings.ToUpper(strings.TrimSpace(a.Country))
	a.State = strings.TrimSpace(a.State)
	a.PostalCode = strings.TrimSpace(a.PostalCode)
	a.Line1 = strings.TrimSpace(a.Line1)
	a.City = strings.TrimSpace(a.City)
	a.Email = strings.TrimSpace(a.Email)
	return a
}

func mergeBilling(base, patch BillingAddress) BillingAddress {
	patch = patch.cleaned()
	if patch.Country != "" {
		base.Country = patch.Country
	}
	if patch.State != "" {
		base.State = patch.State
	}
	if patch.PostalCode != "" {
		base.PostalCode = patch.PostalCode
	}
	if patch.Line1 != "" {
		base.Line1 = patch.Line1
	}
	if patch.City != "" {
		base.City = patch.City
	}
	if patch.Email != "" {
		base.Email = patch.Email
	}
	return base
}

func parseCardStatus(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", CardStatusActive, "正常", "可用":
		return CardStatusActive, nil
	case CardStatusPaused, "停用", "暂停":
		return CardStatusPaused, nil
	case CardStatusDead, "废卡", "死卡", "失效":
		return CardStatusDead, nil
	default:
		return "", fmt.Errorf("paylink: 未知卡状态 %q（active / paused / dead）", raw)
	}
}

func parseThreeDS(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", ThreeDSUnknown, "未测":
		return ThreeDSUnknown, nil
	case ThreeDSNone, "无", "无3ds", "no":
		return ThreeDSNone, nil
	case ThreeDSRequired, "有", "有3ds", "yes":
		return ThreeDSRequired, nil
	default:
		return "", fmt.Errorf("paylink: 未知 3DS 标记 %q（unknown / none / required）", raw)
	}
}

func parseCardKey(raw string) ([]byte, error) {
	trimmed := strings.TrimSpace(raw)
	if decoded, err := hex.DecodeString(trimmed); err == nil && len(decoded) == cardKeySize {
		return decoded, nil
	}
	if decoded, err := base64.StdEncoding.DecodeString(trimmed); err == nil && len(decoded) == cardKeySize {
		return decoded, nil
	}
	if decoded, err := base64.RawStdEncoding.DecodeString(trimmed); err == nil && len(decoded) == cardKeySize {
		return decoded, nil
	}
	if len(trimmed) == cardKeySize {
		return []byte(trimmed), nil
	}
	return nil, fmt.Errorf("paylink: %s 必须是 %d 字节原文、64 位 hex 或 base64", CardKeyEnv, cardKeySize)
}

// loadOrCreateCardKey 读取已有密钥文件，没有就生成一份并落 0600。
func loadOrCreateCardKey(path string) ([]byte, error) {
	raw, err := os.ReadFile(path)
	if err == nil {
		return parseCardKey(string(raw))
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("读取卡库密钥 %s: %w", path, err)
	}
	key := make([]byte, cardKeySize)
	if _, err := rand.Read(key); err != nil {
		return nil, fmt.Errorf("paylink: 生成卡库密钥失败: %w", err)
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, fmt.Errorf("创建密钥目录 %s: %w", dir, err)
		}
	}
	encoded := base64.StdEncoding.EncodeToString(key)
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return loadOrCreateCardKey(path)
		}
		return nil, fmt.Errorf("写入卡库密钥 %s: %w", path, err)
	}
	defer file.Close()
	if _, err := file.WriteString(encoded + "\n"); err != nil {
		return nil, fmt.Errorf("写入卡库密钥 %s: %w", path, err)
	}
	return key, nil
}

// writeFileAtomic 先写同目录临时文件再 rename，避免写一半留下坏库。
func writeFileAtomic(path string, payload []byte) error {
	temp := path + ".tmp"
	if err := os.WriteFile(temp, payload, 0o600); err != nil {
		return fmt.Errorf("写入 %s: %w", temp, err)
	}
	if err := os.Rename(temp, path); err != nil {
		return fmt.Errorf("替换 %s: %w", path, err)
	}
	return nil
}

func newCardID() string {
	buf := make([]byte, 6)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("card_%d", time.Now().UnixNano())
	}
	return "card_" + hex.EncodeToString(buf)
}

// 这个文件把卡库用到的密码学与校验逻辑导出给其它存储实现（例如主站的 SQLite 卡表），
// 保证文件版卡库与库版卡库用完全相同的算法、密钥格式与校验规则。

// CardCipher 复用卡库同一套 AES-256-GCM 参数。
type CardCipher struct {
	aead cipher.AEAD
}

// NewCardCipher 用 32 字节主密钥构造加解密器。
func NewCardCipher(key []byte) (*CardCipher, error) {
	if len(key) != cardKeySize {
		return nil, fmt.Errorf("paylink: 卡库密钥长度必须是 %d 字节，当前 %d", cardKeySize, len(key))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("paylink: 初始化卡库密钥失败: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("paylink: 初始化卡库密钥失败: %w", err)
	}
	return &CardCipher{aead: aead}, nil
}

// LoadCardKey 读取主密钥：优先环境变量 PAYLINK_CARD_KEY，其次 keyFile；不会新建密钥文件
// （库版卡库的主密钥必须显式提供，避免换机后悄悄生成新密钥读不出旧数据）。
func LoadCardKey(keyFile string) ([]byte, error) {
	if raw := strings.TrimSpace(os.Getenv(CardKeyEnv)); raw != "" {
		return parseCardKey(raw)
	}
	if strings.TrimSpace(keyFile) == "" {
		return nil, fmt.Errorf("paylink: 未提供卡库主密钥（设置 %s 或指定 key 文件）", CardKeyEnv)
	}
	raw, err := os.ReadFile(keyFile)
	if err != nil {
		return nil, fmt.Errorf("读取卡库密钥 %s: %w", keyFile, err)
	}
	return parseCardKey(string(raw))
}

// Seal 加密单个字段，输出 base64(nonce||ciphertext)。
func (c *CardCipher) Seal(plain string) (string, error) {
	if c == nil {
		return "", errors.New("paylink: 卡库密钥未初始化")
	}
	nonce := make([]byte, c.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", fmt.Errorf("paylink: 生成随机数失败: %w", err)
	}
	sealed := c.aead.Seal(nil, nonce, []byte(plain), nil)
	return base64.RawStdEncoding.EncodeToString(append(nonce, sealed...)), nil
}

// Open 解密单个字段。
func (c *CardCipher) Open(raw string) (string, error) {
	if c == nil {
		return "", errors.New("paylink: 卡库密钥未初始化")
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	blob, err := base64.RawStdEncoding.DecodeString(raw)
	if err != nil {
		return "", fmt.Errorf("paylink: 密文解码失败: %w", err)
	}
	size := c.aead.NonceSize()
	if len(blob) <= size {
		return "", errors.New("paylink: 密文长度异常")
	}
	plain, err := c.aead.Open(nil, blob[:size], blob[size:], nil)
	if err != nil {
		return "", ErrCardKeyMismatch
	}
	return string(plain), nil
}

// NumberHash 返回卡号的 SHA-256（十六进制），用于库表的唯一索引与去重。
func NumberHash(number string) string {
	sum := sha256.Sum256([]byte(onlyDigits(number)))
	return hex.EncodeToString(sum[:])
}

// ValidateExpiry 校验有效期不早于当前月。
func ValidateExpiry(month, year int, now time.Time) error { return validateExpiry(month, year, now) }

// ParseCardStatus 解析卡状态（active / paused / dead，也认中文别名）。
func ParseCardStatus(raw string) (string, error) { return parseCardStatus(raw) }

// ParseThreeDS 解析 3DS 观测（unknown / none / required，也认 未测/无/有）。
func ParseThreeDS(raw string) (string, error) { return parseThreeDS(raw) }

// ExpiryString 输出 MM/YY。
func ExpiryString(month, year int) string { return fmt.Sprintf("%02d/%02d", month, year%100) }

// BinOf / Last4Of 暴露卡号切片规则，避免各存储实现各写一套。
func BinOf(number string) string   { return binOf(number) }
func Last4Of(number string) string { return last4Of(number) }

// ResolveCardExpiry 统一处理 CardInput 的有效期：优先 ExpMonth/ExpYear，其次 Expiry 字符串。
func ResolveCardExpiry(in CardInput) (month, year int, ok bool, err error) {
	return resolveExpiry(in)
}
