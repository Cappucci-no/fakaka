package protocol

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Fakaka/internal/logger"
)

const (
	// maxRequestAttempts 单次上游请求的最大尝试次数（含首次）。
	maxRequestAttempts = 3
	// retryWaitMax 单次重试的最长等待，防止上游返回异常大的 Retry-After 卡住调用方。
	retryWaitMax = 30 * time.Second
	// defaultTimeout 单次上游请求的默认超时。
	defaultTimeout = 30 * time.Second
)

// Config 客户端配置。Headers 留空时使用 DujiaoNextHeaders。
type Config struct {
	BaseURL   string
	APIKey    string
	APISecret string
	// Headers 鉴权头名集；留空时使用 Dujiao-Next 标准四头。
	Headers HeaderSet
	// Legacy 为 true 时使用旧版四行 MD5 签名（无 Nonce 头），
	// 仅供 kfkShop（快发卡）等同源旧实现；本站协议一律 v1.1。
	Legacy bool
}

// Client 已签名的上游 HTTP 客户端：统一处理节流、重试、签名与错误归一化。
// 同一个 Client 可并发使用。
type Client struct {
	baseURL   string
	apiKey    string
	apiSecret string
	headers   HeaderSet
	legacy    bool
	http      *http.Client
}

// NewClient 创建客户端。baseURL 末尾的斜杠会被去掉。
func NewClient(cfg Config) *Client {
	headers := cfg.Headers
	if headers.APIKey == "" {
		headers = DujiaoNextHeaders
	}
	return &Client{
		baseURL:   strings.TrimRight(cfg.BaseURL, "/"),
		apiKey:    cfg.APIKey,
		apiSecret: cfg.APISecret,
		headers:   headers,
		legacy:    cfg.Legacy,
		http:      &http.Client{Timeout: defaultTimeout},
	}
}

// Do 发送签名请求并把 200 响应体反序列化到 out（out 可为 nil）。
func (c *Client) Do(ctx context.Context, method, path string, body, out interface{}) error {
	respBody, err := c.DoRaw(ctx, method, path, body)
	if err != nil {
		return err
	}
	if out != nil {
		if err := json.Unmarshal(respBody, out); err != nil {
			return fmt.Errorf("unmarshal response: %w", err)
		}
	}
	return nil
}

// DoRaw 发送签名请求并返回 200 响应体的原始字节。
// 需要自行判断响应信封（如 HTTP 200 + ok:false）的适配器用这个入口。
func (c *Client) DoRaw(ctx context.Context, method, path string, body interface{}) ([]byte, error) {
	var bodyBytes []byte
	if body != nil {
		var err error
		bodyBytes, err = json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("marshal request body: %w", err)
		}
	}

	// v1.1 签名原文包含原始查询串；legacy（kfkShop）只用 clean path。
	signTarget := path
	if c.legacy {
		if idx := strings.Index(path, "?"); idx > 0 {
			signTarget = path[:idx]
		}
	}

	p := pacerFor(c.baseURL + "|" + c.apiKey)

	for attempt := 1; ; attempt++ {
		if err := p.wait(ctx); err != nil {
			return nil, err
		}

		// 时间戳与 Nonce 每次尝试重新生成（含重试）：Nonce 是防重放标识，
		// 同一 Nonce 重放会被上游 409 拒绝；业务幂等由 downstream_order_no 保证。
		timestamp := time.Now().Unix()
		nonce := NewNonce()
		var signature string
		if c.legacy {
			signature = SignLegacy(c.apiSecret, method, signTarget, timestamp, bodyBytes)
		} else {
			signature = Sign(c.apiSecret, method, signTarget, timestamp, nonce, bodyBytes)
		}

		var bodyReader io.Reader
		if bodyBytes != nil {
			bodyReader = bytes.NewReader(bodyBytes)
		}

		req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, bodyReader)
		if err != nil {
			return nil, fmt.Errorf("create request: %w", err)
		}

		req.Header.Set(c.headers.APIKey, c.apiKey)
		req.Header.Set(c.headers.Timestamp, strconv.FormatInt(timestamp, 10))
		if !c.legacy {
			req.Header.Set(c.headers.Nonce, nonce)
		}
		req.Header.Set(c.headers.Signature, signature)
		if bodyBytes != nil {
			req.Header.Set("Content-Type", "application/json")
		}

		resp, err := c.http.Do(req)
		if err != nil {
			return nil, fmt.Errorf("send request: %w", err)
		}
		respBody, readErr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if readErr != nil {
			return nil, fmt.Errorf("read response: %w", readErr)
		}

		status := resp.StatusCode
		if status == http.StatusOK {
			envStatus, failed := envelopeFailureStatus(respBody)
			if !failed {
				return respBody, nil
			}
			status = envStatus
		}

		logger.Warnw("upstream_request_error",
			"method", method, "path", path,
			"status", status, "attempt", attempt, "body", string(respBody))

		if attempt < maxRequestAttempts && shouldRetry(status, method) {
			wait := retryWait(resp, attempt)
			// 剩余期限不够等待时，这次重试注定等不到，直接返回上游错误：
			// 否则下单库存校验、采购单巡检这类短期限调用会被无谓地拖到超时。
			if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) <= wait {
				return nil, newHTTPError(status, respBody)
			}
			if waitErr := sleepCtx(ctx, wait); waitErr != nil {
				// 上下文先结束：按上游错误返回，调用方才看得到 429/5xx 的真实原因。
				return nil, newHTTPError(status, respBody)
			}
			continue
		}

		return nil, newHTTPError(status, respBody)
	}
}

func retryWait(resp *http.Response, attempt int) time.Duration {
	wait := time.Duration(attempt) * time.Second
	if header := strings.TrimSpace(resp.Header.Get("Retry-After")); header != "" {
		if seconds, err := strconv.Atoi(header); err == nil && seconds >= 0 {
			wait = time.Duration(seconds) * time.Second
		}
	}
	if wait > retryWaitMax {
		wait = retryWaitMax
	}
	return wait
}

func sleepCtx(ctx context.Context, wait time.Duration) error {
	if wait <= 0 {
		return nil
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
