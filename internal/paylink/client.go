package paylink

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"time"
)

const (
	defaultUserAgent = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/139.0.0.0 Safari/537.36"
	// maxBodyBytes 上限 4 MiB：结账响应里可能塞了大段商品明细，但不该更大。
	maxBodyBytes = 4 << 20
)

// RequestSpec 描述一次 HTTP 交互，由 Do 统一处理重试、日志与 JSON 解析。
type RequestSpec struct {
	Step     string
	Method   string
	URL      string
	Headers  map[string]string
	JSON     any
	Form     url.Values
	Body     []byte
	Attempts int
}

// Response 是剥离出来的响应快照，Body 保留原始字节供正则兜底。
type Response struct {
	StatusCode int
	Header     http.Header
	Body       []byte
	JSON       map[string]any
	Proxy      string
}

// HTTPError 表示非 2xx 响应，携带脱敏后的响应体摘要，便于直接排障。
type HTTPError struct {
	Step   string
	Method string
	URL    string
	Status int
	Body   string
}

func (e *HTTPError) Error() string {
	detail := e.Body
	if detail == "" {
		detail = http.StatusText(e.Status)
	}
	return fmt.Sprintf("%s %s %s 返回 %d: %s", e.Step, e.Method, RedactURL(e.URL), e.Status, detail)
}

// Client 是整条链路复用的 HTTP 客户端。
//
// 代理在这里一次性选定并固化：Stripe 会比对建单 IP 与确认 IP，运行期换出口
// 必然触发 invalid_request_error，所以 Client 不提供 Rotate 之类的能力。
type Client struct {
	cfg        *Config
	httpClient *http.Client
	proxy      string
}

// NewClient 按配置构建客户端，jar 保证 Cookie 自动接力。
func NewClient(cfg *Config) (*Client, error) {
	if cfg == nil {
		return nil, errors.New("paylink: 配置为空")
	}
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, fmt.Errorf("创建 cookie jar: %w", err)
	}
	transport, proxy, err := buildTransport(cfg)
	if err != nil {
		return nil, err
	}
	return &Client{
		cfg: cfg,
		httpClient: &http.Client{
			Jar:       jar,
			Transport: transport,
			Timeout:   cfg.Timeout,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				// 默认跟随跳转即可，但超过 5 跳说明链路异常，直接停。
				if len(via) >= 5 {
					return errors.New("重定向次数过多")
				}
				return nil
			},
		},
		proxy: proxy,
	}, nil
}

// Proxy 返回本次链路使用的代理出口，空字符串表示直连。
func (c *Client) Proxy() string { return c.proxy }

// Close 释放空闲连接。
func (c *Client) Close() { c.httpClient.CloseIdleConnections() }

func buildTransport(cfg *Config) (*http.Transport, string, error) {
	transport := &http.Transport{
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          8,
		MaxIdleConnsPerHost:   4,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   15 * time.Second,
		ExpectContinueTimeout: time.Second,
	}
	proxy := strings.TrimSpace(cfg.Proxy)
	if proxy == "" {
		return transport, "", nil
	}
	parsed, err := url.Parse(proxy)
	if err != nil {
		return nil, "", fmt.Errorf("解析代理地址 %q: %w", proxy, err)
	}
	switch parsed.Scheme {
	case "http", "https":
		transport.Proxy = http.ProxyURL(parsed)
	case "socks5", "socks5h", "socks4":
		// 不引第三方依赖：先用 gost / privoxy 之类本地转成 http 代理再接进来。
		return nil, "", fmt.Errorf("代理协议 %q 暂未内置，请本地转成 http 代理（如 gost -L http://:8080）", parsed.Scheme)
	default:
		return nil, "", fmt.Errorf("不支持的代理协议 %q", parsed.Scheme)
	}
	return transport, proxy, nil
}

// Do 执行请求。5xx 与 429 会退避重试，4xx 直接返回错误，避免把参数错误重试成风控。
func (c *Client) Do(ctx context.Context, spec RequestSpec) (*Response, error) {
	attempts := spec.Attempts
	if attempts <= 0 {
		attempts = c.cfg.Retries + 1
	}
	var lastErr error
	for attempt := 0; attempt < attempts; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(time.Duration(attempt) * 800 * time.Millisecond):
			}
		}
		response, err := c.once(ctx, spec)
		if err != nil {
			lastErr = err
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return nil, err
			}
			continue
		}
		if response.StatusCode == http.StatusTooManyRequests || response.StatusCode >= 500 {
			lastErr = &HTTPError{
				Step:   spec.Step,
				Method: spec.Method,
				URL:    spec.URL,
				Status: response.StatusCode,
				Body:   Snippet(response.Body, 400),
			}
			continue
		}
		return response, nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("%s: 请求失败", spec.Step)
	}
	return nil, lastErr
}

