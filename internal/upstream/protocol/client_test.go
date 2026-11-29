package protocol

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

func testClient(t *testing.T, baseURL string) *Client {
	t.Helper()
	disablePacing(t)
	return NewClient(Config{BaseURL: baseURL, APIKey: "key", APISecret: "secret"})
}

func disablePacing(t *testing.T) {
	t.Helper()
	t.Cleanup(SetRequestPacing(0, 0))
}

// 被上游限流（429）时应等待 Retry-After 后重试，而不是把 429 直接冒泡成"拉取失败"。
func TestRequestRetriesOnRateLimit(t *testing.T) {
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error_code":"rate_limited","error_message":"too many requests"}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":true,"categories":[]}`))
	}))
	defer server.Close()

	client := testClient(t, server.URL)
	if _, err := client.DoRaw(context.Background(), http.MethodGet, "/api/v1/upstream/categories", nil); err != nil {
		t.Fatalf("expected retry to succeed, got %v", err)
	}
	if calls != 2 {
		t.Fatalf("expected 2 attempts, got %d", calls)
	}
}

// 持续限流时重试有上限，最终把上游错误返回给调用方。
func TestRequestStopsAfterMaxAttempts(t *testing.T) {
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Retry-After", "0")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error_code":"rate_limited","error_message":"too many requests"}`))
	}))
	defer server.Close()

	client := testClient(t, server.URL)
	_, err := client.DoRaw(context.Background(), http.MethodPost, "/api/v1/upstream/orders/1/cancel", nil)
	if err == nil {
		t.Fatal("expected error after exhausting retries")
	}
	if calls != maxRequestAttempts {
		t.Fatalf("expected %d attempts, got %d", maxRequestAttempts, calls)
	}
	if code := Code(err); code != "rate_limited" {
		t.Fatalf("expected rate_limited error code, got %q (%v)", code, err)
	}
}

// Retry-After 大于 0 时应等待相应时长再重试。
func TestRequestRetriesOnRateLimitWithRetryAfter(t *testing.T) {
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error_code":"rate_limited","error_message":"too many requests"}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()

	client := testClient(t, server.URL)
	start := time.Now()
	if _, err := client.DoRaw(context.Background(), http.MethodGet, "/api/v1/upstream/categories", nil); err != nil {
		t.Fatalf("expected retry to succeed with Retry-After>0, got %v", err)
	}
	if calls != 2 {
		t.Fatalf("expected 2 attempts, got %d", calls)
	}
	if elapsed := time.Since(start); elapsed < 900*time.Millisecond {
		t.Fatalf("expected to wait ~1s for Retry-After, waited %v", elapsed)
	}
}

// retryWait 应优先采用 Retry-After，并按 retryWaitMax 封顶，缺省时退化为按次数递增。
func TestRetryWaitHonorsRetryAfter(t *testing.T) {
	mkResp := func(retryAfter string) *http.Response {
		h := http.Header{}
		if retryAfter != "" {
			h.Set("Retry-After", retryAfter)
		}
		return &http.Response{Header: h}
	}
	if got := retryWait(mkResp("5"), 1); got != 5*time.Second {
		t.Fatalf("expected 5s from Retry-After, got %v", got)
	}
	if got := retryWait(mkResp("999"), 1); got != retryWaitMax {
		t.Fatalf("expected clamp to %v, got %v", retryWaitMax, got)
	}
	if got := retryWait(mkResp(""), 3); got != 3*time.Second {
		t.Fatalf("expected fallback to attempt-based wait, got %v", got)
	}
}

// 限速器必须真的按「突发额度 + 补充间隔」排队：算错要么所有请求卡住，要么完全不限速。
func TestPacerEnforcesBurstAndInterval(t *testing.T) {
	t.Cleanup(SetRequestPacing(2, 50*time.Millisecond))
	p := &pacer{tokens: float64(requestBurst)}
	start := time.Now()
	for i := 0; i < 4; i++ {
		if err := p.wait(context.Background()); err != nil {
			t.Fatalf("wait %d failed: %v", i+1, err)
		}
	}
	// 前 2 次用突发额度即时通过，第 3、4 次各等约 50ms。
	if elapsed := time.Since(start); elapsed < 90*time.Millisecond {
		t.Fatalf("expected pacing to delay calls beyond the burst, elapsed %v", elapsed)
	}
}

