// Package protocol 是上游对接的协议内核：签名、带节流与重试的 HTTP 客户端、
// 错误归一化、图片下载。各上游适配器只描述「自家 wire format」，不重复实现这些。
//
// 本站协议（Dujiao-Next）当前版本为 v1.1：
//   - 四个鉴权头 Dujiao-Next-Api-Key / Timestamp / Nonce / Signature；
//   - 签名原文六行 LF 连接：协议版本、METHOD、target(路径+原始查询串)、
//     Unix 秒时间戳、Nonce、SHA-256(body 摘要小写 hex)；
//   - 最终签名 = hex_lower(HMAC-SHA256(secret, 原文))；
//   - Nonce 每次请求唯一，服务端按格式校验 + 窗口内查重防重放。
//
// 旧版签名（四行 MD5、无 Nonce）已从本站协议中移除，仅作为
// SignLegacy/VerifyLegacy 保留给同源的 kfkShop（快发卡）协议使用。
package protocol

import (
	"crypto/hmac"
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"strconv"
	"time"
)

// ProtocolVersion 当前协议签名版本号（签名原文首行）。
const ProtocolVersion = "v1.1"

const (
	// HeaderAPIKey Dujiao-Next 协议的 API Key header
	HeaderAPIKey = "Dujiao-Next-Api-Key"
	// HeaderTimestamp 时间戳 header
	HeaderTimestamp = "Dujiao-Next-Timestamp"
	// HeaderNonce 防重放一次性标识 header
	HeaderNonce = "Dujiao-Next-Nonce"
	// HeaderSignature 签名 header
	HeaderSignature = "Dujiao-Next-Signature"

	// MaxTimestampSkew 最大时间戳偏差（秒）
	MaxTimestampSkew = 60
	// MinNonceLen / MaxNonceLen Nonce 合法长度范围
	MinNonceLen = 16
	MaxNonceLen = 128
)

// HeaderSet 一套协议的鉴权头名。头名不同的同源实现（如 kfkshop-*）复用同一套
// Client，仅替换头名与签名算法；Nonce 为空表示该协议没有防重放头（legacy）。
type HeaderSet struct {
	APIKey    string
	Timestamp string
	Nonce     string
	Signature string
}

// DujiaoNextHeaders 本站协议（Dujiao-Next v1.1）的标准鉴权头。
var DujiaoNextHeaders = HeaderSet{
	APIKey:    HeaderAPIKey,
	Timestamp: HeaderTimestamp,
	Nonce:     HeaderNonce,
	Signature: HeaderSignature,
}

// Sign 生成 v1.1 签名。
// target 是实际发送的 URL 路径及原始查询串（不含域名），查询参数顺序、
// 大小写、百分号编码和 ? 必须与最终请求一致。
// signString = "v1.1\n{METHOD}\n{target}\n{timestamp}\n{nonce}\n{sha256_hex(body)}"
func Sign(secret, method, target string, timestamp int64, nonce string, body []byte) string {
	text := signatureText(ProtocolVersion, method, target, timestamp, nonce, sha256Hex(body))
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(text))
	return hex.EncodeToString(mac.Sum(nil))
}

// Verify 验证 v1.1 签名（服务端使用，恒定时间比较）。
func Verify(secret, method, target, signature string, timestamp int64, nonce string, body []byte) bool {
	expected := Sign(secret, method, target, timestamp, nonce, body)
	return hmac.Equal([]byte(expected), []byte(signature))
}

// SignLegacy 生成旧版签名（四行 MD5 原文、无 Nonce）。
// 仅供 kfkShop（快发卡）等同源旧实现使用；本站协议已废弃该方案。
// signString = "{method}\n{clean_path}\n{timestamp}\n{md5_hex(body)}"
func SignLegacy(secret, method, cleanPath string, timestamp int64, body []byte) string {
	text := fmt.Sprintf("%s\n%s\n%d\n%s", method, cleanPath, timestamp, md5Hex(body))
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(text))
	return hex.EncodeToString(mac.Sum(nil))
}

// VerifyLegacy 验证旧版签名。
func VerifyLegacy(secret, method, cleanPath, signature string, timestamp int64, body []byte) bool {
	expected := SignLegacy(secret, method, cleanPath, timestamp, body)
	return hmac.Equal([]byte(expected), []byte(signature))
}

// signatureText 拼接签名原文，行间 LF、末尾不加换行。
func signatureText(version, method, target string, timestamp int64, nonce, bodyDigest string) string {
	return version + "\n" +
		method + "\n" +
		target + "\n" +
		strconv.FormatInt(timestamp, 10) + "\n" +
		nonce + "\n" +
		bodyDigest
}

// IsNonceValid 校验 Nonce 格式：16–128 字符，仅 A-Z/a-z/0-9/下划线/连字符。
func IsNonceValid(nonce string) bool {
	if len(nonce) < MinNonceLen || len(nonce) > MaxNonceLen {
		return false
	}
	for i := 0; i < len(nonce); i++ {
		c := nonce[i]
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9':
		case c == '_' || c == '-':
		default:
			return false
		}
	}
	return true
}

// IsTimestampValid 检查时间戳是否在有效范围内
func IsTimestampValid(timestamp int64) bool {
	now := time.Now().Unix()
	return math.Abs(float64(now-timestamp)) <= MaxTimestampSkew
}

// ParseTimestamp 解析时间戳字符串
func ParseTimestamp(s string) (int64, error) {
	return strconv.ParseInt(s, 10, 64)
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func md5Hex(data []byte) string {
	h := md5.New()
	h.Write(data)
	return hex.EncodeToString(h.Sum(nil))
}
