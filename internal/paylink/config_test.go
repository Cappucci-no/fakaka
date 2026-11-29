package paylink

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestConfigNormalizeFillsDefaults(t *testing.T) {
	cfg := &Config{Profile: "ideal", Retries: 3}
	if err := cfg.Normalize(); err != nil {
		t.Fatalf("normalize: %v", err)
	}
	if cfg.OAIBaseURL != "https://chatgpt.com" || cfg.StripeBaseURL != "https://api.stripe.com" {
		t.Fatalf("base url = %q / %q", cfg.OAIBaseURL, cfg.StripeBaseURL)
	}
	if cfg.PlanName != defaultPlanName || cfg.EntryPoint != defaultEntryPoint || cfg.CheckoutUIMode != defaultUIMode {
		t.Fatalf("plan 参数 = %q / %q / %q", cfg.PlanName, cfg.EntryPoint, cfg.CheckoutUIMode)
	}
	if cfg.Timeout != DefaultTimeout || cfg.PollTimeout != DefaultPollTimeout || cfg.PollInterval != DefaultPollInterval {
		t.Fatalf("超时 = %s / %s / %s", cfg.Timeout, cfg.PollTimeout, cfg.PollInterval)
	}
	if cfg.Retries != 3 {
		t.Fatalf("retries 应保留调用方设置，得到 %d", cfg.Retries)
	}
	if len(cfg.Steps) != 12 {
		t.Fatalf("默认步骤数 = %d", len(cfg.Steps))
	}
	if cfg.Referer != "https://chatgpt.com/" {
		t.Fatalf("referer = %q", cfg.Referer)
	}
}

func TestConfigResolveUsesProfileThenCountry(t *testing.T) {
	cfg := &Config{Profile: "kakao_pay"}
	if err := cfg.Normalize(); err != nil {
		t.Fatalf("normalize: %v", err)
	}
	profile, err := cfg.resolve()
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if profile.Name != "kakao_pay" || !profile.PreConfirm {
		t.Fatalf("profile = %+v", profile)
	}
	if cfg.Country != "KR" || cfg.Currency != "KRW" || cfg.Lang != "ko-KR" || cfg.Timezone != "Asia/Seoul" {
		t.Fatalf("档案未补齐: %q %q %q %q", cfg.Country, cfg.Currency, cfg.Lang, cfg.Timezone)
	}

	byCountry := &Config{Country: "IN"}
	if err := byCountry.Normalize(); err != nil {
		t.Fatalf("normalize: %v", err)
	}
	profile, err = byCountry.resolve()
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if profile.Name != "upi" || byCountry.Currency != "INR" {
		t.Fatalf("按国家解析失败: %+v / %q", profile, byCountry.Currency)
	}
}

func TestConfigResolveRejectsUnknownProfile(t *testing.T) {
	cfg := &Config{Profile: "paypal"}
	if err := cfg.Normalize(); err != nil {
		t.Fatalf("normalize: %v", err)
	}
	if _, err := cfg.resolve(); err == nil {
		t.Fatal("未知档案应当报错")
	}
}

func TestConfigBuildsSessionCookieOnce(t *testing.T) {
	cfg := &Config{
		SessionToken: "abc123",
		ExtraCookies: map[string]string{"cf_clearance": "clear", "_cf_bm": "bm"},
	}
	for i := 0; i < 3; i++ {
		if err := cfg.Normalize(); err != nil {
			t.Fatalf("normalize: %v", err)
		}
	}
	expected := "__Secure-next-auth.session-token=abc123; _cf_bm=bm; cf_clearance=clear"
	if cfg.CookieHeader != expected {
		t.Fatalf("cookie = %q，期望 %q", cfg.CookieHeader, expected)
	}
	if strings.Count(cfg.CookieHeader, "cf_clearance") != 1 {
		t.Fatal("额外 Cookie 被重复拼接")
	}
}

