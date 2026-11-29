// Package registry 装配上游适配器：把「协议名 → 适配器工厂」收敛成一张表。
//
// 与支付网关 provider.Registry 的职责一致，只是上游按协议名（而非 provider+channel）
// 单键路由。新增一家上游 = 新建一个协议子包，再在 Default 里加一行。
package registry

import (
	"errors"
	"fmt"
	"sort"

	"github.com/Fakaka/internal/constants"
	siteconnectiondomain "github.com/Fakaka/internal/modules/siteconnection/domain"
	"github.com/Fakaka/internal/upstream"
	"github.com/Fakaka/internal/upstream/dujiaonext"
	"github.com/Fakaka/internal/upstream/kfkshop"
)

// ErrUnsupportedProtocol 连接配置了未注册的协议
var ErrUnsupportedProtocol = errors.New("unsupported protocol")

// Factory 适配器工厂。uploadsDir 用于把上游图片落到本站磁盘。
type Factory func(conn *siteconnectiondomain.Connection, uploadsDir string) upstream.Adapter

// Registry 协议注册表。零值不可用，用 NewRegistry 创建。
type Registry struct {
	factories map[string]Factory
}

// NewRegistry 创建空注册表。
func NewRegistry() *Registry {
	return &Registry{factories: make(map[string]Factory)}
}

// Register 注册协议工厂。重复注册同一协议会覆盖（与 payment provider.Registry 一致）。
func (r *Registry) Register(protocol string, factory Factory) {
	r.factories[protocol] = factory
}

// NewAdapter 按连接上的协议名创建适配器。
func (r *Registry) NewAdapter(conn *siteconnectiondomain.Connection, uploadsDir string) (upstream.Adapter, error) {
	if conn == nil {
		return nil, errors.New("upstream registry: connection is nil")
	}
	factory, ok := r.factories[conn.Protocol]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrUnsupportedProtocol, conn.Protocol)
	}
	return factory(conn, uploadsDir), nil
}

// Protocols 返回已注册的协议名，供管理端下拉与配置校验使用。
func (r *Registry) Protocols() []string {
	names := make([]string, 0, len(r.factories))
	for name := range r.factories {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// Default 生产注册表。
var Default = buildDefault()

func buildDefault() *Registry {
	r := NewRegistry()
	r.Register(constants.ConnectionProtocolDujiaoNext, dujiaonext.New)
	r.Register(constants.ConnectionProtocolKFKShop, kfkshop.New)
	return r
}

// NewAdapter 用默认注册表创建适配器。
func NewAdapter(conn *siteconnectiondomain.Connection, uploadsDir string) (upstream.Adapter, error) {
	return Default.NewAdapter(conn, uploadsDir)
}

// Protocols 默认注册表已支持的协议名。
func Protocols() []string { return Default.Protocols() }
