package paylink

import (
	"strings"
	"testing"
)

func TestRedactMasksCredentials(t *testing.T) {
	jwt := "eyJhbGciOiJSUzI1NiIsInR5cCI6IkpXVCJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.abcdefghijklmnop"
	input := `accessToken=` + jwt + ` cuss_abcdef123456 ` +
		`__Secure-next-auth.session-token=secretvalue; ` +
		`Authorization: Bearer abc.def.ghi ` +
		`{"password":"hunter2"}`
	output := Redact(input)
	for _, leaked := range []string{jwt, "cuss_abcdef123456", "secretvalue", "hunter2", "abc.def.ghi"} {
		if strings.Contains(output, leaked) {
			t.Fatalf("脱敏后仍包含 %q: %s", leaked, output)
		}
	}
	if !strings.Contains(output, "[redacted-jwt]") {
		t.Fatalf("JWT 未替换: %s", output)
	}
	if !strings.Contains(output, "__Secure-next-auth.session-token=[redacted-session]") {
		t.Fatalf("会话 Cookie 未替换: %s", output)
	}
}

func TestRedactKeepsNonSecretContent(t *testing.T) {
	input := `{"checkout_session_id":"oaics_123","status":"requires_action","amount_total":2420}`
	if got := Redact(input); got != input {
		t.Fatalf("普通字段被误伤: %s", got)
	}
	if got := Redact(""); got != "" {
		t.Fatalf("空串应原样返回: %q", got)
	}
}

func TestSnippetTruncatesAndRedacts(t *testing.T) {
	raw := strings.Repeat("a", 50) + "cuss_secretvalue123456"
	got := Snippet([]byte(raw), 20)
	if len([]rune(got)) > 21 {
		t.Fatalf("未截断: %q", got)
	}
	if strings.Contains(got, "cuss_secretvalue123456") {
		t.Fatalf("未脱敏: %q", got)
	}
	if got := Snippet([]byte("short"), 0); got != "short" {
		t.Fatalf("默认上限下短文本应原样返回: %q", got)
	}
}

func TestRedactURLHidesPublishableKey(t *testing.T) {
	got := RedactURL("https://api.stripe.com/v1/payment_pages/oaics_1/init?key=pk_live_abc&eid=1")
	if strings.Contains(got, "pk_live_abc") {
		t.Fatalf("key 未脱敏: %s", got)
	}
	if !strings.Contains(got, "eid=1") {
		t.Fatalf("非敏感参数不该被吞: %s", got)
	}
	if got := RedactURL("https://chatgpt.com/api/auth/session"); got != "https://chatgpt.com/api/auth/session" {
		t.Fatalf("无查询串应原样返回: %s", got)
	}
}

func TestMaskEmail(t *testing.T) {
	if got := maskEmail("tester@example.com"); got != "t***@example.com" {
		t.Fatalf("got %q", got)
	}
	if got := maskEmail(""); got != "-" {
		t.Fatalf("got %q", got)
	}
	if got := maskEmail("broken"); got != "[redacted]" {
		t.Fatalf("got %q", got)
	}
}

func TestShortKey(t *testing.T) {
	if got := shortKey(""); got != "-" {
		t.Fatalf("got %q", got)
	}
	if got := shortKey("pm_test"); got != "pm_test" {
		t.Fatalf("got %q", got)
	}
	long := shortKey("pk_live_abcdefghijklmnop")
	if !strings.Contains(long, "…") || strings.HasPrefix(long, "pk_live_abcdefghijklmnop") {
		t.Fatalf("长 key 应被折叠: %q", long)
	}
}
