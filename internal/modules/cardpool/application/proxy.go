package cardpoolapp

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"

	cardpooldomain "github.com/Fakaka/internal/modules/cardpool/domain"
)

// ProxyRepository 是出口代理池的持久化端口。
type ProxyRepository interface {
	Create(proxy *cardpooldomain.Proxy, password string) error
	Update(id uint, status, notes, password string) error
	Delete(id uint) error
	List() ([]cardpooldomain.Proxy, error)
	Lease(owner string, ttl time.Duration) (*cardpooldomain.Proxy, error)
	Release(id uint, owner string) error
	Report(id uint, ok bool) error
	Password(proxy *cardpooldomain.Proxy) (string, error)
}

// ProxyLease 是一次直付任务独占的出口：DSN 用于 paylink，Report/Release 收尾。
type ProxyLease struct {
	ID     uint
	Label  string
	DSN    string
	owner  string
	legacy bool
}

// ProxyPool 负责按「一单一出口」租借代理并记账。
type ProxyPool struct {
	repo ProxyRepository
	now  func() time.Time
}

// NewProxyPool 装配代理池。
func NewProxyPool(repo ProxyRepository) *ProxyPool {
	return &ProxyPool{repo: repo, now: time.Now}
}

// Input 是新增/更新代理的入参（密码只在这里出现一次，落库即加密）。
type ProxyInput struct {
	Label    string
	Scheme   string
	Host     string
	Port     int
	Username string
	Password string
	Region   string
	Status   string
	Notes    string
}

// Create 新增代理。
func (p *ProxyPool) Create(in ProxyInput) (*cardpooldomain.Proxy, error) {
	if strings.TrimSpace(in.Host) == "" || in.Port <= 0 || in.Port > 65535 {
		return nil, fmt.Errorf("%w: 代理地址不合法", ErrPayInvalid)
	}
	scheme := strings.ToLower(strings.TrimSpace(in.Scheme))
	if scheme == "" {
		scheme = "http"
	}
	if scheme != "http" && scheme != "https" {
		return nil, fmt.Errorf("%w: 只支持 http/https 代理（paylink 的连接形态）", ErrPayInvalid)
	}
	proxy := &cardpooldomain.Proxy{
		Label:    strings.TrimSpace(in.Label),
		Scheme:   scheme,
		Host:     strings.TrimSpace(in.Host),
		Port:     in.Port,
		Username: strings.TrimSpace(in.Username),
		Region:   strings.ToUpper(strings.TrimSpace(in.Region)),
		Status:   cardpooldomain.ProxyStatusActive,
		Notes:    strings.TrimSpace(in.Notes),
	}
	if value := strings.TrimSpace(in.Status); value != "" {
		status, err := parseProxyStatus(value)
		if err != nil {
			return nil, err
		}
		proxy.Status = status
	}
	if err := p.repo.Create(proxy, in.Password); err != nil {
		return nil, err
	}
	return proxy, nil
}

// Update 状态 / 备注 / 密码的局部更新。
func (p *ProxyPool) Update(id uint, status, notes, password string) error {
	if value := strings.TrimSpace(status); value != "" {
		if _, err := parseProxyStatus(value); err != nil {
			return err
		}
	}
	return p.repo.Update(id, status, notes, password)
}

// Delete 删除代理。
func (p *ProxyPool) Delete(id uint) error { return p.repo.Delete(id) }

// ProxyTestResult 是一次连通性体检结果。
type ProxyTestResult struct {
	OK        bool   `json:"ok"`
	LatencyMS int64  `json:"latency_ms"`
	Error     string `json:"error,omitempty"`
}

// Test 拨号测试代理端口可达性（不做完整 HTTP 代理握手，5 秒超时）。
func (p *ProxyPool) Test(id uint) (ProxyTestResult, error) {
	proxies, err := p.repo.List()
	if err != nil {
		return ProxyTestResult{}, err
	}
	var target *cardpooldomain.Proxy
	for index := range proxies {
		if proxies[index].ID == id {
			target = &proxies[index]
			break
		}
	}
	if target == nil {
		return ProxyTestResult{}, fmt.Errorf("%w：代理 %d", cardpooldomain.ErrProxyNotFound, id)
	}
	address := net.JoinHostPort(target.Host, strconv.Itoa(target.Port))
	started := p.now()
	conn, err := net.DialTimeout("tcp", address, 5*time.Second)
	if err != nil {
		return ProxyTestResult{OK: false, LatencyMS: p.now().Sub(started).Milliseconds(), Error: err.Error()}, nil
	}
	_ = conn.Close()
	return ProxyTestResult{OK: true, LatencyMS: p.now().Sub(started).Milliseconds()}, nil
}

// List 返回代理列表。
func (p *ProxyPool) List() ([]cardpooldomain.Proxy, error) { return p.repo.List() }

// Lease 租一条出口；池内没有可用代理时返回 domain.ErrProxyUnavailable。
func (p *ProxyPool) Lease(owner string) (*ProxyLease, error) {
	proxy, err := p.repo.Lease(owner, cardpooldomain.ProxyLeaseTTL)
	if err != nil {
		return nil, err
	}
	password, err := p.repo.Password(proxy)
	if err != nil {
		_ = p.repo.Release(proxy.ID, owner)
		return nil, err
	}
	dsn := buildProxyDSN(proxy, password)
	if dsn == "" {
		_ = p.repo.Release(proxy.ID, owner)
		return nil, fmt.Errorf("%w: 代理 %d 缺少地址", cardpooldomain.ErrProxyUnavailable, proxy.ID)
	}
	return &ProxyLease{ID: proxy.ID, Label: proxy.Label, DSN: dsn, owner: owner}, nil
}

// Report 记录出口结果。
func (p *ProxyPool) Report(lease *ProxyLease, ok bool) {
	if lease == nil || lease.legacy {
		return
	}
	_ = p.repo.Report(lease.ID, ok)
}

// Release 释放租约。
func (p *ProxyPool) Release(lease *ProxyLease) {
	if lease == nil || lease.legacy {
		return
	}
	_ = p.repo.Release(lease.ID, lease.owner)
}

// NewLegacyLease 包装一个显式传入的代理（-proxy 或 PAYLINK_PROXY），不参与池记账。
func NewLegacyLease(dsn string) *ProxyLease {
	return &ProxyLease{DSN: strings.TrimSpace(dsn), legacy: true}
}

func buildProxyDSN(proxy *cardpooldomain.Proxy, password string) string {
	if proxy == nil || strings.TrimSpace(proxy.Host) == "" || proxy.Port <= 0 {
		return ""
	}
	scheme := proxy.Scheme
	if scheme == "" {
		scheme = "http"
	}
	address := proxy.Host + ":" + strconv.Itoa(proxy.Port)
	if strings.TrimSpace(proxy.Username) == "" {
		return scheme + "://" + address
	}
	user := url.UserPassword(proxy.Username, password)
	return scheme + "://" + user.String() + "@" + address
}

func parseProxyStatus(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", cardpooldomain.ProxyStatusActive:
		return cardpooldomain.ProxyStatusActive, nil
	case cardpooldomain.ProxyStatusPaused:
		return cardpooldomain.ProxyStatusPaused, nil
	case cardpooldomain.ProxyStatusDead:
		return cardpooldomain.ProxyStatusDead, nil
	default:
		return "", errors.New("cardpool: 未知代理状态（active / paused / dead）")
	}
}
