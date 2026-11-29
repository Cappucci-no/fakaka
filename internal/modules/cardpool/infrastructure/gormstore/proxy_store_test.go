package cardpoolgormstore

import (
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	cardpooldomain "github.com/Fakaka/internal/modules/cardpool/domain"
	"github.com/Fakaka/internal/paylink"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func openProxyStore(t *testing.T) (*ProxyStore, *gorm.DB) {
	t.Helper()
	name := fmt.Sprintf("file:proxytest%d?mode=memory&cache=shared", atomic.AddInt64(&testDBCounter, 1))
	db, err := gorm.Open(sqlite.Open(name), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatalf("打开测试库: %v", err)
	}
	if err := db.AutoMigrate(&cardpooldomain.Proxy{}); err != nil {
		t.Fatalf("建表: %v", err)
	}
	key := make([]byte, 32)
	for index := range key {
		key[index] = byte(index + 1)
	}
	store := NewProxyStore(db, func() (*paylink.CardCipher, error) { return paylink.NewCardCipher(key) })
	store.now = func() time.Time { return time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC) }
	return store, db
}

func TestProxyLeaseExclusiveAndRelease(t *testing.T) {
	store, _ := openProxyStore(t)
	if err := store.Create(&cardpooldomain.Proxy{Label: "ph-1", Host: "ph.example.com", Port: 8080}, "secret"); err != nil {
		t.Fatalf("建代理: %v", err)
	}
	if err := store.Create(&cardpooldomain.Proxy{Label: "ph-2", Host: "ph2.example.com", Port: 8080}, ""); err != nil {
		t.Fatalf("建代理 2: %v", err)
	}

	first, err := store.Lease("owner-1", time.Minute)
	if err != nil {
		t.Fatalf("租代理: %v", err)
	}
	if first.Label != "ph-1" {
		t.Fatalf("首次应租最久未用的，实际 %s", first.Label)
	}
	password, err := store.Password(first)
	if err != nil || password != "secret" {
		t.Fatalf("解密密码 = %q, %v", password, err)
	}
	second, err := store.Lease("owner-2", time.Minute)
	if err != nil {
		t.Fatalf("租第二条: %v", err)
	}
	if second.ID == first.ID {
		t.Fatalf("同一时刻不应把同一条代理租给两个任务")
	}
	if _, err := store.Lease("owner-3", time.Minute); !errors.Is(err, cardpooldomain.ErrProxyUnavailable) {
		t.Fatalf("两条都租出后应无可用: %v", err)
	}

	// 属主不符释放无效，正确属主可释放。
	if err := store.Release(first.ID, "owner-x"); err != nil {
		t.Fatalf("错误释放: %v", err)
	}
	if _, err := store.Lease("owner-4", time.Minute); !errors.Is(err, cardpooldomain.ErrProxyUnavailable) {
		t.Fatal("错误的属主不应释放租约")
	}
	if err := store.Release(first.ID, "owner-1"); err != nil {
		t.Fatalf("释放: %v", err)
	}
	if _, err := store.Lease("owner-5", time.Minute); err != nil {
		t.Fatalf("释放后应能再租: %v", err)
	}
}

func TestProxyReportCooldownAndDead(t *testing.T) {
	store, db := openProxyStore(t)
	if err := store.Create(&cardpooldomain.Proxy{Label: "ph", Host: "ph.example.com", Port: 8080}, ""); err != nil {
		t.Fatalf("建代理: %v", err)
	}
	var proxy cardpooldomain.Proxy
	if err := db.First(&proxy).Error; err != nil {
		t.Fatalf("读代理: %v", err)
	}

	if err := store.Report(proxy.ID, false); err != nil {
		t.Fatalf("失败上报: %v", err)
	}
	var after cardpooldomain.Proxy
	db.First(&after, proxy.ID)
	if after.Failures != 1 || after.CooldownUntil == nil {
		t.Fatalf("失败后 = failures %d cooldown %v", after.Failures, after.CooldownUntil)
	}
	// 冷却中不参与调度。
	if _, err := store.Lease("owner", time.Minute); !errors.Is(err, cardpooldomain.ErrProxyUnavailable) {
		t.Fatalf("冷却中应无可用: %v", err)
	}

	// 连续失败到上限转 dead。
	for index := 0; index < cardpooldomain.ProxyMaxFailures; index++ {
		_ = store.Report(proxy.ID, false)
	}
	var dead cardpooldomain.Proxy
	db.First(&dead, proxy.ID)
	if dead.Status != cardpooldomain.ProxyStatusDead {
		t.Fatalf("达到上限后状态 = %s", dead.Status)
	}

	// 成功上报清零。
	_ = store.Update(proxy.ID, cardpooldomain.ProxyStatusActive, "", "")
	if err := store.Report(proxy.ID, true); err != nil {
		t.Fatalf("成功上报: %v", err)
	}
	// 每次读进新的结构体：复用结构体时 GORM 不会把 NULL 写回已有的 *time.Time 字段。
	var recovered cardpooldomain.Proxy
	db.First(&recovered, proxy.ID)
	if recovered.Failures != 0 || recovered.CooldownUntil != nil || recovered.LastOK == nil {
		t.Fatalf("成功上报后 = %+v", recovered)
	}
}
