package callbackclient

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	downstreamcontract "github.com/Fakaka/internal/modules/downstreamcallback/contract"
	"github.com/Fakaka/internal/upstream/protocol"
)

const callbackPath = "/api/v1/upstream/callback"

// Client 执行符合上游协议的签名 HTTP 回调。
type Client struct {
	httpClient *http.Client
}

var _ downstreamcontract.Deliverer = (*Client)(nil)

func New() *Client {
	return NewWithHTTPClient(newSafeHTTPClient())
}

func NewWithHTTPClient(client *http.Client) *Client {
	if client == nil {
		panic("downstream callback client: http client is nil")
	}
	return &Client{httpClient: client}
}

func (c *Client) Send(ctx context.Context, request downstreamcontract.DeliveryRequest) error {
	body, err := json.Marshal(request.Payload)
	if err != nil {
		return err
	}

	// 接收端（v1.1）要求以实际收到的 URL 路径及原始查询串验签，
	// 因此签名 target 必须取回调 URL 上的真实路径，而不是固定常量。
	target := callbackPath
	if parsed, parseErr := url.Parse(request.URL); parseErr == nil && parsed.Path != "" {
		target = parsed.Path
		if parsed.RawQuery != "" {
			target += "?" + parsed.RawQuery
		}
	}

	// Nonce 是防重放标识，每次投递（含重试）都要重新生成
	nonce := protocol.NewNonce()
	timestamp := request.Payload.Timestamp
	signature := protocol.Sign(request.APISecret, http.MethodPost, target, timestamp, nonce, body)

	httpRequest, err := http.NewRequestWithContext(ctx, http.MethodPost, request.URL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	httpRequest.Header.Set("Content-Type", "application/json")
	httpRequest.Header.Set(protocol.HeaderAPIKey, request.APIKey)
	httpRequest.Header.Set(protocol.HeaderTimestamp, fmt.Sprintf("%d", timestamp))
	httpRequest.Header.Set(protocol.HeaderNonce, nonce)
	httpRequest.Header.Set(protocol.HeaderSignature, signature)

	response, err := c.httpClient.Do(httpRequest)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	body, readErr := io.ReadAll(io.LimitReader(response.Body, 4096))
	if readErr != nil {
		return readErr
	}
	if response.StatusCode == http.StatusOK {
		var result struct {
			OK bool `json:"ok"`
		}
		if json.Unmarshal(body, &result) == nil && result.OK {
			return nil
		}
	}
	return fmt.Errorf("callback returned %d: %s", response.StatusCode, strings.TrimSpace(string(body)))
}
