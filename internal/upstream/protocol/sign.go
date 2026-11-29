// Package protocol 是上游对接的协议内核：签名、带节流与重试的 HTTP 客户端、
// 错误归一化、图片下载。各上游适配器只描述「自家 wire format」，不重复实现这些。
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

const (
	// HeaderAPIKey 本站协议（Fakaka）的 API Key header
	HeaderAPIKey = "Fakaka-Api-Key"
	// HeaderTimestamp 时间戳 header
	HeaderTimestamp = "Fakaka-Timestamp"
	// HeaderSignature 签名 header
	HeaderSignature = "Fakaka-Signature"

	// MaxTimestampSkew 最大时间戳偏差（秒）
	MaxTimestampSkew = 60
)

// HeaderSet 一套协议的鉴权头名。不同上游只是前缀不同（Fakaka-* / kfkshop-*），
// 签名算法完全一致，所以头名作为参数传给 Client。
type HeaderSet struct {
	APIKey    string
	Timestamp string
	Signature string
}

// FakakaHeaders 本站协议（Fakaka / Dujiao-Next 兼容）的头名。
var FakakaHeaders = HeaderSet{
	APIKey:    HeaderAPIKey,
	Timestamp: HeaderTimestamp,
	Signature: HeaderSignature,
}

// Sign 生成 HMAC-SHA256 签名
// signString = "{method}\n{path}\n{timestamp}\n{body_md5}"
func Sign(secret, method, path string, timestamp int64, body []byte) string {
	bodyMD5 := md5Hex(body)
	signString := fmt.Sprintf("%s\n%s\n%d\n%s", method, path, timestamp, bodyMD5)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(signString))
	return hex.EncodeToString(mac.Sum(nil))
}

// Verify 验证签名
func Verify(secret, method, path, signature string, timestamp int64, body []byte) bool {
	expected := Sign(secret, method, path, timestamp, body)
	return hmac.Equal([]byte(expected), []byte(signature))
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

func md5Hex(data []byte) string {
	h := md5.New()
	h.Write(data)
	return hex.EncodeToString(h.Sum(nil))
}
