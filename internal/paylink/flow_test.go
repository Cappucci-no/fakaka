package paylink

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
)

// fakeBackend 用一台 httptest 同时扮演 chatgpt.com 与 api.stripe.com：
// 两者的路径前缀不冲突，正好把 12 步全串起来。
type fakeBackend struct {
	mu sync.Mutex

	accessToken    string
	checkoutStatus int
	typesByCountry map[string][]string
	amount         int64
	amountAfterTax int64
	currency       string

	confirmReplies  []map[string]any
	retrieveReplies []map[string]any
	confirmStatus   int
	confirmError    string
	approveReply    map[string]any

	issuedTypes       []string
	requests          []string
	authHeaders       []string
	initForms         []url.Values
	preConfirmCalls   int
	confirmForms      []url.Values
	paymentMethodForm []url.Values
	snapshotCalls     int
	checkoutCalls     int

	server *httptest.Server
}

func newFakeBackend(t *testing.T) *fakeBackend {
	t.Helper()
	backend := &fakeBackend{
		accessToken: "eyJhbGciOiJSUzI1NiJ9.eyJzdWIiOiJ0ZXN0LXVzZXIifQ.c2lnbmF0dXJlLXRlc3Q",
		typesByCountry: map[string][]string{
			"NL": {"card", "ideal"},
			"KR": {"card", "kakao_pay"},
			"IN": {"card"},
		},
		amount:         2000,
		amountAfterTax: 2420,
		currency:       "eur",
	}
	backend.server = httptest.NewServer(backend)
	t.Cleanup(backend.server.Close)
	return backend
}

func (f *fakeBackend) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	f.mu.Lock()
	f.requests = append(f.requests, request.Method+" "+request.URL.Path)
	f.mu.Unlock()

	switch {
	case request.URL.Path == "/api/auth/session":
		payload := map[string]any{
			"user":    map[string]any{"email": "tester@example.com"},
			"expires": "2026-11-27T15:40:00.000Z",
		}
		if f.accessToken != "" {
			payload["accessToken"] = f.accessToken
		}
		writeJSONResponse(writer, http.StatusOK, payload)

	case request.URL.Path == "/backend-api/payments/checkout":
		var body map[string]any
		_ = json.NewDecoder(request.Body).Decode(&body)
		billing, _ := body["billing_details"].(map[string]any)
		country, _ := billing["country"].(string)

		f.mu.Lock()
		f.checkoutCalls++
		f.authHeaders = append(f.authHeaders, request.Header.Get("Authorization"))
		types := f.typesByCountry[country]
		f.issuedTypes = types
		f.mu.Unlock()

		if f.checkoutStatus != 0 {
			writeJSONResponse(writer, f.checkoutStatus, map[string]any{"error": "checkout rejected"})
			return
		}
		writeJSONResponse(writer, http.StatusOK, map[string]any{
			"checkout_session_id":  "oaics_test",
			"publishable_key":      "pk_live_testkey123456",
			"payment_method_types": types,
		})

	case strings.HasSuffix(request.URL.Path, "/init"):
		_ = request.ParseForm()
		f.mu.Lock()
		f.initForms = append(f.initForms, request.PostForm)
		f.mu.Unlock()
		writeJSONResponse(writer, http.StatusOK, map[string]any{
			"session_id":           "oaics_test",
			"payment_method_types": f.currentTypes(),
			"line_items": []map[string]any{{
				"description": "ChatGPT Plus subscription",
				"amount":      f.amount,
				"currency":    f.currency,
			}},
			"payment_method_configuration": map[string]any{
				"merchant_reference_id":          "mri_test",
				"customer_session_client_secret": "cuss_test",
			},
			"snapshot": map[string]any{
				"amount_total": f.amount,
				"currency":     f.currency,
			},
		})

	case strings.HasSuffix(request.URL.Path, "/taxes"):
		writeJSONResponse(writer, http.StatusOK, map[string]any{
			"snapshot": map[string]any{"amount_total": f.amountAfterTax},
		})

	case strings.HasSuffix(request.URL.Path, "/update_tax_region"),
		strings.HasSuffix(request.URL.Path, "/customer"):
		writeJSONResponse(writer, http.StatusOK, map[string]any{"status": "ok"})

	case strings.HasSuffix(request.URL.Path, "/snapshot"):
		f.mu.Lock()
		f.snapshotCalls++
		f.mu.Unlock()
		writeJSONResponse(writer, http.StatusOK, map[string]any{
			"snapshot": map[string]any{"amount_total": f.amountAfterTax},
		})

	case strings.HasSuffix(request.URL.Path, "/pre_confirm"):
		_ = request.ParseForm()
		f.mu.Lock()
		f.preConfirmCalls++
		f.mu.Unlock()
		writeJSONResponse(writer, http.StatusOK, map[string]any{"status": "incomplete"})

	case request.URL.Path == "/v1/payment_methods":
		_ = request.ParseForm()
		f.mu.Lock()
		f.paymentMethodForm = append(f.paymentMethodForm, request.PostForm)
		f.mu.Unlock()
		writeJSONResponse(writer, http.StatusOK, map[string]any{
			"id":     "pm_test",
			"object": "payment_method",
			"type":   request.PostForm.Get("type"),
		})

	case strings.HasSuffix(request.URL.Path, "/confirm"):
		_ = request.ParseForm()
		f.mu.Lock()
		f.confirmForms = append(f.confirmForms, request.PostForm)
		status := f.confirmStatus
		message := f.confirmError
		reply := popReply(&f.confirmReplies)
		f.mu.Unlock()
		if status != 0 {
			writeJSONResponse(writer, status, map[string]any{
				"error": map[string]any{"message": message, "type": "invalid_request_error"},
			})
			return
		}
		writeJSONResponse(writer, http.StatusOK, reply)

	case strings.HasSuffix(request.URL.Path, "/approve"):
		f.mu.Lock()
		reply := f.approveReply
		f.mu.Unlock()
		if reply == nil {
			reply = map[string]any{"status": "requires_action"}
		}
		writeJSONResponse(writer, http.StatusOK, reply)

	case request.URL.Path == "/v1/payment_pages/oaics_test":
		f.mu.Lock()
		reply := peekReply(&f.retrieveReplies)
		f.mu.Unlock()
		writeJSONResponse(writer, http.StatusOK, reply)

	default:
		writeJSONResponse(writer, http.StatusNotFound, map[string]any{"error": "unknown path " + request.URL.Path})
	}
}