// 等不到令牌时应响应 ctx 取消，而不是继续阻塞。
func TestPacerHonorsContextCancellation(t *testing.T) {
	t.Cleanup(SetRequestPacing(1, time.Hour))
	p := &pacer{tokens: 0}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := p.wait(ctx); err == nil {
		t.Fatal("expected context error while waiting for a token")
	}
}

// ctx 剩余期限不足以等待 Retry-After 时，应立即返回上游错误，而不是把失败推迟到超时。
func TestRequestDoesNotSleepPastContextDeadline(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "5")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error_code":"rate_limited","error_message":"too many requests"}`))
	}))
	defer server.Close()

	client := testClient(t, server.URL)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := client.DoRaw(ctx, http.MethodGet, "/api/v1/upstream/categories", nil); err == nil {
		t.Fatal("expected rate limited error")
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("expected immediate failure when deadline is shorter than Retry-After, waited %v", elapsed)
	}
}

func TestDownloadImageRestrictsHostAndSize(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/huge.png" {
			_, _ = w.Write([]byte(strings.Repeat("x", maxImageBytes+1)))
			return
		}
		_, _ = w.Write([]byte("png"))
	}))
	defer server.Close()
	client := testClient(t, server.URL)
	dir := t.TempDir()

	if local, err := client.DownloadImage(context.Background(), "/uploads/a.png", dir); err != nil || !strings.HasSuffix(local, ".png") {
		t.Fatalf("same-host image should download: local=%q err=%v", local, err)
	}
	if _, err := client.DownloadImage(context.Background(), "http://169.254.169.254/latest/meta-data", dir); err == nil {
		t.Fatal("foreign host must be rejected")
	}
	if _, err := client.DownloadImage(context.Background(), "/huge.png", dir); err == nil {
		t.Fatal("oversized image must be rejected")
	}
}

// 签名必须能被上游按 v1.1 文档公式独立算出来：四个鉴权头、签名原文覆盖
// 完整 target（路径+原始查询串）、Nonce 合法、body 用标准 SHA-256 摘要。
func TestClientSignsV11WithTargetAndNonce(t *testing.T) {
	var seenKey, seenTS, seenNonce, seenSig, seenPath, seenQuery string
	var body []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenKey = r.Header.Get(DujiaoNextHeaders.APIKey)
		seenTS = r.Header.Get(DujiaoNextHeaders.Timestamp)
		seenNonce = r.Header.Get(DujiaoNextHeaders.Nonce)
		seenSig = r.Header.Get(DujiaoNextHeaders.Signature)
		seenPath = r.URL.Path
		seenQuery = r.URL.RawQuery
		body, _ = io.ReadAll(r.Body)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()

	client := testClient(t, server.URL)
	if err := client.Do(context.Background(), http.MethodGet, "/api/v1/upstream/products?page=1&page_size=10", nil, nil); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if seenKey != "key" {
		t.Fatalf("api key header mismatch: %q", seenKey)
	}
	if seenPath != "/api/v1/upstream/products" || seenQuery != "page=1&page_size=10" {
		t.Fatalf("unexpected request target: %q?%q", seenPath, seenQuery)
	}
	if !IsNonceValid(seenNonce) {
		t.Fatalf("nonce header invalid: %q", seenNonce)
	}
	ts, err := strconv.ParseInt(seenTS, 10, 64)
	if err != nil {
		t.Fatalf("timestamp header invalid: %q", seenTS)
	}
	target := seenPath + "?" + seenQuery
	want := Sign("secret", http.MethodGet, target, ts, seenNonce, body)
	if seenSig != want {
		t.Fatalf("signature must cover full target: got %q want %q", seenSig, want)
	}
}

