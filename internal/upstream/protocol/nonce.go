package protocol

import (
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

// NonceStore 防重放 Nonce 存储：Put 返回 false 表示该 Nonce 在有效期内已出现过。
// 并发安全；实现必须保证同一 Nonce 的并发 Put 只有一个成功。
type NonceStore interface {
	Put(nonce string, ttl time.Duration) bool
}

// defaultNonceTTL 服务端 Nonce 查重的保留时长。
// 与时间戳 ±60s 窗口对齐并留少量余量：窗口外的重放会被时间戳校验拒绝，
// 窗口内的重放由本存储拒绝。
const defaultNonceTTL = 65 * time.Second

// DefaultNonceStore 进程级共享 Nonce 存储（内存实现）。
// 单实例部署足够；多实例部署时替换为共享存储（如 Redis）实现并注入。
var DefaultNonceStore NonceStore = NewMemoryNonceStore(defaultNonceTTL)

// MemoryNonceStore 基于 map 的 TTL Nonce 存储。
type MemoryNonceStore struct {
	mu      sync.Mutex
	entries map[string]time.Time
	ttl     time.Duration
	// lastSweep 上次惰性清理时间，避免每次 Put 都全表扫描。
	lastSweep time.Time
}

// NewMemoryNonceStore 创建内存 Nonce 存储，ttl 为 Nonce 保留时长。
func NewMemoryNonceStore(ttl time.Duration) *MemoryNonceStore {
	return &MemoryNonceStore{
		entries:   make(map[string]time.Time),
		ttl:       ttl,
		lastSweep: time.Now(),
	}
}

// Put 登记 Nonce。已存在（且未过期）时返回 false，不覆盖原有过期时间。
func (s *MemoryNonceStore) Put(nonce string, ttl time.Duration) bool {
	if ttl <= 0 {
		ttl = s.ttl
	}
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()

	if now.Sub(s.lastSweep) >= s.ttl {
		for k, expireAt := range s.entries {
			if now.After(expireAt) {
				delete(s.entries, k)
			}
		}
		s.lastSweep = now
	}

	if _, ok := s.entries[nonce]; ok {
		return false
	}
	s.entries[nonce] = now.Add(ttl)
	return true
}

// NewNonce 生成随机 Nonce：32 位小写 hex（uuid v4 去连字符），
// 满足 16–128 长度与字符集要求。
func NewNonce() string {
	return strings.ReplaceAll(uuid.NewString(), "-", "")
}