func (f *fakeBackend) currentTypes() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.issuedTypes
}

func (f *fakeBackend) countRequests(substring string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	count := 0
	for _, request := range f.requests {
		if strings.Contains(request, substring) {
			count++
		}
	}
	return count
}

func popReply(queue *[]map[string]any) map[string]any {
	if len(*queue) == 0 {
		return map[string]any{"status": "requires_action"}
	}
	reply := (*queue)[0]
	if len(*queue) > 1 {
		*queue = (*queue)[1:]
	}
	return reply
}

func peekReply(queue *[]map[string]any) map[string]any {
	if len(*queue) == 0 {
		return map[string]any{"status": "requires_action"}
	}
	if len(*queue) > 1 {
		reply := (*queue)[0]
		*queue = (*queue)[1:]
		return reply
	}
	return (*queue)[0]
}

func writeJSONResponse(writer http.ResponseWriter, status int, payload any) {
	writer.Header().Set("Content-Type", "application/json")
	writer.WriteHeader(status)
	_ = json.NewEncoder(writer).Encode(payload)
}

func newTestExtractor(t *testing.T, backend *fakeBackend, mutate func(*Config)) (*Extractor, *Result, error, string) {
	t.Helper()
	cfg := &Config{
		CookieHeader:  "__Secure-next-auth.session-token=test-session-token",
		Profile:       "ideal",
		OAIBaseURL:    backend.server.URL,
		StripeBaseURL: backend.server.URL,
		PollInterval:  5 * time.Millisecond,
		PollTimeout:   400 * time.Millisecond,
		Retries:       0,
	}
	if mutate != nil {
		mutate(cfg)
	}
	output := &bytes.Buffer{}
	extractor, err := NewExtractor(cfg, output)
	if err != nil {
		t.Fatalf("NewExtractor: %v", err)
	}
	t.Cleanup(extractor.Close)
	result, runErr := extractor.Run(context.Background())
	return extractor, result, runErr, output.String()
}

