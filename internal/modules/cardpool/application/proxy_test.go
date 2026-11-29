package cardpoolapp

import (
	"errors"
	"strings"
	"testing"
	"time"

	cardpooldomain "github.com/Fakaka/internal/modules/cardpool/domain"
)

type fakeProxyRepo struct {
	proxies []*cardpooldomain.Proxy
	leased  map[uint]string
	reports map[uint]int
}

func newFakeProxyRepo() *fakeProxyRepo {
	return &fakeProxyRepo{leased: map[uint]string{}, reports: map[uint]int{}}
}

func (r *fakeProxyRepo) Create(proxy *cardpooldomain.Proxy, password string) error {
	proxy.ID = uint(len(r.proxies) + 1)
	proxy.PasswordCipher = "sealed:" + password
	r.proxies = append(r.proxies, proxy)
	return nil
}

func (r *fakeProxyRepo) Update(uint, string, string, string) error { return nil }
func (r *fakeProxyRepo) Delete(uint) error                         { return nil }
func (r *fakeProxyRepo) List() ([]cardpooldomain.Proxy, error) {
	out := make([]cardpooldomain.Proxy, 0, len(r.proxies))
	for _, proxy := range r.proxies {
		out = append(out, *proxy)
	}
	return out, nil
}

func (r *fakeProxyRepo) Lease(owner string, _ time.Duration) (*cardpooldomain.Proxy, error) {
	for _, proxy := range r.proxies {
		if proxy.Status != cardpooldomain.ProxyStatusActive {
			continue
		}
		if r.leased[proxy.ID] != "" {
			continue
		}
		r.leased[proxy.ID] = owner
		return proxy, nil
	}
	return nil, cardpooldomain.ErrProxyUnavailable
}

func (r *fakeProxyRepo) Release(id uint, owner string) error {
	if r.leased[id] == owner {
		delete(r.leased, id)
	}
	return nil
}

func (r *fakeProxyRepo) Report(id uint, ok bool) error {
	r.reports[id]++
	if !ok {
		return nil
	}
	return nil
}

func (r *fakeProxyRepo) Password(proxy *cardpooldomain.Proxy) (string, error) {
	return strings.TrimPrefix(proxy.PasswordCipher, "sealed:"), nil
}

func TestProxyPoolBuildsDSNAndRecords(t *testing.T) {
	repo := newFakeProxyRepo()
	pool := NewProxyPool(repo)

	proxy, err := pool.Create(ProxyInput{
		Label: "ph-1", Host: "ph.example.com", Port: 8080,
		Username: "user", Password: "p@ss word", Region: "ph",
	})
	if err != nil {
		t.Fatalf("新增代理: %v", err)
	}
	if proxy.Region != "PH" || proxy.Status != cardpooldomain.ProxyStatusActive {
		t.Fatalf("代理字段 = %+v", proxy)
	}
	if proxy.PasswordCipher == "p@ss word" {
		t.Fatal("密码应以密文保存")
	}

	lease, err := pool.Lease("owner-1")
	if err != nil {
		t.Fatalf("租代理: %v", err)
	}
	if !strings.HasPrefix(lease.DSN, "http://user:") || !strings.Contains(lease.DSN, "@ph.example.com:8080") {
		t.Fatalf("DSN = %q", lease.DSN)
	}
	if strings.Contains(lease.DSN, "p@ss word") {
		t.Fatalf("DSN 未转义密码: %q", lease.DSN)
	}
	if _, err := pool.Lease("owner-2"); !errors.Is(err, cardpooldomain.ErrProxyUnavailable) {
		t.Fatalf("第二条租约错误 = %v", err)
	}

	pool.Report(lease, true)
	pool.Release(lease)
	if repo.reports[lease.ID] != 1 {
		t.Fatalf("上报次数 = %d", repo.reports[lease.ID])
	}
	if _, err := pool.Lease("owner-3"); err != nil {
		t.Fatalf("释放后应能再租: %v", err)
	}
}

func TestProxyPoolRejectsBadInput(t *testing.T) {
	pool := NewProxyPool(newFakeProxyRepo())
	if _, err := pool.Create(ProxyInput{Host: "h", Port: 0}); !errors.Is(err, ErrPayInvalid) {
		t.Fatalf("端口错误 = %v", err)
	}
	if _, err := pool.Create(ProxyInput{Host: "h", Port: 1, Scheme: "socks5"}); !errors.Is(err, ErrPayInvalid) {
		t.Fatalf("协议错误 = %v", err)
	}
}

func TestLeaseProxySelection(t *testing.T) {
	repo := newFakeProxyRepo()
	pool := NewProxyPool(repo)
	if _, err := pool.Create(ProxyInput{Host: "ph.example.com", Port: 8080}); err != nil {
		t.Fatalf("新增代理: %v", err)
	}
	service := &Service{repo: nil, proxies: pool}

	// 显式 -proxy 优先，且不占用池。
	lease, err := service.leaseProxy("owner-1", PayRequest{Proxy: "http://explicit:1080"})
	if err != nil || lease.DSN != "http://explicit:1080" {
		t.Fatalf("显式代理 = %+v, %v", lease, err)
	}
	if len(repo.leased) != 0 {
		t.Fatal("显式代理不该占用池内租约")
	}

	// 池模式租到代理。
	lease, err = service.leaseProxy("owner-2", PayRequest{})
	if err != nil {
		t.Fatalf("池租约: %v", err)
	}
	if !strings.Contains(lease.DSN, "ph.example.com:8080") {
		t.Fatalf("池租约 DSN = %q", lease.DSN)
	}
}
