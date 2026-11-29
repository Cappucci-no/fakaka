package paylink

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

// ProxyEntry 是单个代理的冷却记账，等价于社区脚本里的 proxy_state.json 条目。
type ProxyEntry struct {
	Failures      int       `json:"failures"`
	Bans          int       `json:"bans"`
	CooldownUntil time.Time `json:"cooldown_until,omitempty"`
	LastUsedAt    time.Time `json:"last_used_at,omitempty"`
	LastOK        bool      `json:"last_ok"`
}

// ProxyState 维护代理池的冷却状态。提链本身必须在同一出口 IP 上跑完，这里只解决
// 「下一次任务该挑哪条线路」：冷却中的线路会被跳过，失败次数越多冷却越久。
type ProxyState struct {
	path     string
	cooldown time.Duration
	mu       sync.Mutex
	entries  map[string]*ProxyEntry
}

type proxyStateFile struct {
	Proxies map[string]*ProxyEntry `json:"proxies"`
}

// LoadProxyState 读取状态文件；文件不存在时返回空状态，不会报错。
func LoadProxyState(path string, cooldown time.Duration) (*ProxyState, error) {
	if cooldown <= 0 {
		cooldown = 10 * time.Minute
	}
	state := &ProxyState{
		path:     path,
		cooldown: cooldown,
		entries:  map[string]*ProxyEntry{},
	}
	if path == "" {
		return state, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return state, nil
		}
		return nil, fmt.Errorf("读取代理状态 %s: %w", path, err)
	}
	var file proxyStateFile
	if err := json.Unmarshal(raw, &file); err != nil {
		// 状态文件被写坏不该阻断提链，丢掉重建即可。
		return state, nil
	}
	for proxy, entry := range file.Proxies {
		if entry != nil {
			state.entries[proxy] = entry
		}
	}
	return state, nil
}

// Pick 从候选里挑一条可用线路：跳过冷却中的，优先失败次数少、最久未用的。
// 没有候选时返回空串，表示直连。
func (s *ProxyState) Pick(candidates []string) (string, error) {
	if len(candidates) == 0 {
		return "", nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	usable := make([]string, 0, len(candidates))
	var earliest time.Time
	for _, proxy := range candidates {
		if proxy == "" {
			continue
		}
		entry := s.entries[proxy]
		if entry == nil {
			usable = append(usable, proxy)
			continue
		}
		if entry.CooldownUntil.After(now) {
			if earliest.IsZero() || entry.CooldownUntil.Before(earliest) {
				earliest = entry.CooldownUntil
			}
			continue
		}
		usable = append(usable, proxy)
	}
	if len(usable) == 0 {
		return "", fmt.Errorf("代理池全部处于冷却中，最早解除时间 %s", earliest.Format(time.RFC3339))
	}
	sort.Slice(usable, func(i, j int) bool {
		left, right := s.entries[usable[i]], s.entries[usable[j]]
		leftFailures, rightFailures := 0, 0
		var leftUsed, rightUsed time.Time
		if left != nil {
			leftFailures, leftUsed = left.Failures, left.LastUsedAt
		}
		if right != nil {
			rightFailures, rightUsed = right.Failures, right.LastUsedAt
		}
		if leftFailures != rightFailures {
			return leftFailures < rightFailures
		}
		return leftUsed.Before(rightUsed)
	})
	chosen := usable[0]
	entry := s.entry(chosen)
	entry.LastUsedAt = now
	return chosen, nil
}

// Report 记录一次线路结果。失败会按次数递增冷却时长，成功则清零。
func (s *ProxyState) Report(proxy string, ok bool) {
	if proxy == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.entry(proxy)
	now := time.Now()
	entry.LastUsedAt = now
	entry.LastOK = ok
	if ok {
		entry.Failures = 0
		entry.CooldownUntil = time.Time{}
		return
	}
	entry.Failures++
	entry.Bans++
	penalty := s.cooldown * time.Duration(entry.Failures)
	if limit := s.cooldown * 4; penalty > limit {
		penalty = limit
	}
	entry.CooldownUntil = now.Add(penalty)
}

// Entries 返回状态副本，供 CLI 打印。
func (s *ProxyState) Entries() map[string]ProxyEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]ProxyEntry, len(s.entries))
	for proxy, entry := range s.entries {
		out[proxy] = *entry
	}
	return out
}

// Save 原子写回状态文件。
func (s *ProxyState) Save() error {
	if s.path == "" {
		return nil
	}
	s.mu.Lock()
	file := proxyStateFile{Proxies: make(map[string]*ProxyEntry, len(s.entries))}
	for proxy, entry := range s.entries {
		copied := *entry
		file.Proxies[proxy] = &copied
	}
	s.mu.Unlock()

	raw, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		return fmt.Errorf("编码代理状态: %w", err)
	}
	if dir := filepath.Dir(s.path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("创建代理状态目录 %s: %w", dir, err)
		}
	}
	temp := s.path + ".tmp"
	if err := os.WriteFile(temp, raw, 0o600); err != nil {
		return fmt.Errorf("写入代理状态 %s: %w", temp, err)
	}
	if err := os.Rename(temp, s.path); err != nil {
		return fmt.Errorf("替换代理状态 %s: %w", s.path, err)
	}
	return nil
}

func (s *ProxyState) entry(proxy string) *ProxyEntry {
	entry, ok := s.entries[proxy]
	if !ok {
		entry = &ProxyEntry{}
		s.entries[proxy] = entry
	}
	return entry
}