func TestRunIdealHappyPathUsesSnapshotAmount(t *testing.T) {
	backend := newFakeBackend(t)
	backend.confirmReplies = []map[string]any{{
		"status": "requires_action",
		"next_action": map[string]any{
			"type":            "redirect_to_url",
			"redirect_to_url": map[string]any{"url": "https://hooks.stripe.com/redirect/authenticate/ideal_test"},
		},
	}}

	_, result, runErr, output := newTestExtractor(t, backend, nil)
	if runErr != nil {
		t.Fatalf("Run: %v\n%s", runErr, output)
	}
	if result.Paylink != "https://hooks.stripe.com/redirect/authenticate/ideal_test" {
		t.Fatalf("paylink = %q", result.Paylink)
	}
	if result.ExpectedAmount != 2420 {
		t.Fatalf("expected_amount = %d，税务后应为 2420（不能用 init 裸价 2000）", result.ExpectedAmount)
	}
	if result.AmountDisplay != "EUR 24.20" {
		t.Fatalf("amount display = %q", result.AmountDisplay)
	}
	if len(backend.confirmForms) != 1 {
		t.Fatalf("confirm 调用了 %d 次", len(backend.confirmForms))
	}
	if got := backend.confirmForms[0].Get("expected_amount"); got != "2420" {
		t.Fatalf("confirm expected_amount = %q", got)
	}
	if backend.preConfirmCalls != 0 {
		t.Fatalf("iDEAL 不该走 pre_confirm，实际 %d 次", backend.preConfirmCalls)
	}
	if backend.snapshotCalls != 1 {
		t.Fatalf("snapshot 调用 %d 次", backend.snapshotCalls)
	}
	if backend.countRequests("GET /v1/payment_pages/oaics_test") != 0 {
		t.Fatal("confirm 已直接返回链接，不应再轮询")
	}
	if len(backend.authHeaders) != 1 || !strings.HasPrefix(backend.authHeaders[0], "Bearer eyJ") {
		t.Fatalf("建单缺少 Bearer 令牌: %v", backend.authHeaders)
	}

	initForm := backend.initForms[0]
	if initForm.Get("key") != "pk_live_testkey123456" {
		t.Fatalf("init key = %q", initForm.Get("key"))
	}
	if initForm.Get("browser_locale[country]") != "NL" || initForm.Get("browser_locale[lang]") != "nl" {
		t.Fatalf("init locale = %v", initForm)
	}
	if initForm.Get("browser_timezone") != "Europe/Amsterdam" {
		t.Fatalf("init timezone = %q", initForm.Get("browser_timezone"))
	}
	if len(initForm.Get("eid")) != 32 {
		t.Fatalf("eid 应为 32 位十六进制，得到 %q", initForm.Get("eid"))
	}
	if _, err := uuid.Parse(initForm.Get("guid")); err != nil {
		t.Fatalf("guid 不是合法 UUIDv4: %v", err)
	}
	if got := backend.paymentMethodForm[0].Get("type"); got != "ideal" {
		t.Fatalf("payment method type = %q", got)
	}

	assertStep(t, result, StepRetrieve, func(record StepRecord) bool { return record.Skipped })
	assertStep(t, result, StepPreConfirm, func(record StepRecord) bool { return record.Skipped })
	assertStep(t, result, StepConfirm, func(record StepRecord) bool { return record.Status == http.StatusOK })
}

func TestRunKakaoPayRequiresPreConfirmThenPolls(t *testing.T) {
	backend := newFakeBackend(t)
	backend.amount = 26400
	backend.amountAfterTax = 29040
	backend.currency = "krw"
	backend.confirmReplies = []map[string]any{{"status": "incomplete"}}
	backend.retrieveReplies = []map[string]any{
		{"status": "incomplete"},
		{
			"status": "requires_action",
			"next_action": map[string]any{
				"type":            "redirect_to_url",
				"redirect_to_url": map[string]any{"url": "https://hooks.stripe.com/redirect/authenticate/kakao_test"},
			},
		},
	}

	_, result, runErr, output := newTestExtractor(t, backend, func(cfg *Config) {
		cfg.Profile = "kakao_pay"
	})
	if runErr != nil {
		t.Fatalf("Run: %v\n%s", runErr, output)
	}
	if result.Paylink != "https://hooks.stripe.com/redirect/authenticate/kakao_test" {
		t.Fatalf("paylink = %q", result.Paylink)
	}
	if backend.preConfirmCalls != 1 {
		t.Fatalf("kakao_pay 必须走一次 pre_confirm，实际 %d", backend.preConfirmCalls)
	}
	if len(backend.confirmForms) != 1 {
		t.Fatalf("confirm 次数 = %d", len(backend.confirmForms))
	}
	if got := backend.confirmForms[0].Get("expected_payment_method_type"); got != "kakao_pay" {
		t.Fatalf("confirm expected_payment_method_type = %q", got)
	}
	if got := backend.confirmForms[0].Get("expected_amount"); got != "29040" {
		t.Fatalf("confirm expected_amount = %q", got)
	}
	if got := backend.countRequests("GET /v1/payment_pages/oaics_test"); got < 2 {
		t.Fatalf("应至少轮询两次才拿到链接，实际 %d", got)
	}
	if result.ExpectedAmount != 29040 || result.AmountDisplay != "KRW 29040" {
		t.Fatalf("amount = %d / %q", result.ExpectedAmount, result.AmountDisplay)
	}
	assertStep(t, result, StepPreConfirm, func(record StepRecord) bool { return !record.Skipped && record.Status == http.StatusOK })
	assertStep(t, result, StepRetrieve, func(record StepRecord) bool { return !record.Skipped })
}

