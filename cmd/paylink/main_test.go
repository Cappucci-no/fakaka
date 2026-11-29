package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Fakaka/internal/paylink"
)

func TestProfilesModeListsAllChannels(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run(context.Background(), []string{"-mode", "profiles"}, &stdout, &stderr)
	if code != exitOK {
		t.Fatalf("exit = %d, stderr = %s", code, stderr.String())
	}
	for _, expected := range []string{"ideal", "kakao_pay", "momo", "gcash", "pre_confirm"} {
		if !strings.Contains(stdout.String(), expected) {
			t.Fatalf("缺少 %q: %s", expected, stdout.String())
		}
	}
}

func TestDryRunPrintsPlanAndWritesJSON(t *testing.T) {
	dir := t.TempDir()
	jsonPath := filepath.Join(dir, "out", "result.json")
	var stdout, stderr bytes.Buffer
	code := run(context.Background(), []string{
		"-dry-run", "-profile", "momo", "-json", jsonPath, "-pretty", "-quiet",
	}, &stdout, &stderr)
	if code != exitOK {
		t.Fatalf("exit = %d, stderr = %s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "momo (VN/VND)") {
		t.Fatalf("摘要缺少档案信息: %s", stdout.String())
	}
	raw, err := os.ReadFile(jsonPath)
	if err != nil {
		t.Fatalf("读取 JSON: %v", err)
	}
	var payload struct {
		OK     bool `json:"ok"`
		Result struct {
			Profile           string `json:"profile"`
			PaymentMethodType string `json:"payment_method_type"`
			Steps             []struct {
				Name    string `json:"name"`
				Skipped bool   `json:"skipped"`
			} `json:"steps"`
		} `json:"result"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("解析 JSON: %v", err)
	}
	if payload.Result.Profile != "momo" || payload.Result.PaymentMethodType != "momo" {
		t.Fatalf("JSON 档案字段 = %+v", payload.Result)
	}
	if len(payload.Result.Steps) != 12 {
		t.Fatalf("JSON 计划步骤 = %d", len(payload.Result.Steps))
	}
	if payload.Result.Steps[0].Name != "session" {
		t.Fatalf("首步 = %+v", payload.Result.Steps[0])
	}
}

func TestInvalidModeExitsWithUsage(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run(context.Background(), []string{"-mode", "whatever"}, &stdout, &stderr)
	if code != exitUsage {
		t.Fatalf("exit = %d, stderr = %s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "未知模式") {
		t.Fatalf("缺少提示: %s", stderr.String())
	}
}

func TestDetectWithoutCredentialsFails(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run(context.Background(), []string{"-mode", "detect", "-detect-list", "ideal"}, &stdout, &stderr)
	if code != exitFlowFail {
		t.Fatalf("exit = %d, stderr = %s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "登录态") {
		t.Fatalf("错误应提示缺少登录态: %s", stderr.String())
	}
}

func TestExtractRequiresCredentials(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run(context.Background(), []string{"-profile", "ideal"}, &stdout, &stderr)
	if code != exitFlowFail {
		t.Fatalf("exit = %d, stderr = %s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "失败") {
		t.Fatalf("缺少失败提示: %s", stderr.String())
	}
}

func TestSplitProxyPool(t *testing.T) {
	pool, err := splitProxyPool("http://a:1, http://b:2")
	if err != nil {
		t.Fatalf("split: %v", err)
	}
	if len(pool) != 2 || pool[1] != "http://b:2" {
		t.Fatalf("pool = %v", pool)
	}
	if pool, err := splitProxyPool(""); err != nil || pool != nil {
		t.Fatalf("空串应返回 nil: %v / %v", pool, err)
	}

	dir := t.TempDir()
	path := filepath.Join(dir, "pool.txt")
	content := "# comment\n\nhttp://c:3\nhttp://d:4\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	pool, err = splitProxyPool("@" + path)
	if err != nil {
		t.Fatalf("split file: %v", err)
	}
	if len(pool) != 2 || pool[0] != "http://c:3" {
		t.Fatalf("pool = %v", pool)
	}
	if _, err := splitProxyPool("@" + filepath.Join(dir, "missing.txt")); err == nil {
		t.Fatal("缺失的池文件应报错")
	}
}

func TestParseFlagsRejectsBrokenExtraCookie(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run(context.Background(), []string{"-dry-run", "-extra-cookie", "noequalsign"}, &stdout, &stderr)
	if code != exitUsage {
		t.Fatalf("exit = %d, stderr = %s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "extra-cookie") {
		t.Fatalf("缺少提示: %s", stderr.String())
	}
}

func TestEnvFallbackForCookies(t *testing.T) {
	t.Setenv("CHATGPT_SESSION_TOKEN", "env-token")
	opts, err := parseFlags([]string{"-dry-run"}, &bytes.Buffer{})
	if err != nil {
		t.Fatalf("parseFlags: %v", err)
	}
	if opts.sessionToken != "env-token" {
		t.Fatalf("session token = %q", opts.sessionToken)
	}
	if opts.retries != paylink.DefaultRetries {
		t.Fatalf("retries 默认值 = %d", opts.retries)
	}
	cfg, err := opts.toConfig(&bytes.Buffer{})
	if err != nil {
		t.Fatalf("toConfig: %v", err)
	}
	if err := cfg.Normalize(); err != nil {
		t.Fatalf("Normalize: %v", err)
	}
	if !strings.Contains(cfg.CookieHeader, "__Secure-next-auth.session-token=env-token") {
		t.Fatalf("cookie = %q", cfg.CookieHeader)
	}
}
