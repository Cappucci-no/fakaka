package paylink

import (
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
)

// StepRecord 是一次链路步骤的执行记录，JSON 输出与终端表格共用。
type StepRecord struct {
	Name       string `json:"name"`
	Method     string `json:"method,omitempty"`
	Path       string `json:"path,omitempty"`
	Status     int    `json:"status,omitempty"`
	DurationMS int64  `json:"duration_ms"`
	Skipped    bool   `json:"skipped,omitempty"`
	SkipReason string `json:"skip_reason,omitempty"`
	Note       string `json:"note,omitempty"`
	Error      string `json:"error,omitempty"`
}

// 卡直付结果码：Result.FailureCode 与卡池 RecordResult 共用一套取值。
const (
	FailureSucceeded              = "succeeded"
	FailureAuthenticationRequired = "authentication_required"
	FailureCardDeclined           = "card_declined"
	FailureIncorrectCVC           = "incorrect_cvc"
	FailureIncorrectNumber        = "incorrect_number"
	FailureExpiredCard            = "expired_card"
	FailureInsufficientFunds      = "insufficient_funds"
	FailureCardNotSupported       = "card_not_supported"
	FailurePriceMismatch          = "price_mismatch"
	FailureChannelClosed          = "channel_closed"
	FailureSessionFailed          = "session_failed"
	FailureNoRedirect             = "no_redirect"
	FailureUnknown                = "unknown_error"
)

// Result 是提链结果。Paylink 为空表示没拿到跳转地址。
type Result struct {
	OK                bool   `json:"ok"`
	Profile           string `json:"profile"`
	Country           string `json:"country"`
	Currency          string `json:"currency"`
	PaymentMethodType string `json:"payment_method_type"`
	// FailureCode 是归一后的失败码（succeeded / card_declined / authentication_required
	// / price_mismatch …），卡池回写与失败分诊只看它。
	FailureCode        string       `json:"failure_code,omitempty"`
	CardRef            string       `json:"card_ref,omitempty"`
	CardLast4          string       `json:"card_last4,omitempty"`
	CheckoutSessionID  string       `json:"checkout_session_id,omitempty"`
	PublishableKey     string       `json:"publishable_key,omitempty"`
	PaymentMethodID    string       `json:"payment_method_id,omitempty"`
	ExpectedAmount     int64        `json:"expected_amount"`
	AmountDisplay      string       `json:"amount_display"`
	Status             string       `json:"status,omitempty"`
	Paylink            string       `json:"paylink,omitempty"`
	PaymentMethodTypes []string     `json:"payment_method_types,omitempty"`
	StartedAt          time.Time    `json:"started_at"`
	FinishedAt         time.Time    `json:"finished_at"`
	DurationMS         int64        `json:"duration_ms"`
	Steps              []StepRecord `json:"steps,omitempty"`
	Error              string       `json:"error,omitempty"`
}

// Recorder 收集步骤记录并负责进度输出。并发安全是因为 detect 模式会并行跑多个
// 档案，虽然提链本身必须串行。
type Recorder struct {
	mu      sync.Mutex
	records []StepRecord
	out     io.Writer
	verbose bool
}

// NewRecorder 创建记录器，out 为 nil 时不输出进度。
func NewRecorder(out io.Writer, verbose bool) *Recorder {
	return &Recorder{out: out, verbose: verbose}
}

// Add 追加一条步骤记录。
func (r *Recorder) Add(record StepRecord) {
	r.mu.Lock()
	r.records = append(r.records, record)
	r.mu.Unlock()
}

// Records 返回当前快照。
func (r *Recorder) Records() []StepRecord {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]StepRecord, len(r.records))
	copy(out, r.records)
	return out
}

// Reset 清空记录，detect 模式每个档案之间调用。
func (r *Recorder) Reset() {
	r.mu.Lock()
	r.records = nil
	r.mu.Unlock()
}

func (r *Recorder) printf(format string, args ...any) {
	if r == nil || r.out == nil {
		return
	}
	fmt.Fprintf(r.out, format, args...)
}

func (r *Recorder) stepf(record StepRecord) {
	if r == nil || r.out == nil {
		return
	}
	if r.verbose && record.Path != "" && !record.Skipped {
		fmt.Fprintf(r.out, "      path %s %s\n", record.Method, record.Path)
	}
	switch {
	case record.Skipped:
		fmt.Fprintf(r.out, "  -  %-22s skip  %s\n", record.Name, record.SkipReason)
	case record.Error != "":
		fmt.Fprintf(r.out, "  !  %-22s %d  %dms  %s\n", record.Name, record.Status, record.DurationMS, record.Error)
	case record.Status >= 400:
		fmt.Fprintf(r.out, "  ?  %-22s %d  %dms  %s\n", record.Name, record.Status, record.DurationMS, record.Note)
	default:
		fmt.Fprintf(r.out, "  +  %-22s %d  %dms  %s\n", record.Name, record.Status, record.DurationMS, record.Note)
	}
}