func TestRunRejectsClosedChannel(t *testing.T) {
	backend := newFakeBackend(t)
	_, result, runErr, output := newTestExtractor(t, backend, func(cfg *Config) {
		cfg.Profile = "upi"
	})
	if !errors.Is(runErr, ErrChannelClosed) {
		t.Fatalf("期望 ErrChannelClosed，得到 %v\n%s", runErr, output)
	}
	if result.OK {
		t.Fatal("通道未开放时结果不应标记成功")
	}
	if !strings.Contains(result.Error, "upi") {
		t.Fatalf("错误信息应点出缺失的通道: %q", result.Error)
	}
	if len(backend.confirmForms) != 0 {
		t.Fatal("通道未开放就该在建单/init 阶段停住，不应继续 confirm")
	}
}

func TestRunRejectsExpiredSession(t *testing.T) {
	backend := newFakeBackend(t)
	backend.accessToken = ""
	_, result, runErr, output := newTestExtractor(t, backend, nil)
	if !errors.Is(runErr, ErrSessionExpired) {
		t.Fatalf("期望 ErrSessionExpired，得到 %v\n%s", runErr, output)
	}
	if backend.checkoutCalls != 0 {
		t.Fatal("没有令牌就不该继续建单")
	}
	if len(result.Steps) != 1 {
		t.Fatalf("步骤记录 = %d", len(result.Steps))
	}
}

func TestRunSurfacesConfirmHTTPError(t *testing.T) {
	backend := newFakeBackend(t)
	backend.confirmStatus = http.StatusBadRequest
	backend.confirmError = "amount mismatch: expected_amount does not match"
	_, result, runErr, output := newTestExtractor(t, backend, nil)

	var httpErr *HTTPError
	if !errors.As(runErr, &httpErr) {
		t.Fatalf("期望 *HTTPError，得到 %v\n%s", runErr, output)
	}
	if httpErr.Status != http.StatusBadRequest {
		t.Fatalf("status = %d", httpErr.Status)
	}
	if !strings.Contains(result.Error, "amount mismatch") {
		t.Fatalf("错误应带出 Stripe 的原始信息: %q", result.Error)
	}
	if strings.Contains(result.Error, "cuss_test") {
		t.Fatal("错误信息必须脱敏")
	}
}

func TestRunDryRunMakesNoRequests(t *testing.T) {
	backend := newFakeBackend(t)
	_, result, runErr, output := newTestExtractor(t, backend, func(cfg *Config) {
		cfg.DryRun = true
		cfg.Profile = "momo"
	})
	if runErr != nil {
		t.Fatalf("dry run: %v\n%s", runErr, output)
	}
	if len(backend.requests) != 0 {
		t.Fatalf("dry run 不应发请求: %v", backend.requests)
	}
	if len(result.Steps) != 12 {
		t.Fatalf("计划应有 12 步，实际 %d", len(result.Steps))
	}
	if result.Paylink != "" {
		t.Fatal("dry run 不应产生 paylink")
	}
}