func TestConfigRejectsUnparseableProxy(t *testing.T) {
	cfg := &Config{Proxy: "://bad"}
	if err := cfg.Normalize(); err == nil {
		t.Fatal("非法代理应当报错")
	}
}

func TestMergeStepsKeepsBaseAndAppliesOverride(t *testing.T) {
	disabled := false
	merged := mergeSteps(defaultSteps(), map[string]StepOverride{
		StepOAITaxes: {Path: "/backend-api/payments/checkout/{session_id}/taxes/v2"},
		StepApprove:  {Enabled: &disabled, ExtraForm: map[string]string{"manual": "true"}},
		StepRetrieve: {Method: http.MethodPost},
	})
	if merged[StepOAITaxes].Path != "/backend-api/payments/checkout/{session_id}/taxes/v2" {
		t.Fatalf("override path 未生效: %q", merged[StepOAITaxes].Path)
	}
	if merged[StepOAITaxes].Method != http.MethodPost {
		t.Fatalf("override 覆盖路径时不该丢 method: %q", merged[StepOAITaxes].Method)
	}
	if merged[StepApprove].Enabled == nil || *merged[StepApprove].Enabled {
		t.Fatal("enabled=false 未生效")
	}
	if merged[StepApprove].ExtraForm["manual"] != "true" {
		t.Fatal("extra form 未生效")
	}
	if merged[StepRetrieve].Method != http.MethodPost {
		t.Fatal("method 覆盖未生效")
	}
	if merged[StepConfirm].Enabled == nil || !*merged[StepConfirm].Enabled {
		t.Fatal("未覆盖的步骤应保持默认启用")
	}
}

func TestLoadStepsFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "steps.json")
	content := `{"init":{"path":"/v1/payment_pages/{session_id}/init","extra_form":{"locale":"nl"}}}`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	steps, err := LoadStepsFile(path)
	if err != nil {
		t.Fatalf("LoadStepsFile: %v", err)
	}
	if steps[StepInit].ExtraForm["locale"] != "nl" {
		t.Fatalf("steps = %+v", steps)
	}
	if _, err := LoadStepsFile(filepath.Join(dir, "missing.json")); err == nil {
		t.Fatal("缺失文件应当报错")
	}
}

func TestStepOptionalDefaults(t *testing.T) {
	cfg := &Config{}
	if err := cfg.Normalize(); err != nil {
		t.Fatalf("normalize: %v", err)
	}
	for _, name := range []string{StepSession, StepCreateCheckout, StepInit, StepConfirm, StepRetrieve, StepCreatePaymentMethod, StepPreConfirm} {
		if cfg.stepOptional(name) {
			t.Fatalf("%s 不该是可选步骤", name)
		}
	}
	for _, name := range []string{StepOAITaxes, StepStripeTaxRegion, StepStripeCustomer, StepOAISnapshot, StepApprove} {
		if !cfg.stepOptional(name) {
			t.Fatalf("%s 应为可选步骤", name)
		}
	}
	if !cfg.stepEnabled(StepConfirm) {
		t.Fatal("confirm 默认应启用")
	}
}

func TestProxyCooldownDefault(t *testing.T) {
	cfg := &Config{ProxyCooldown: -time.Second}
	if err := cfg.Normalize(); err != nil {
		t.Fatalf("normalize: %v", err)
	}
	if cfg.ProxyCooldown <= 0 {
		t.Fatalf("cooldown = %s", cfg.ProxyCooldown)
	}
}

func TestAcceptLanguageShape(t *testing.T) {
	cases := map[string]string{
		"":      "en-US,en;q=0.9",
		"nl-NL": "nl-NL,nl;q=0.9,en;q=0.7",
		"en-US": "en-US,en;q=0.9",
		"vi-VN": "vi-VN,vi;q=0.9,en;q=0.7",
	}
	for input, expected := range cases {
		if got := acceptLanguage(input); got != expected {
			t.Fatalf("acceptLanguage(%q) = %q，期望 %q", input, got, expected)
		}
	}
}