// planf 打印干跑计划：方法、启用状态与目标路径。
func (r *Recorder) planf(record StepRecord) {
	if r == nil || r.out == nil {
		return
	}
	status := "run "
	reason := ""
	if record.Skipped {
		status = "skip"
		reason = record.SkipReason
	}
	fmt.Fprintf(r.out, "  ·  %-22s %-5s %-4s %s  %s\n", record.Name, record.Method, status, record.Path, reason)
}

// stepContext 负责在单个步骤结束时统一落一条记录，避免每个步骤重复样板。
type stepContext struct {
	rec    *Recorder
	record StepRecord
	start  time.Time
}

func (e *Extractor) openStep(name string) *stepContext {
	step := e.cfg.Steps[name]
	path := step.Path
	path = strings.NewReplacer(
		"{session_id}", e.state.SessionID,
		"{payment_method_id}", e.state.PaymentMethodID,
	).Replace(path)
	return &stepContext{
		rec: e.rec,
		record: StepRecord{
			Name:   name,
			Method: step.Method,
			Path:   path,
		},
		start: time.Now(),
	}
}

func (s *stepContext) note(format string, args ...any) {
	if len(args) > 0 {
		s.record.Note = fmt.Sprintf(format, args...)
		return
	}
	s.record.Note = format
}

func (s *stepContext) skip(reason string) {
	s.record.Skipped = true
	s.record.SkipReason = reason
	s.record.DurationMS = time.Since(s.start).Milliseconds()
	s.rec.Add(s.record)
	s.rec.stepf(s.record)
}

func (s *stepContext) done(status int) {
	s.record.Status = status
	s.record.DurationMS = time.Since(s.start).Milliseconds()
	s.rec.Add(s.record)
	s.rec.stepf(s.record)
}

func (s *stepContext) fail(err error) {
	s.record.Error = Redact(err.Error())
	s.record.DurationMS = time.Since(s.start).Milliseconds()
	s.rec.Add(s.record)
	s.rec.stepf(s.record)
}

// zeroDecimalCurrencies 是没有小数位的币种，Stripe 的 amount 就是全额本身。
var zeroDecimalCurrencies = map[string]bool{
	"BIF": true, "CLP": true, "DJF": true, "GNF": true, "JPY": true, "KMF": true,
	"KRW": true, "MGA": true, "PYG": true, "RWF": true, "UGX": true, "VND": true,
	"VUV": true, "XAF": true, "XOF": true, "XPF": true,
}

// FormatAmount 把 Stripe 的最小货币单位还原成可读金额。
func FormatAmount(minor int64, currency string) string {
	code := strings.ToUpper(currency)
	if code == "" {
		return fmt.Sprintf("%d", minor)
	}
	if zeroDecimalCurrencies[code] {
		return fmt.Sprintf("%s %d", code, minor)
	}
	sign := ""
	value := minor
	if value < 0 {
		sign = "-"
		value = -value
	}
	return fmt.Sprintf("%s%s %d.%02d", sign, code, value/100, value%100)
}

// Summary 输出多行摘要，CLI 结尾与日志都用它。
func (r *Result) Summary() string {
	var builder strings.Builder
	builder.WriteString(fmt.Sprintf("profile      : %s (%s/%s)\n", r.Profile, r.Country, r.Currency))
	builder.WriteString(fmt.Sprintf("pm type      : %s\n", r.PaymentMethodType))
	if r.CheckoutSessionID != "" {
		builder.WriteString(fmt.Sprintf("session      : %s\n", r.CheckoutSessionID))
	}
	if r.ExpectedAmount > 0 {
		builder.WriteString(fmt.Sprintf("expected     : %d (%s)\n", r.ExpectedAmount, r.AmountDisplay))
	}
	if r.Status != "" {
		builder.WriteString(fmt.Sprintf("status       : %s\n", r.Status))
	}
	if r.Paylink != "" {
		builder.WriteString(fmt.Sprintf("paylink      : %s\n", r.Paylink))
	}
	if r.FailureCode != "" {
		builder.WriteString(fmt.Sprintf("failure      : %s\n", r.FailureCode))
	}
	if r.CardLast4 != "" {
		source := r.CardRef
		if source == "" {
			source = "inline"
		}
		builder.WriteString(fmt.Sprintf("card         : •••• %s (%s)\n", r.CardLast4, source))
	}
	if r.Error != "" {
		builder.WriteString(fmt.Sprintf("error        : %s\n", r.Error))
	}
	builder.WriteString(fmt.Sprintf("duration     : %dms\n", r.DurationMS))
	return builder.String()
}
