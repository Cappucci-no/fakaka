package protocol

import (
	"context"
	"sync"
	"time"
)

// 客户端节流参数（包级变量，测试可覆盖）。
// 上游默认限流是每个 Key 60 次/分钟。补充间隔 1250ms 即约 48 次/分钟，
// 加上 10 次突发额度，第一分钟最多发出 58 次，压在 60 次/分钟以下；
// 突发额度用来覆盖「打开导入弹窗同时请求列表 + 分类 + 统计」这类正常操作，
// 又不会在批量翻页导入时先把额度打满、触发上游封禁。
var (
	requestBurst    = 10
	requestInterval = 1250 * time.Millisecond
)

// SetRequestPacing 覆盖客户端节流参数并返回还原函数。
// 供测试使用：其它包遍历大量请求时关闭节流，避免测试被令牌桶拖慢数分钟。
// burst 或 interval 小于等于 0 表示关闭节流。
func SetRequestPacing(burst int, interval time.Duration) (restore func()) {
	oldBurst, oldInterval := requestBurst, requestInterval
	requestBurst, requestInterval = burst, interval
	return func() {
		requestBurst, requestInterval = oldBurst, oldInterval
	}
}

// pacer 按 baseURL|apiKey 共享的令牌桶。
// GetAdapter 每次调用都会新建适配器实例，节流状态挂在实例上会随每次调用重置，
// 批量导入时就起不到限流作用，所以按远端身份共享。
type pacer struct {
	mu     sync.Mutex
	tokens float64
	last   time.Time
}

var (
	pacersMu sync.Mutex
	pacers   = map[string]*pacer{}
)

func pacerFor(key string) *pacer {
	pacersMu.Lock()
	defer pacersMu.Unlock()
	p, ok := pacers[key]
	if !ok {
		p = &pacer{tokens: float64(requestBurst)}
		pacers[key] = p
	}
	return p
}

// wait 取一个令牌，必要时阻塞到令牌可用。上游已经限流时由重试逻辑兜底。
func (p *pacer) wait(ctx context.Context) error {
	if requestInterval <= 0 || requestBurst <= 0 {
		return nil
	}
	for {
		p.mu.Lock()
		now := time.Now()
		if p.last.IsZero() {
			p.last = now
		}
		p.tokens += float64(now.Sub(p.last)) / float64(requestInterval)
		if p.tokens > float64(requestBurst) {
			p.tokens = float64(requestBurst)
		}
		p.last = now
		if p.tokens >= 1 {
			p.tokens--
			p.mu.Unlock()
			return nil
		}
		wait := time.Duration((1 - p.tokens) * float64(requestInterval))
		p.mu.Unlock()

		timer := time.NewTimer(wait)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		}
	}
}
