// Package dujiaonext 实现本站（Dujiao-Next v1.1）上游协议。
//
// 签名：六行原文 HMAC-SHA256（v1.1\nMethod\ntarget含query\nTimestamp\nNonce\nBodySHA256），
// 头名 Dujiao-Next-* 四件套，详见 protocol 包说明。
package dujiaonext

import (
	"context"
	"fmt"
	"net/http"
	"time"

	siteconnectiondomain "github.com/Fakaka/internal/modules/siteconnection/domain"
	"github.com/Fakaka/internal/upstream"
	"github.com/Fakaka/internal/upstream/protocol"
)

// Adapter Dujiao-Next 协议适配器
type Adapter struct {
	client     *protocol.Client
	uploadsDir string
}

var _ upstream.Adapter = (*Adapter)(nil)

// New 创建 Dujiao-Next v1.1 协议适配器
func New(conn *siteconnectiondomain.Connection, uploadsDir string) upstream.Adapter {
	return NewWithClient(protocol.NewClient(protocol.Config{
		BaseURL:   conn.BaseURL,
		APIKey:    conn.ApiKey,
		APISecret: conn.ApiSecret,
	}), uploadsDir)
}

// NewWithClient 用指定客户端创建适配器。
// 同源旧实现（如 kfkShop）路由、信封、错误码都一致，只是头名与签名算法不同，
// 复用同一套实现（legacy Client），避免两家各写一份。
func NewWithClient(client *protocol.Client, uploadsDir string) *Adapter {
	return &Adapter{
		client:     client,
		uploadsDir: uploadsDir,
	}
}

// Ping 连接测试
func (a *Adapter) Ping(ctx context.Context) (*upstream.PingResult, error) {
	var result struct {
		OK bool `json:"ok"`
		upstream.PingResult
	}
	if err := a.client.Do(ctx, http.MethodPost, "/api/v1/upstream/ping", nil, &result); err != nil {
		return nil, err
	}
	if !result.OK {
		return nil, fmt.Errorf("ping failed")
	}
	return &result.PingResult, nil
}

// ListCategories 拉取上游分类列表
func (a *Adapter) ListCategories(ctx context.Context) (*upstream.CategoryListResult, error) {
	var result struct {
		OK         bool                        `json:"ok"`
		Categories []upstream.UpstreamCategory `json:"categories"`
	}
	if err := a.client.Do(ctx, http.MethodGet, "/api/v1/upstream/categories", nil, &result); err != nil {
		// 旧版上游不支持分类 API，返回空列表
		if protocol.IsStatus(err, http.StatusNotFound) {
			return &upstream.CategoryListResult{Supported: false, Categories: []upstream.UpstreamCategory{}}, nil
		}
		return nil, err
	}
	return &upstream.CategoryListResult{Supported: true, Categories: result.Categories}, nil
}

// ListProducts 拉取上游商品列表
func (a *Adapter) ListProducts(ctx context.Context, opts upstream.ListProductsOpts) (*upstream.ProductListResult, error) {
	path := fmt.Sprintf("/api/v1/upstream/products?page=%d&page_size=%d", opts.Page, opts.PageSize)
	if opts.UpdatedAfter != nil {
		path += "&updated_after=" + opts.UpdatedAfter.Format(time.RFC3339)
	}
	if opts.IncludeInactive {
		path += "&include_inactive=true"
	}
	var result upstream.ProductListResult
	if err := a.client.Do(ctx, http.MethodGet, path, nil, &result); err != nil {
		return nil, err
	}
	return &result, nil
}