// MustOK 在非 2xx 时转成 HTTPError，供步骤函数统一处理。
func MustOK(step string, spec RequestSpec, response *Response, err error) (*Response, error) {
	if err != nil {
		return nil, err
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return response, &HTTPError{
			Step:   step,
			Method: spec.Method,
			URL:    spec.URL,
			Status: response.StatusCode,
			Body:   Snippet(response.Body, 400),
		}
	}
	return response, nil
}

func (c *Client) once(ctx context.Context, spec RequestSpec) (*Response, error) {
	var body []byte
	contentType := ""
	switch {
	case spec.Form != nil:
		body = []byte(spec.Form.Encode())
		contentType = "application/x-www-form-urlencoded"
	case spec.JSON != nil:
		raw, err := json.Marshal(spec.JSON)
		if err != nil {
			return nil, fmt.Errorf("%s: 编码请求体: %w", spec.Step, err)
		}
		body = raw
		contentType = "application/json"
	case len(spec.Body) > 0:
		body = spec.Body
	}

	var reader io.Reader
	if len(body) > 0 {
		reader = bytes.NewReader(body)
	}
	request, err := http.NewRequestWithContext(ctx, spec.Method, spec.URL, reader)
	if err != nil {
		return nil, fmt.Errorf("%s: 构建请求: %w", spec.Step, err)
	}
	for name, value := range c.defaultHeaders() {
		request.Header.Set(name, value)
	}
	if contentType != "" {
		request.Header.Set("Content-Type", contentType)
	}
	for name, value := range spec.Headers {
		request.Header.Set(name, value)
	}
	if c.cfg.Verbose {
		c.cfg.logf("→ %s %s [%s] %s", spec.Method, spec.Step, c.proxyLabel(), RedactURL(spec.URL))
		if len(body) > 0 && contentType == "application/json" {
			c.cfg.logf("   body %s", Snippet(body, 400))
		}
	}
	started := time.Now()
	response, err := c.httpClient.Do(request)
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w", spec.Step, spec.Method, err)
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, maxBodyBytes))
	if err != nil {
		return nil, fmt.Errorf("%s: 读取响应体: %w", spec.Step, err)
	}
	out := &Response{
		StatusCode: response.StatusCode,
		Header:     response.Header,
		Body:       raw,
		Proxy:      c.proxy,
	}
	var parsed map[string]any
	if json.Unmarshal(raw, &parsed) == nil {
		out.JSON = parsed
	}
	if c.cfg.Verbose {
		c.cfg.logf("← %d %s %dms %s %s", response.StatusCode, spec.Step, time.Since(started).Milliseconds(), c.proxyLabel(), Snippet(raw, 600))
	}
	return out, nil
}

func (c *Client) proxyLabel() string {
	if c.proxy == "" {
		return "direct"
	}
	if parsed, err := url.Parse(c.proxy); err == nil && parsed.Host != "" {
		return parsed.Host
	}
	return "proxy"
}

// defaultHeaders 复刻浏览器结账页的常规头。Accept-Language 决定本地钱包界面的语种，
// 漏传会退化成英文甚至让部分通道不可用。
func (c *Client) defaultHeaders() map[string]string {
	headers := map[string]string{
		"User-Agent":         c.cfg.UserAgent,
		"Accept":             "application/json",
		"Accept-Language":    acceptLanguage(c.cfg.Lang),
		"Origin":             c.cfg.OAIBaseURL,
		"Referer":            c.cfg.Referer,
		"sec-ch-ua":          `"Chromium";v="139", "Not=A?Brand";v="24", "Google Chrome";v="139"`,
		"sec-ch-ua-mobile":   "?0",
		"sec-ch-ua-platform": `"macOS"`,
		"Priority":           "u=1, i",
	}
	if c.cfg.CookieHeader != "" {
		headers["Cookie"] = c.cfg.CookieHeader
	}
	return headers
}

func acceptLanguage(lang string) string {
	if lang == "" {
		return "en-US,en;q=0.9"
	}
	if strings.Contains(lang, ",") {
		return lang
	}
	base := lang
	if index := strings.IndexAny(lang, "-_"); index > 0 {
		base = lang[:index]
	}
	if base == "en" {
		return lang + ",en;q=0.9"
	}
	return fmt.Sprintf("%s,%s;q=0.9,en;q=0.7", lang, base)
}