func TestDetectReportsAvailabilityPerProfile(t *testing.T) {
	backend := newFakeBackend(t)
	cfg := &Config{
		CookieHeader:  "__Secure-next-auth.session-token=test-session-token",
		OAIBaseURL:    backend.server.URL,
		StripeBaseURL: backend.server.URL,
		Retries:       0,
	}
	results, err := Detect(context.Background(), cfg, []string{"ideal", "upi"}, io.Discard)
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	if len(results) != 2 {
		t.Fatalf("结果条数 = %d", len(results))
	}
	byProfile := map[string]DetectResult{}
	for _, result := range results {
		byProfile[result.Profile] = result
	}
	if !byProfile["ideal"].Available {
		t.Fatalf("ideal 应可用: %+v", byProfile["ideal"])
	}
	if byProfile["ideal"].Amount != 2000 || byProfile["ideal"].AmountDisplay != "EUR 20.00" {
		t.Fatalf("ideal 金额 = %d / %q", byProfile["ideal"].Amount, byProfile["ideal"].AmountDisplay)
	}
	if byProfile["upi"].Available {
		t.Fatalf("upi 不该可用: %+v", byProfile["upi"])
	}
	if len(backend.confirmForms) != 0 || backend.preConfirmCalls != 0 {
		t.Fatal("detect 模式不应创建 PaymentMethod 或 confirm")
	}
}

func TestDetectAllProfilesDefaultsToFullTable(t *testing.T) {
	backend := newFakeBackend(t)
	cfg := &Config{
		CookieHeader:  "__Secure-next-auth.session-token=test-session-token",
		OAIBaseURL:    backend.server.URL,
		StripeBaseURL: backend.server.URL,
		Retries:       0,
	}
	results, err := Detect(context.Background(), cfg, nil, io.Discard)
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	if len(results) != len(AllProfiles()) {
		t.Fatalf("应探测全部 %d 个档案，实际 %d", len(AllProfiles()), len(results))
	}
	// 卡直付档案在没给卡要素时不该建单，只记一条不可用。
	purchasable := 0
	var cardResult *DetectResult
	for index := range results {
		profile, ok := LookupProfile(results[index].Profile)
		if ok && profile.StripePMType == "card" {
			cardResult = &results[index]
			continue
		}
		purchasable++
	}
	if backend.checkoutCalls != purchasable {
		t.Fatalf("每个可付款档案一条建单，期望 %d，实际 %d", purchasable, backend.checkoutCalls)
	}
	if cardResult == nil {
		t.Fatal("缺少 card 类档案的探测结果")
	}
	if cardResult.Available || !strings.Contains(cardResult.Error, "卡直付") {
		t.Fatalf("card 档案探测 = %+v，应提示缺少卡要素", cardResult)
	}
}

func TestExtractorMissingCredentials(t *testing.T) {
	cfg := &Config{Profile: "ideal", Retries: 0}
	extractor, err := NewExtractor(cfg, io.Discard)
	if err != nil {
		t.Fatalf("NewExtractor: %v", err)
	}
	t.Cleanup(extractor.Close)
	_, runErr := extractor.Run(context.Background())
	if !errors.Is(runErr, ErrNoCredentials) {
		t.Fatalf("期望 ErrNoCredentials，得到 %v", runErr)
	}
}

func TestEndpointHonoursOverrideAsAbsoluteURL(t *testing.T) {
	backend := newFakeBackend(t)
	backend.confirmReplies = []map[string]any{{
		"status": "requires_action",
		"next_action": map[string]any{
			"type":            "redirect_to_url",
			"redirect_to_url": map[string]any{"url": "https://hooks.stripe.com/redirect/authenticate/override"},
		},
	}}
	_, _, runErr, output := newTestExtractor(t, backend, func(cfg *Config) {
		cfg.Steps = map[string]StepOverride{
			StepOAITaxes: {
				Path: backend.server.URL + "/custom-taxes",
			},
		}
	})
	if runErr != nil {
		t.Fatalf("Run: %v\n%s", runErr, output)
	}
	if backend.countRequests("/custom-taxes") != 1 {
		t.Fatalf("覆盖的绝对地址未被调用: %v", backend.requests)
	}
}

func assertStep(t *testing.T, result *Result, name string, check func(StepRecord) bool) {
	t.Helper()
	for _, record := range result.Steps {
		if record.Name == name {
			if !check(record) {
				t.Fatalf("步骤 %s 不满足断言: %+v", name, record)
			}
			return
		}
	}
	t.Fatalf("缺少步骤记录 %s: %+v", name, result.Steps)
}

func (f *fakeBackend) String() string {
	return fmt.Sprintf("fakeBackend(%s)", f.server.URL)
}
