// Package cardpoolapp 把 paylink 卡库包（internal/paylink）暴露成管理后台的用例层。
//
// 卡库本身是单文件 JSON + AES-256-GCM 字段级加密，存放在 PAYLINK_CARDS（默认
// ./cards.json），paylink CLI 与主后端读同一份文件。这里只做懒加载和错误归一，
// 不复制任何卡数据到数据库：主后端进程常驻时以它为主，paylink CLI 的每次操作
// 是独立进程读-改-写，二者不要同时对同一文件做写操作。
package cardpoolapp

import (
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/Fakaka/internal/paylink"
)

// ErrUnavailable 表示卡库打不开：路径不存在只是会新建，真正会命中的是密钥不匹配
// 或文件权限问题，这类错误不该被当成「卡片参数不对」回给前端。
var ErrUnavailable = errors.New("cardpool: 卡库不可用")

// CardRepository 是卡池持久化端口：文件版与 SQLite 版都实现它，用例层不感知存储形态。
type CardRepository interface {
	Path() string
	Count() int
	List(filter paylink.CardFilter) []paylink.CardView
	Get(id string) (paylink.CardView, error)
	Events(id string) ([]paylink.CardEvent, error)
	AllEvents(limit int) []paylink.CardEventEntry
	Create(in paylink.CardInput) (paylink.CardView, error)
	Update(id string, in paylink.CardInput) (paylink.CardView, error)
	Delete(id string) error
	Reveal(id string) (paylink.CardReveal, error)
	RecordResult(id, result, threeDS, note string) (paylink.CardView, error)
	NextActive() (paylink.CardView, error)
	LeaseNext(owner string, ttl time.Duration) (paylink.CardView, error)
	Lease(id, owner string, ttl time.Duration) (paylink.CardView, error)
	ReleaseIfOwner(id, owner string) error
}

// 文件版卡库天然满足端口，主站切到 SQLite 后仍保留它做离线迁移与兜底。
var _ CardRepository = (*paylink.CardStore)(nil)

// Service 是卡库用例层。文件模式下懒加载 CardStore；库模式下直接持有仓库实现。
type Service struct {
	path string

	mu       sync.Mutex
	store    *paylink.CardStore
	repo     CardRepository
	baseURLs *paylinkBaseURLs
	proxies  *ProxyPool
}

// NewService 创建文件模式用例层，path 为空时复用 paylink 的默认解析（PAYLINK_CARDS / cards.json）。
func NewService(path string) *Service {
	if path == "" {
		path = paylink.DefaultCardStorePath()
	}
	return &Service{path: path}
}

// SetProxyPool 注入出口池：直付时会按「一单一出口」租一条代理，池未配置时回落到
// PAYLINK_PROXY 或代理池参数。
func (s *Service) SetProxyPool(pool *ProxyPool) { s.proxies = pool }

// NewRepositoryService 创建库模式用例层（主站默认走这条）。
func NewRepositoryService(repo CardRepository) *Service {
	service := &Service{repo: repo}
	if repo != nil {
		service.path = repo.Path()
	}
	return service
}

// Path 返回卡库文件路径，供启动日志与排障使用。
func (s *Service) Path() string { return s.path }

// List 返回掩码视图与库内总数。
func (s *Service) List(filter paylink.CardFilter) ([]paylink.CardView, int, error) {
	store, err := s.handle()
	if err != nil {
		return nil, 0, err
	}
	return store.List(filter), store.Count(), nil
}

// Get 按 ID 返回单卡掩码视图。
func (s *Service) Get(id string) (paylink.CardView, error) {
	store, err := s.handle()
	if err != nil {
		return paylink.CardView{}, err
	}
	return store.Get(id)
}

// Create 校验并写入一张新卡。
func (s *Service) Create(in paylink.CardInput) (paylink.CardView, error) {
	store, err := s.handle()
	if err != nil {
		return paylink.CardView{}, err
	}
	return store.Create(in)
}

// Update 局部更新一张卡，空字段保持原值。
func (s *Service) Update(id string, in paylink.CardInput) (paylink.CardView, error) {
	store, err := s.handle()
	if err != nil {
		return paylink.CardView{}, err
	}
	return store.Update(id, in)
}

// Delete 删除一张卡。
func (s *Service) Delete(id string) error {
	store, err := s.handle()
	if err != nil {
		return err
	}
	return store.Delete(id)
}

// Reveal 读取明文卡号与 CVV，卡库会记一条审计事件。
func (s *Service) Reveal(id string) (paylink.CardReveal, error) {
	store, err := s.handle()
	if err != nil {
		return paylink.CardReveal{}, err
	}
	return store.Reveal(id)
}

// RecordResult 记录一次直付结果（成功 / 被拒 / 3DS 分支）。
func (s *Service) RecordResult(id, result, threeDS, note string) (paylink.CardView, error) {
	store, err := s.handle()
	if err != nil {
		return paylink.CardView{}, err
	}
	return store.RecordResult(id, result, threeDS, note)
}

// CardEvents 返回单卡审计流水。
func (s *Service) CardEvents(id string) ([]paylink.CardEvent, error) {
	store, err := s.handle()
	if err != nil {
		return nil, err
	}
	return store.Events(id)
}

// AllEvents 返回全库审计流水（时间倒序）。
func (s *Service) AllEvents(limit int) ([]paylink.CardEventEntry, error) {
	store, err := s.handle()
	if err != nil {
		return nil, err
	}
	return store.AllEvents(limit), nil
}

// NextActive 挑一张可用卡，供后续 card 直付链路使用。
func (s *Service) NextActive() (paylink.CardView, error) {
	store, err := s.handle()
	if err != nil {
		return paylink.CardView{}, err
	}
	return store.NextActive()
}

func (s *Service) handle() (CardRepository, error) {
	if s.repo != nil {
		return s.repo, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.store != nil {
		return s.store, nil
	}
	store, err := paylink.OpenCardStore(s.path)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	s.store = store
	return store, nil
}
