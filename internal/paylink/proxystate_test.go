package paylink

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestProxyStateRedactsPicksFreshLine(t *testing.T) {
	state, err := LoadProxyState("", time.Minute)
	if err != nil {
		t.Fatalf("LoadProxyState: %v", err)
	}
	chosen, err := state.Pick([]string{"http://a:1080", "http://b:1080"})
	if err != nil {
		t.Fatalf("Pick: %v", err)
	}
	if chosen == "" {
		t.Fatal("应选出代理")
	}
	state.Report("http://a:1080", false)
	state.Report("http://a:1080", false)
	chosen, err = state.Pick([]string{"http://a:1080", "http://b:1080"})
	if err != nil {
		t.Fatalf("Pick: %v", err)
	}
	if chosen != "http://b:1080" {
		t.Fatalf("失败过的线路应排后，选中 %q", chosen)
	}
}

func TestProxyStateSkipsCoolingLines(t *testing.T) {
	state, err := LoadProxyState("", time.Hour)
	if err != nil {
		t.Fatalf("LoadProxyState: %v", err)
	}
	state.Report("http://dead:1080", false)
	if _, err := state.Pick([]string{"http://dead:1080"}); err == nil {
		t.Fatal("全部冷却时应报错")
	}
	entry := state.Entries()["http://dead:1080"]
	if !entry.CooldownUntil.After(time.Now()) {
		t.Fatalf("冷却时间未设置: %+v", entry)
	}
	if entry.Bans != 1 || entry.Failures != 1 {
		t.Fatalf("失败计数 = %+v", entry)
	}

	// 成功一次要能立刻解除冷却与计数。
	state.Report("http://dead:1080", true)
	entry = state.Entries()["http://dead:1080"]
	if !entry.CooldownUntil.IsZero() || entry.Failures != 0 || !entry.LastOK {
		t.Fatalf("成功未清零: %+v", entry)
	}
	chosen, err := state.Pick([]string{"http://dead:1080"})
	if err != nil || chosen != "http://dead:1080" {
		t.Fatalf("恢复后应可再次选中: %q / %v", chosen, err)
	}
}

func TestProxyStateCooldownBacksOff(t *testing.T) {
	state, err := LoadProxyState("", 10*time.Minute)
	if err != nil {
		t.Fatalf("LoadProxyState: %v", err)
	}
	state.Report("http://x:1", false)
	first := state.Entries()["http://x:1"].CooldownUntil
	state.Report("http://x:1", false)
	second := state.Entries()["http://x:1"].CooldownUntil
	if !second.After(first) {
		t.Fatalf("连续失败应延长冷却: %s -> %s", first, second)
	}
	for i := 0; i < 10; i++ {
		state.Report("http://x:1", false)
	}
	final := state.Entries()["http://x:1"].CooldownUntil.Sub(time.Now())
	if final > 5*time.Hour {
		t.Fatalf("冷却应有上限，当前 %s", final)
	}
}

func TestProxyStateSaveRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "proxy_state.json")
	state, err := LoadProxyState(path, time.Minute)
	if err != nil {
		t.Fatalf("LoadProxyState: %v", err)
	}
	state.Report("http://a:1", false)
	if err := state.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if len(raw) == 0 {
		t.Fatal("状态文件为空")
	}
	if mode := fileMode(t, path); mode != 0o600 {
		t.Fatalf("状态文件权限 = %o，应为 0600", mode)
	}

	reloaded, err := LoadProxyState(path, time.Minute)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	entry, ok := reloaded.Entries()["http://a:1"]
	if !ok || entry.Failures != 1 {
		t.Fatalf("状态未持久化: %+v", entry)
	}
}

func TestProxyStateToleratesCorruptFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "broken.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	state, err := LoadProxyState(path, time.Minute)
	if err != nil {
		t.Fatalf("损坏的状态文件不该阻断任务: %v", err)
	}
	if len(state.Entries()) != 0 {
		t.Fatal("损坏文件应重建为空状态")
	}
}

func TestProxyStateEmptyCandidatesDirect(t *testing.T) {
	state, err := LoadProxyState("", time.Minute)
	if err != nil {
		t.Fatalf("LoadProxyState: %v", err)
	}
	chosen, err := state.Pick(nil)
	if err != nil || chosen != "" {
		t.Fatalf("无候选应直连: %q / %v", chosen, err)
	}
	// 直连不上报，也不应写入状态。
	state.Report("", false)
	if len(state.Entries()) != 0 {
		t.Fatal("直连不该产生代理记录")
	}
}

func fileMode(t *testing.T, path string) os.FileMode {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	return info.Mode().Perm()
}
