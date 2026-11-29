package paylink

import (
	"regexp"
	"strings"
)

// 日志必须默认脱敏：accessToken、会话 Cookie、客户会话密钥一泄露就等于把账号
// 交给别人。这里用正则兜住常见形态，宁可多遮不可漏。
var (
	jwtPattern = regexp.MustCompile(`eyJ[A-Za-z0-9_\-]{8,}\.[A-Za-z0-9_\-]{8,}\.[A-Za-z0-9_\-]{8,}`)
	// cuss_ 是 customer_session_client_secret，ck_ / cs_ 也可能出现在日志里。
	secretTokenPattern   = regexp.MustCompile(`\b(cuss_|cs_live_|cs_test_|ck_live_|ck_test_|sk_live_|sk_test_|rk_live_)[A-Za-z0-9_]{6,}`)
	sessionCookiePattern = regexp.MustCompile(`(__Secure-next-auth\.session-token|__Host-next-auth\.csrf-token|next-auth\.session-token)=[^;\s"']+`)
	authorizationPattern = regexp.MustCompile(`(?i)(authorization["']?\s*[:=]\s*["']?(bearer\s+)?)([A-Za-z0-9._\-]{8,})`)
	passwordFieldPattern = regexp.MustCompile(`(?i)("(?:password|passwd|otp|code)"\s*:\s*")([^"]+)(")`)
	clientSecretPattern  = regexp.MustCompile(`\b(pi|seti|pm|mri|eid)_[A-Za-z0-9]{10,}_secret_[A-Za-z0-9]+`)
)

// Redact 抹掉字符串里的凭据，供日志与终端输出使用。
func Redact(input string) string {
	if input == "" {
		return ""
	}
	out := input
	out = jwtPattern.ReplaceAllString(out, "[redacted-jwt]")
	out = sessionCookiePattern.ReplaceAllString(out, "$1=[redacted-session]")
	out = clientSecretPattern.ReplaceAllString(out, "[redacted-secret]")
	out = secretTokenPattern.ReplaceAllString(out, "$1[redacted]")
	out = authorizationPattern.ReplaceAllString(out, "$1[redacted]")
	out = passwordFieldPattern.ReplaceAllString(out, "$1[redacted]$3")
	return out
}

// Snippet 截断并脱敏，用于把响应体写进调试日志。
func Snippet(raw []byte, limit int) string {
	if limit <= 0 {
		limit = 600
	}
	text := strings.TrimSpace(string(raw))
	if len(text) > limit {
		text = text[:limit] + "…"
	}
	return Redact(text)
}

// RedactURL 隐去 URL 查询串里的 key（保留参数名，排障时仍能看出打过哪些端点）。
func RedactURL(raw string) string {
	index := strings.Index(raw, "?")
	if index < 0 {
		return raw
	}
	base, query := raw[:index], raw[index+1:]
	parts := strings.Split(query, "&")
	for i, part := range parts {
		eq := strings.Index(part, "=")
		if eq < 0 {
			continue
		}
		name := part[:eq]
		if name == "key" || name == "client_secret" || name == "payment_method_data[token]" {
			parts[i] = name + "=[redacted]"
		}
	}
	return base + "?" + strings.Join(parts, "&")
}

// maskEmail 只保留首字母与域名，日志里能认出是哪个号又不会泄露全文。
func maskEmail(email string) string {
	trimmed := strings.TrimSpace(email)
	if trimmed == "" {
		return "-"
	}
	at := strings.LastIndex(trimmed, "@")
	if at <= 0 {
		return "[redacted]"
	}
	if at == 1 {
		return trimmed[:1] + "***" + trimmed[at:]
	}
	return trimmed[:1] + "***" + trimmed[at:]
}
