package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func runCLI(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := run(context.Background(), args, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestCardsAddListRevealThroughCLI(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cards.json")

	code, stdout, stderr := runCLI(t,
		"cards", "add", "-cards", path,
		"-number", "4242 4242 4242 4242", "-expiry", "12/30", "-cvc", "123",
		"-holder", "ALICE TEST", "-label", "SupayCard 主卡",
		"-country", "US", "-state", "Oregon", "-postal", "97201", "-3ds", "未测",
	)
	if code != exitOK {
		t.Fatalf("add exit = %d, stderr = %s", code, stderr)
	}
	if !strings.Contains(stdout, "4242") || strings.Contains(stdout, "4242424242424242") {
		t.Fatalf("add 输出 = %s", stdout)
	}

	code, stdout, stderr = runCLI(t, "cards", "list", "-cards", path, "-json")
	if code != exitOK {
		t.Fatalf("list exit = %d, stderr = %s", code, stderr)
	}
	var payload struct {
		Cards []struct {
			ID           string `json:"id"`
			Bin          string `json:"bin"`
			Last4        string `json:"last4"`
			NumberMasked string `json:"number_masked"`
			Expiry       string `json:"expiry"`
			Status       string `json:"status"`
			ThreeDS      string `json:"three_ds"`
		} `json:"cards"`
		Count int `json:"count"`
	}
	if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
		t.Fatalf("解析 list JSON: %v\n%s", err, stdout)
	}
	if payload.Count != 1 || payload.Cards[0].Bin != "424242" || payload.Cards[0].Last4 != "4242" {
		t.Fatalf("list = %+v", payload)
	}
	if strings.Contains(stdout, "4242424242424242") {
		t.Fatal("list 不该输出完整卡号")
	}
	id := payload.Cards[0].ID

	code, stdout, stderr = runCLI(t, "cards", "reveal", "-cards", path, "-id", id)
	if code != exitOK {
		t.Fatalf("reveal exit = %d, stderr = %s", code, stderr)
	}
	if !strings.Contains(stdout, "4242424242424242") || !strings.Contains(stdout, "123") {
		t.Fatalf("reveal 输出 = %s", stdout)
	}
	if !strings.Contains(stderr, "reveal 审计") {
		t.Fatalf("reveal 应提示审计，stderr = %s", stderr)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读取卡库: %v", err)
	}
	if strings.Contains(string(raw), "4242424242424242") {
		t.Fatal("卡库文件里出现了明文卡号")
	}
	if _, err := os.Stat(path + ".key"); err != nil {
		t.Fatalf("应生成密钥文件: %v", err)
	}
}

func TestCardsUpdateResultDeleteThroughCLI(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cards.json")
	code, _, stderr := runCLI(t, "cards", "add", "-cards", path, "-number", "5555555555554444",
		"-expiry", "09/29", "-cvc", "321", "-holder", "BOB TEST")
	if code != exitOK {
		t.Fatalf("add exit = %d, stderr = %s", code, stderr)
	}

	code, stdout, stderr := runCLI(t, "cards", "list", "-cards", path, "-json")
	if code != exitOK {
		t.Fatalf("list exit = %d, stderr = %s", code, stderr)
	}
	var list struct {
		Cards []struct {
			ID string `json:"id"`
		} `json:"cards"`
	}
	if err := json.Unmarshal([]byte(stdout), &list); err != nil {
		t.Fatalf("解析: %v", err)
	}
	id := list.Cards[0].ID

	code, stdout, stderr = runCLI(t, "cards", "update", "-cards", path, "-id", id,
		"-status", "paused", "-3ds", "无", "-notes", "测试备注")
	if code != exitOK {
		t.Fatalf("update exit = %d, stderr = %s", code, stderr)
	}
	if !strings.Contains(stdout, "paused") || !strings.Contains(stdout, "none") {
		t.Fatalf("update 输出 = %s", stdout)
	}

	code, stdout, stderr = runCLI(t, "cards", "result", "-cards", path, "-id", id,
		"-result", "card_declined", "-3ds", "required", "-note", "ChatGPT Plus 被拒")
	if code != exitOK {
		t.Fatalf("result exit = %d, stderr = %s", code, stderr)
	}
	if !strings.Contains(stdout, "card_declined") || !strings.Contains(stdout, "dead") {
		t.Fatalf("result 输出 = %s", stdout)
	}

	code, stdout, stderr = runCLI(t, "cards", "events", "-cards", path, "-id", id)
	if code != exitOK {
		t.Fatalf("events exit = %d, stderr = %s", code, stderr)
	}
	for _, expected := range []string{"created", "updated", "result"} {
		if !strings.Contains(stdout, expected) {
			t.Fatalf("流水缺少 %q: %s", expected, stdout)
		}
	}

	code, stdout, stderr = runCLI(t, "cards", "events", "-cards", path, "-limit", "5")
	if code != exitOK {
		t.Fatalf("全库流水 exit = %d, stderr = %s", code, stderr)
	}
	if !strings.Contains(stdout, "created") || !strings.Contains(stdout, "4444") {
		t.Fatalf("全库流水输出 = %s", stdout)
	}

	code, stdout, stderr = runCLI(t, "cards", "next", "-cards", path)
	if code != exitFlowFail || !strings.Contains(stderr, "没有可用卡") {
		t.Fatalf("next 应在废卡时失败: exit=%d stderr=%s", code, stderr)
	}

	code, stdout, stderr = runCLI(t, "cards", "delete", "-cards", path, "-id", id)
	if code != exitOK || !strings.Contains(stdout, "剩 0 张") {
		t.Fatalf("delete exit = %d, stderr = %s, stdout = %s", code, stderr, stdout)
	}
}

func TestCardsRejectsInvalidCard(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cards.json")
	code, _, stderr := runCLI(t, "cards", "add", "-cards", path, "-number", "4242424242424241",
		"-expiry", "12/30", "-cvc", "123", "-holder", "X")
	if code != exitUsage {
		t.Fatalf("抄错卡号 exit = %d，stderr = %s", code, stderr)
	}
	if !strings.Contains(stderr, "Luhn") {
		t.Fatalf("错误提示 = %s", stderr)
	}
	if _, err := os.Stat(path); err == nil {
		t.Fatal("非法卡不应写盘")
	}

	code, _, stderr = runCLI(t, "cards", "add", "-cards", path, "-number", "4242424242424242",
		"-expiry", "01/20", "-cvc", "123", "-holder", "X")
	if code != exitUsage || !strings.Contains(stderr, "过期") {
		t.Fatalf("过期卡 exit = %d，stderr = %s", code, stderr)
	}
}

func TestCardsUsageErrors(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cards.json")

	if code, _, stderr := runCLI(t, "cards"); code != exitUsage || !strings.Contains(stderr, "paylink cards") {
		t.Fatalf("无子命令 exit = %d，stderr = %s", code, stderr)
	}
	if code, _, stderr := runCLI(t, "cards", "bogus"); code != exitUsage || !strings.Contains(stderr, "未知卡片子命令") {
		t.Fatalf("未知子命令 exit = %d，stderr = %s", code, stderr)
	}
	if code, stdout, _ := runCLI(t, "cards", "help"); code != exitOK || !strings.Contains(stdout, "paylink cards") {
		t.Fatalf("help exit = %d", code)
	}
	if code, _, stderr := runCLI(t, "cards", "export", "-cards", path); code != exitUsage || !strings.Contains(stderr, "-out") {
		t.Fatalf("缺少 -out exit = %d，stderr = %s", code, stderr)
	}

	t.Setenv("PAYLINK_ADMIN_TOKEN", "")
	code, _, stderr := runCLI(t, "serve", "-cards", path, "-listen", "127.0.0.1:0")
	if code != exitUsage || !strings.Contains(stderr, "访问令牌") {
		t.Fatalf("serve 缺令牌 exit = %d，stderr = %s", code, stderr)
	}
}

func TestCardsExportThroughCLI(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "cards.json")
	out := filepath.Join(dir, "plain.json")
	if code, _, stderr := runCLI(t, "cards", "add", "-cards", path, "-number", "378282246310005",
		"-expiry", "08/31", "-cvc", "1234", "-holder", "AMEX TEST"); code != exitOK {
		t.Fatalf("add exit = %d, stderr = %s", code, stderr)
	}
	code, stdout, stderr := runCLI(t, "cards", "export", "-cards", path, "-out", out)
	if code != exitOK {
		t.Fatalf("export exit = %d, stderr = %s", code, stderr)
	}
	if !strings.Contains(stdout, "已导出 1 张") {
		t.Fatalf("export 输出 = %s", stdout)
	}
	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatalf("读取导出: %v", err)
	}
	if !strings.Contains(string(raw), "378282246310005") {
		t.Fatal("导出应含明文卡号")
	}
	info, err := os.Stat(out)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("导出权限 = %o", perm)
	}
}
