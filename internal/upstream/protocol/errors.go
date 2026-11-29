package protocol

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
)

// HTTPError 上游返回的失败响应（含 HTTP 200 承载的业务失败）。
// Body 保留原始响应，便于在日志里定位「协议对不上」这类问题。
type HTTPError struct {
	Status  int
	Code    string
	Message string
	Body    string
}

func (e *HTTPError) Error() string {
	if e.Code != "" {
		return fmt.Sprintf("upstream responded with status %d (%s): %s", e.Status, e.Code, e.Message)
	}
	return fmt.Sprintf("upstream responded with status %d: %s", e.Status, e.Body)
}

// Code 从错误链里取出上游业务错误码（没有则返回空串）。
func Code(err error) string {
	var ue *HTTPError
	if errors.As(err, &ue) {
		return ue.Code
	}
	return ""
}

// Message 从错误链里取出上游返回的错误描述（没有则返回空串）。
func Message(err error) string {
	var ue *HTTPError
	if errors.As(err, &ue) {
		return ue.Message
	}
	return ""
}

// statusOf 从错误链里取出 HTTP 状态码（没有则返回 0）。
func statusOf(err error) int {
	var ue *HTTPError
	if errors.As(err, &ue) {
		return ue.Status
	}
	return 0
}

// envelope 本协议族的统一响应信封。
// 注意 HTTP 200 也可能是失败：钱包扣款失败会回 200 + ok:false，
// 限流中间件会回 200 + status_code:429。
type envelope struct {
	OK           bool   `json:"ok"`
	ErrorCode    string `json:"error_code"`
	ErrorMessage string `json:"error_message"`
	StatusCode   int    `json:"status_code"`
}

// envelopeFailureStatus 识别 HTTP 200 里藏着的失败，返回归一化后的状态码。
// ok 字段在部分实现里会省略，所以「失败」的判据是明确给了 4xx/5xx 状态码，
// 或者明确 ok:false 且带错误码。
func envelopeFailureStatus(body []byte) (int, bool) {
	var env envelope
	if json.Unmarshal(body, &env) != nil {
		return 0, false
	}
	if env.StatusCode >= http.StatusBadRequest {
		return env.StatusCode, true
	}
	if !env.OK && env.ErrorCode != "" {
		return http.StatusBadRequest, true
	}
	return 0, false
}

// newHTTPError 把一次失败的响应归一化成 HTTPError。
func newHTTPError(status int, respBody []byte) error {
	var env envelope
	_ = json.Unmarshal(respBody, &env)
	return &HTTPError{
		Status:  status,
		Code:    env.ErrorCode,
		Message: env.ErrorMessage,
		Body:    string(respBody),
	}
}

// IsStatus 判断错误是否是某个 HTTP 状态。
func IsStatus(err error, status int) bool {
	return statusOf(err) == status
}

// shouldRetry 429 表示请求被限流拒绝、上游没有处理，任何方法重试都安全；
// 网关类 5xx 只对幂等请求重试，避免重复创建采购单。
func shouldRetry(status int, method string) bool {
	if status == http.StatusTooManyRequests {
		return true
	}
	if method == http.MethodGet || method == http.MethodHead {
		switch status {
		case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
			return true
		}
	}
	return false
}
