package protocol

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"
	"testing"
	"time"
)

// signReference 按协议文档独立实现一遍六行原文签名，作为参照实现。
func signReference(secret, method, target string, timestamp int64, nonce string, body []byte) string {
	bodyDigest := sha256.Sum256(body)
	text := strings.Join([]string{
		ProtocolVersion,
		method,
		target,
		strconv.FormatInt(timestamp, 10),
		nonce,
		hex.EncodeToString(bodyDigest[:]),
	}, "\n")
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(text))
	return hex.EncodeToString(mac.Sum(nil))
}

func TestSignAndVerify(t *testing.T) {
	secret := "test-secret-key-12345"
	method := "POST"
	target := "/api/v1/upstream/orders"
	timestamp := time.Now().Unix()
	nonce := "abc123def456ghi7"
	body := []byte(`{"sku_id":1,"quantity":1}`)

	sig := Sign(secret, method, target, timestamp, nonce, body)
	if sig == "" {
		t.Fatal("signature should not be empty")
	}

	// 正确的签名应该验证通过
	if !Verify(secret, method, target, sig, timestamp, nonce, body) {
		t.Fatal("signature verification should pass")
	}

	// 与文档参照实现逐字节一致
	if want := signReference(secret, method, target, timestamp, nonce, body); sig != want {
		t.Fatalf("signature deviates from spec reference: got %q want %q", sig, want)
	}

	// 错误的 secret 应该验证失败
	if Verify("wrong-secret", method, target, sig, timestamp, nonce, body) {
		t.Fatal("signature verification should fail with wrong secret")
	}

	// 错误的 body 应该验证失败
	if Verify(secret, method, target, sig, timestamp, nonce, []byte(`{"sku_id":2}`)) {
		t.Fatal("signature verification should fail with different body")
	}

	// 错误的 target 应该验证失败（含 query 的差异也要能区分）
	if Verify(secret, method, "/api/v1/upstream/ping", sig, timestamp, nonce, body) {
		t.Fatal("signature verification should fail with different target")
	}
	if Verify(secret, method, target+"?x=1", sig, timestamp, nonce, body) {
		t.Fatal("signature verification should fail when query differs")
	}

	// 错误的 nonce 应该验证失败
	if Verify(secret, method, target, sig, timestamp, "abc123def456ghiX", body) {
		t.Fatal("signature verification should fail with different nonce")
	}
}

func TestSignEmptyBody(t *testing.T) {
	secret := "test-secret"
	sig1 := Sign(secret, "GET", "/test", 1000, "nonce-00000000001", nil)
	sig2 := Sign(secret, "GET", "/test", 1000, "nonce-00000000001", []byte{})

	// nil 和空 []byte 的 SHA-256 相同
	if sig1 != sig2 {
		t.Fatal("nil body and empty body should produce same signature")
	}
}

// 空请求体与 {} 是不同的签名（文档明确要求区分）。
func TestSignEmptyBodyDiffersFromEmptyObject(t *testing.T) {
	secret := "test-secret"
	sig1 := Sign(secret, "POST", "/ping", 1000, "nonce-00000000001", nil)
	sig2 := Sign(secret, "POST", "/ping", 1000, "nonce-00000000001", []byte(`{}`))
	if sig1 == sig2 {
		t.Fatal("empty body and {} must produce different signatures")
	}
}

func TestSignLegacy(t *testing.T) {
	secret := "test-secret"
	method := "POST"
	cleanPath := "/api/v1/upstream/orders"
	timestamp := time.Now().Unix()
	body := []byte(`{"sku_id":1}`)

	sig := SignLegacy(secret, method, cleanPath, timestamp, body)
	if !VerifyLegacy(secret, method, cleanPath, sig, timestamp, body) {
		t.Fatal("legacy signature verification should pass")
	}
	if VerifyLegacy(secret, method, cleanPath, sig, timestamp, []byte(`{"sku_id":2}`)) {
		t.Fatal("legacy signature verification should fail with different body")
	}
}

func TestIsNonceValid(t *testing.T) {
	valid := []string{
		strings.Repeat("a", 16),            // 最短
		strings.Repeat("Z9_-", 32),         // 最长，含下划线/连字符
		"e2f1c3d4a5b60000000000000000fffe", // hex 风格
	}
	for _, n := range valid {
		if !IsNonceValid(n) {
			t.Fatalf("nonce %q should be valid", n)
		}
	}
	invalid := []string{
		"",                           // 空
		strings.Repeat("a", 15),      // 过短
		strings.Repeat("a", 129),     // 过长
		"has space-000000000000001",  // 空格
		"has+plus-00000000000000001", // 加号
		"中文nonce000000000000000001",  // 非 ASCII
	}
	for _, n := range invalid {
		if IsNonceValid(n) {
			t.Fatalf("nonce %q should be invalid", n)
		}
	}
}

func TestMemoryNonceStoreRejectsReplay(t *testing.T) {
	store := NewMemoryNonceStore(time.Minute)
	if !store.Put("nonce-0000000000001", 0) {
		t.Fatal("first put should succeed")
	}
	if store.Put("nonce-0000000000001", 0) {
		t.Fatal("second put with same nonce should be rejected")
	}
	if !store.Put("nonce-0000000000002", 0) {
		t.Fatal("different nonce should succeed")
	}
}

func TestMemoryNonceStoreExpiresEntries(t *testing.T) {
	store := NewMemoryNonceStore(10 * time.Millisecond)
	if !store.Put("nonce-0000000000001", 0) {
		t.Fatal("first put should succeed")
	}
	time.Sleep(15 * time.Millisecond)
	if !store.Put("nonce-0000000000001", 0) {
		t.Fatal("nonce should be accepted again after ttl expiry")
	}
}

func TestIsTimestampValid(t *testing.T) {
	now := time.Now().Unix()

	if !IsTimestampValid(now) {
		t.Fatal("current timestamp should be valid")
	}

	if !IsTimestampValid(now - (MaxTimestampSkew / 2)) {
		t.Fatalf("timestamp within skew window should be valid: skew=%d", MaxTimestampSkew)
	}

	if IsTimestampValid(now - (MaxTimestampSkew + 1)) {
		t.Fatalf("timestamp older than skew window should be invalid: skew=%d", MaxTimestampSkew)
	}

	if IsTimestampValid(now + (MaxTimestampSkew + 1)) {
		t.Fatalf("future timestamp beyond skew window should be invalid: skew=%d", MaxTimestampSkew)
	}
}

func TestParseTimestamp(t *testing.T) {
	ts, err := ParseTimestamp("1709625600")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if ts != 1709625600 {
		t.Fatalf("expected 1709625600, got %d", ts)
	}

	_, err = ParseTimestamp("not-a-number")
	if err == nil {
		t.Fatal("expected error for non-numeric string")
	}
}