// 请求被限流重试时，Nonce 必须每次重新生成，否则第二次会被上游判为重放（409）。
func TestClientRegeneratesNonceOnRetry(t *testing.T) {
	nonces := make(map[string]bool, 2)
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		nonces[r.Header.Get(DujiaoNextHeaders.Nonce)] = true
		if calls == 1 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error_code":"rate_limited"}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()

	client := testClient(t, server.URL)
	if _, err := client.DoRaw(context.Background(), http.MethodGet, "/api/v1/upstream/categories", nil); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if calls != 2 || len(nonces) != 2 {
		t.Fatalf("expected 2 attempts with 2 distinct nonces, got calls=%d nonces=%d", calls, len(nonces))
	}
}

// 自定义头名（如 kfkshop-*）+ Legacy 模式必须整体替换，且不带 Nonce 头。
func TestClientUsesConfiguredHeaderSet(t *testing.T) {
	var gotKey, gotDujiao, gotNonce, gotSig, gotTS string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotKey = r.Header.Get("kfkshop-Api-Key")
		gotDujiao = r.Header.Get(DujiaoNextHeaders.APIKey)
		gotNonce = r.Header.Get(DujiaoNextHeaders.Nonce)
		gotSig = r.Header.Get("kfkshop-Signature")
		gotTS = r.Header.Get("kfkshop-Timestamp")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()

	disablePacing(t)
	client := NewClient(Config{
		BaseURL:   server.URL,
		APIKey:    "kfkey",
		APISecret: "secret",
		Headers:   HeaderSet{APIKey: "kfkshop-Api-Key", Timestamp: "kfkshop-Timestamp", Signature: "kfkshop-Signature"},
		Legacy:    true,
	})
	if _, err := client.DoRaw(context.Background(), http.MethodGet, "/api/v1/upstream/categories?page=1", nil); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gotKey != "kfkey" {
		t.Fatalf("kfkshop-Api-Key header missing, got %q", gotKey)
	}
	if gotDujiao != "" {
		t.Fatalf("Dujiao-Next-* header must not be mixed in, got %q", gotDujiao)
	}
	if gotNonce != "" {
		t.Fatalf("legacy mode must not send nonce header, got %q", gotNonce)
	}
	ts, err := strconv.ParseInt(gotTS, 10, 64)
	if err != nil {
		t.Fatalf("timestamp header invalid: %q", gotTS)
	}
	// legacy 签名只用 clean path，不含 query
	if want := SignLegacy("secret", http.MethodGet, "/api/v1/upstream/categories", ts, nil); gotSig != want {
		t.Fatalf("legacy signature must cover clean path: got %q want %q", gotSig, want)
	}
}

// 本协议族的限流中间件会回 HTTP 200 + status_code:429，必须在响应体层面重试，
// 否则批量导入会把「被限流」当成「没有商品」。
func TestBodyLevelRateLimitIsRetried(t *testing.T) {
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			_, _ = w.Write([]byte(`{"status_code":429,"error_code":"rate_limited","error_message":"too many requests"}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()

	client := testClient(t, server.URL)
	if _, err := client.DoRaw(context.Background(), http.MethodGet, "/api/v1/upstream/products", nil); err != nil {
		t.Fatalf("expected body-level 429 to be retried, got %v", err)
	}
	if calls != 2 {
		t.Fatalf("expected 2 attempts, got %d", calls)
	}
}

// HTTP 200 + ok:false 是业务失败（钱包扣款失败），不能被当成成功。
func TestBusinessFailureOnHTTP200IsAnError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"ok":false,"error_code":"payment_failed","error_message":"wallet payment failed"}`))
	}))
	defer server.Close()

	client := testClient(t, server.URL)
	_, err := client.DoRaw(context.Background(), http.MethodPost, "/api/v1/upstream/orders", map[string]int{"quantity": 1})
	if err == nil {
		t.Fatal("expected business failure to be reported as error")
	}
	if code := Code(err); code != "payment_failed" {
		t.Fatalf("expected payment_failed, got %q (%v)", code, err)
	}
}
