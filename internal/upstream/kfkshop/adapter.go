// Package kfkshop 实现 kfkShop 协议（快发卡 / daico.cc 及其同源实现）。
//
// daico.cc 是本协议族的同源实现：路由、响应信封、错误码都一致，
// 因此直接复用 dujiaonext 的实现，只覆盖真正不同的两点：
//   - 鉴权头前缀是 kfkshop-*，与 Fakaka-* 不可混用；
//   - 没有 /ping 接口，探活改用分类列表。
//
// 若将来哪家同源实现真的分叉，再在「覆盖差异」里补方法即可。
package kfkshop

import (
	"context"
	"net/url"

	siteconnectiondomain "github.com/Fakaka/internal/modules/siteconnection/domain"
	"github.com/Fakaka/internal/upstream"
	"github.com/Fakaka/internal/upstream/dujiaonext"
	"github.com/Fakaka/internal/upstream/protocol"
)

// headers 该协议要求的头名（文档明确要求不可与 Dujiao-Next-* 混用）。
// 该协议族停留在旧版签名（四行 MD5、无 Nonce），由 Client 的 Legacy 模式表达。
var headers = protocol.HeaderSet{
	APIKey:    "kfkshop-Api-Key",
	Timestamp: "kfkshop-Timestamp",
	Signature: "kfkshop-Signature",
}

// Adapter kfkShop 协议适配器：除 Ping 外全部复用同源实现。
type Adapter struct {
	*dujiaonext.Adapter
	baseURL string
}

var _ upstream.Adapter = (*Adapter)(nil)

// New 创建 kfkShop 协议适配器
func New(conn *siteconnectiondomain.Connection, uploadsDir string) upstream.Adapter {
	return &Adapter{
		Adapter: dujiaonext.NewWithClient(protocol.NewClient(protocol.Config{
			BaseURL:   conn.BaseURL,
			APIKey:    conn.ApiKey,
			APISecret: conn.ApiSecret,
			Headers:   headers,
			Legacy:    true,
		}), uploadsDir),
		baseURL: conn.BaseURL,
	}
}

// Ping 连接测试。该协议没有 /ping，拉一页商品能成功就说明凭证、时间戳与签名都对。
// 用商品列表而不是分类：分类是较新版才有的路由，旧版回 404 会让 Ping 假成功。
func (a *Adapter) Ping(ctx context.Context) (*upstream.PingResult, error) {
	if _, err := a.ListProducts(ctx, upstream.ListProductsOpts{Page: 1, PageSize: 1}); err != nil {
		return nil, err
	}
	return &upstream.PingResult{
		SiteName:        siteName(a.baseURL),
		ProtocolVersion: "kfkshop",
	}, nil
}

// siteName 上游没有站点名接口，用 host 作为展示名，至少能区分多个连接。
func siteName(baseURL string) string {
	parsed, err := url.Parse(baseURL)
	if err != nil || parsed.Host == "" {
		return baseURL
	}
	return parsed.Host
}