// GetProduct 获取单个商品详情
// 上游已删除（软删）→ 返回 ErrUpstreamProductDeleted
// 旧版上游对下架商品也返回 404 product_unavailable → 返回 ErrUpstreamProductUnavailable
// 新版上游下架商品改为 200 + is_active=false，调用方应根据 IsActive 字段判断
func (a *Adapter) GetProduct(ctx context.Context, productID uint) (*upstream.UpstreamProduct, error) {
	path := fmt.Sprintf("/api/v1/upstream/products/%d", productID)
	var result struct {
		OK      bool                     `json:"ok"`
		Product upstream.UpstreamProduct `json:"product"`
	}
	if err := a.client.Do(ctx, http.MethodGet, path, nil, &result); err != nil {
		// 解析上游返回的 error_code 归一化为哨兵错误
		switch protocol.Code(err) {
		case "product_deleted", "product_not_found":
			return nil, upstream.ErrUpstreamProductDeleted
		case "product_unavailable":
			return nil, upstream.ErrUpstreamProductUnavailable
		}
		return nil, err
	}
	return &result.Product, nil
}

// Quote 精确报价（v1.1 新增路由）。不扣余额、不预占库存。
// 旧版上游没有该路由，返回 404，由调用方降级处理。
func (a *Adapter) Quote(ctx context.Context, req upstream.UpstreamQuoteReq) (*upstream.UpstreamQuote, error) {
	var result struct {
		OK bool `json:"ok"`
		upstream.UpstreamQuote
	}
	if err := a.client.Do(ctx, http.MethodPost, "/api/v1/upstream/quote", req, &result); err != nil {
		return nil, err
	}
	if !result.OK {
		return nil, fmt.Errorf("quote failed")
	}
	return &result.UpstreamQuote, nil
}

// CreateOrder 发起采购单
func (a *Adapter) CreateOrder(ctx context.Context, req upstream.CreateUpstreamOrderReq) (*upstream.CreateUpstreamOrderResp, error) {
	var result upstream.CreateUpstreamOrderResp
	if err := a.client.Do(ctx, http.MethodPost, "/api/v1/upstream/orders", req, &result); err != nil {
		// 上游明确拒绝（非 200 且带错误码，如 insufficient_balance）按业务失败返回，
		// 由调用方按错误码决定是否重试；网络/超时等无错误码的错误仍按错误返回。
		if code := protocol.Code(err); code != "" {
			return &upstream.CreateUpstreamOrderResp{OK: false, ErrorCode: code, ErrorMessage: protocol.Message(err)}, nil
		}
		return nil, err
	}
	return &result, nil
}

// GetOrder 查询上游订单状态
func (a *Adapter) GetOrder(ctx context.Context, orderID uint) (*upstream.UpstreamOrderDetail, error) {
	path := fmt.Sprintf("/api/v1/upstream/orders/%d", orderID)
	var result upstream.UpstreamOrderDetail
	if err := a.client.Do(ctx, http.MethodGet, path, nil, &result); err != nil {
		return nil, err
	}
	return &result, nil
}

// CancelOrder 取消采购单
func (a *Adapter) CancelOrder(ctx context.Context, orderID uint) error {
	path := fmt.Sprintf("/api/v1/upstream/orders/%d/cancel", orderID)
	var result struct {
		OK bool `json:"ok"`
	}
	if err := a.client.Do(ctx, http.MethodPost, path, nil, &result); err != nil {
		// 409 = 订单当前状态不允许取消（已付款/已完成）；旧版用 cancel_not_allowed 表达同一件事。
		// 两种都要归一化成「不可重试」，否则巡检会反复重试一个永远失败的取消。
		if protocol.IsStatus(err, http.StatusConflict) || protocol.Code(err) == "cancel_not_allowed" {
			return fmt.Errorf("%w: %s", upstream.ErrUpstreamCancelNotAllowed, protocol.Message(err))
		}
		return err
	}
	if !result.OK {
		return fmt.Errorf("cancel order failed")
	}
	return nil
}

// DownloadImage 下载图片到本地
func (a *Adapter) DownloadImage(ctx context.Context, imageURL string) (string, error) {
	return a.client.DownloadImage(ctx, imageURL, a.uploadsDir)
}
