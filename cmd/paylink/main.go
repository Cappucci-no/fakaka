// Command paylink 是 ChatGPT / Stripe 结账会话的提链工具。
//
// 用法示例：
//
//	paylink -session-token "$SECURE_COOKIE" -profile ideal -verbose
//	paylink -access-token "$TOKEN" -country IN -json paylink.json
//	paylink -cookie "__Secure-next-auth.session-token=..." -mode detect
//	paylink -dry-run -profile kakao_pay        # 只打印 12 步计划，不发请求
//	paylink cards add -number 4242... -expiry 12/28 -cvc 123 -holder "JOHN DOE"
//	paylink cards list                        # 卡库列表（只露 BIN 与后四位）
//	paylink -profile ph_card -card card_xxx -expect-amount 98214 -cookie "$COOKIE"   # 卡直付（PH/PHP）
//	paylink cards list -api-base https://shop.example.com -api-token "$TOKEN"       # 卡库走主站 API（库模式）
//	paylink serve -admin-token "$TOKEN"       # 卡库管理后台 http://127.0.0.1:8787/
//
// 设计边界：整条链路复用同一个 HTTP 会话与同一个代理出口，步骤严格串行；
// 金额一律取税务更新后的快照值；只做原价提链，不注入促销码、不篡改金额。
// 卡片（card 直付）只做本地管理：加密落盘、掩码展示、明文按需 Reveal 并留审计。
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/Fakaka/internal/paylink"
)

const (
	modeExtract  = "extract"
	modeDetect   = "detect"
	modeProfiles = "profiles"

	exitOK       = 0
	exitFlowFail = 1
	exitUsage    = 2
	exitAborted  = 130
)

type options struct {
	mode string

	accessToken  string
	sessionToken string
	cookie       string
	extraCookies string

	profile  string
	country  string
	currency string
	lang     string
	timezone string

	billingName       string
	billingEmail      string
	billingPostalCode string
	billingLine1      string
	billingCity       string
	billingCountry    string
	billingState      string

	cardID     string
	cardPath   string
	cardNumber string
	cardExpiry string
	cardCVC    string
	cardHolder string

	expectAmount int64
	apiBase      string
	apiToken     string

	backend cardBackend

	planName   string
	entryPoint string
	uiMode     string

	oaiBase    string
	stripeBase string
	referer    string
	userAgent  string

	proxy          string
	proxyPool      string
	proxyStatePath string
	proxyCooldown  time.Duration

	timeout      time.Duration
	pollTimeout  time.Duration
	pollInterval time.Duration
	retries      int

	stepsFile  string
	jsonPath   string
	prettyJSON bool
	dryRun     bool
	verbose    bool
	quiet      bool
	detectList string
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	// 子命令优先于 -mode 旗标体系：/cards 管卡库，/serve 起管理后台。
	if len(args) > 0 {
		switch args[0] {
		case "cards":
			return runCardsCommand(ctx, args[1:], stdout, stderr)
		case "serve":
			return runServeCommand(ctx, args[1:], stdout, stderr)
		}
	}

	opts, err := parseFlags(args, stderr)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		fmt.Fprintf(stderr, "参数错误: %v\n", err)
		return exitUsage
	}

	if opts.mode == modeProfiles {
		printProfiles(stdout)
		return exitOK
	}

	cfg, err := opts.toConfig(stderr)
	if err != nil {
		fmt.Fprintf(stderr, "配置错误: %v\n", err)
		return exitUsage
	}

	state := loadProxyState(cfg, stderr)
	defer func() {
		if err := state.Save(); err != nil {
			fmt.Fprintf(stderr, "保存代理状态失败: %v\n", err)
		}
	}()
	if err := selectProxy(cfg, state); err != nil {
		fmt.Fprintf(stderr, "代理池不可用: %v\n", err)
		return exitUsage
	}

	switch opts.mode {
	case modeDetect:
		return runDetect(ctx, cfg, opts, stdout, stderr, state)
	case modeExtract:
		return runExtract(ctx, cfg, opts, stdout, stderr, state)
	default:
		fmt.Fprintf(stderr, "未知模式 %q（可选 extract / detect / profiles）\n", opts.mode)
		return exitUsage
	}
}

func parseFlags(args []string, stderr io.Writer) (*options, error) {
	opts := &options{}
	fs := flag.NewFlagSet("paylink", flag.ContinueOnError)
	fs.SetOutput(stderr)

	fs.StringVar(&opts.mode, "mode", modeExtract, "运行模式：extract（提取跳转链接）/ detect（探测通道）/ profiles（列出档案）")

	fs.StringVar(&opts.accessToken, "access-token", "", "直接指定 accessToken（跳过 /api/auth/session）")
	fs.StringVar(&opts.accessToken, "token", "", "同 -access-token")
	fs.StringVar(&opts.sessionToken, "session-token", "", "__Secure-next-auth.session-token 的值")
	fs.StringVar(&opts.cookie, "cookie", "", "完整 Cookie 串（优先级最高，需含 cf_clearance）")
	fs.StringVar(&opts.extraCookies, "extra-cookie", "", "额外 Cookie，形如 k1=v1;k2=v2")

	fs.StringVar(&opts.profile, "profile", "", "支付档案：ideal/upi/pix/twint/kakao_pay/blik/momo/gcash")
	fs.StringVar(&opts.country, "country", "", "billing_details.country，留空由档案补齐")
	fs.StringVar(&opts.currency, "currency", "", "billing_details.currency，留空由档案补齐")
	fs.StringVar(&opts.lang, "lang", "", "Accept-Language 与 browser_locale，留空由档案补齐")
	fs.StringVar(&opts.timezone, "timezone", "", "browser_timezone，留空由档案补齐")

	fs.StringVar(&opts.billingName, "name", "", "账单姓名")
	fs.StringVar(&opts.billingEmail, "email", "", "账单邮箱")
	fs.StringVar(&opts.billingPostalCode, "postal-code", "", "账单邮编（税务区域计算会用）")
	fs.StringVar(&opts.billingLine1, "line1", "", "账单地址第一行")
	fs.StringVar(&opts.billingCity, "city", "", "账单城市")
	fs.StringVar(&opts.billingCountry, "billing-country", "", "账单地址国家（如 US，留空回落 -country）")
	fs.StringVar(&opts.billingState, "billing-state", "", "账单地址州/省（如 Oregon）")

	fs.StringVar(&opts.cardID, "card", "", "卡库 ID：从卡库取卡直付（自动填卡号、有效期、CVV、账单地址）")
	fs.StringVar(&opts.cardPath, "cards", paylink.DefaultCardStorePath(), "卡库文件路径（配合 -card）")
	fs.StringVar(&opts.cardNumber, "card-number", "", "直接指定卡号（不落卡库时用）")
	fs.StringVar(&opts.cardExpiry, "card-expiry", "", "卡有效期 MM/YY")
	fs.StringVar(&opts.cardCVC, "card-cvc", "", "卡 CVV")
	fs.StringVar(&opts.cardHolder, "card-holder", "", "持卡人姓名")
	fs.Int64Var(&opts.expectAmount, "expect-amount", 0, "金额断言（最小货币单位，如 PHP ₱982.14 = 98214）")
	fs.StringVar(&opts.apiBase, "api-base", os.Getenv("PAYLINK_API_BASE"), "主站地址：配置后卡库操作走 API，不再读写本地文件")
	fs.StringVar(&opts.apiToken, "api-token", os.Getenv("PAYLINK_API_TOKEN"), "后台访问令牌（JWT 或 admin API Token）")

	fs.StringVar(&opts.planName, "plan", "chatgptplusplan", "plan_name")
	fs.StringVar(&opts.entryPoint, "entry-point", "all_plans_pricing_modal", "entry_point")
	fs.StringVar(&opts.uiMode, "ui-mode", "custom", "checkout_ui_mode")

	fs.StringVar(&opts.oaiBase, "oai-base", "https://chatgpt.com", "OpenAI 侧 base URL")
	fs.StringVar(&opts.stripeBase, "stripe-base", "https://api.stripe.com", "Stripe 侧 base URL")
	fs.StringVar(&opts.referer, "referer", "", "Referer，留空用 oai-base")
	fs.StringVar(&opts.userAgent, "user-agent", "", "自定义 User-Agent")

	fs.StringVar(&opts.proxy, "proxy", "", "固定代理，如 http://127.0.0.1:7890")
	fs.StringVar(&opts.proxyPool, "proxy-pool", "", "代理池：逗号分隔或 @file（每行一条）")
	fs.StringVar(&opts.proxyStatePath, "proxy-state", "", "代理冷却状态文件（如 proxy_state.json）")
	fs.DurationVar(&opts.proxyCooldown, "proxy-cooldown", 10*time.Minute, "单次失败的冷却基数")

	fs.DurationVar(&opts.timeout, "timeout", paylink.DefaultTimeout, "单请求超时")
	fs.DurationVar(&opts.pollTimeout, "poll-timeout", paylink.DefaultPollTimeout, "轮询跳转链接上限")
	fs.DurationVar(&opts.pollInterval, "poll-interval", paylink.DefaultPollInterval, "轮询间隔")
	fs.IntVar(&opts.retries, "retries", paylink.DefaultRetries, "5xx / 429 重试次数")

	fs.StringVar(&opts.stepsFile, "steps", "", "步骤覆盖表 JSON（按抓包校正端点与字段）")
	fs.StringVar(&opts.jsonPath, "json", "", "结果写入 JSON 文件，- 表示打到 stdout")
	fs.BoolVar(&opts.prettyJSON, "pretty", false, "JSON 缩进输出")
	fs.BoolVar(&opts.dryRun, "dry-run", false, "只打印 12 步计划，不发请求")
	fs.BoolVar(&opts.verbose, "verbose", false, "输出请求/响应调试日志（已脱敏）")
	fs.BoolVar(&opts.quiet, "quiet", false, "不输出步骤进度")
	fs.StringVar(&opts.detectList, "detect-list", "", "detect 模式的目标档案，逗号分隔，留空为全部")

	if err := fs.Parse(args); err != nil {
		return nil, err
	}
	if opts.sessionToken == "" {
		opts.sessionToken = os.Getenv("CHATGPT_SESSION_TOKEN")
	}
	if opts.accessToken == "" {
		opts.accessToken = os.Getenv("CHATGPT_ACCESS_TOKEN")
	}
	if opts.cookie == "" {
		opts.cookie = os.Getenv("CHATGPT_COOKIE")
	}
	if opts.proxy == "" {
		opts.proxy = os.Getenv("CHATGPT_PROXY")
	}
	return opts, nil
}

func (o *options) toConfig(stderr io.Writer) (*paylink.Config, error) {
	steps := map[string]paylink.StepOverride{}
	if o.stepsFile != "" {
		loaded, err := paylink.LoadStepsFile(o.stepsFile)
		if err != nil {
			return nil, err
		}
		steps = loaded
	}
	extraCookies := map[string]string{}
	if o.extraCookies != "" {
		for _, pair := range strings.Split(o.extraCookies, ";") {
			pair = strings.TrimSpace(pair)
			if pair == "" {
				continue
			}
			index := strings.Index(pair, "=")
			if index <= 0 {
				return nil, fmt.Errorf("extra-cookie 片段 %q 不是 k=v", pair)
			}
			extraCookies[strings.TrimSpace(pair[:index])] = strings.TrimSpace(pair[index+1:])
		}
	}
	pool, err := splitProxyPool(o.proxyPool)
	if err != nil {
		return nil, err
	}
	cfg := &paylink.Config{
		AccessToken:       o.accessToken,
		SessionToken:      o.sessionToken,
		CookieHeader:      o.cookie,
		ExtraCookies:      extraCookies,
		Profile:           o.resolveProfile(),
		Country:           o.country,
		Currency:          o.currency,
		Lang:              o.lang,
		Timezone:          o.timezone,
		BillingName:       o.billingName,
		BillingEmail:      o.billingEmail,
		BillingPostalCode: o.billingPostalCode,
		BillingLine1:      o.billingLine1,
		BillingCity:       o.billingCity,
		BillingCountry:    o.billingCountry,
		BillingState:      o.billingState,
		ExpectedAmount:    o.expectAmount,
		PlanName:          o.planName,
		EntryPoint:        o.entryPoint,
		CheckoutUIMode:    o.uiMode,
		OAIBaseURL:        o.oaiBase,
		StripeBaseURL:     o.stripeBase,
		Referer:           o.referer,
		UserAgent:         o.userAgent,
		Proxy:             o.proxy,
		ProxyPool:         pool,
		ProxyStatePath:    o.proxyStatePath,
		ProxyCooldown:     o.proxyCooldown,
		Timeout:           o.timeout,
		PollTimeout:       o.pollTimeout,
		PollInterval:      o.pollInterval,
		Retries:           o.retries,
		DryRun:            o.dryRun,
		Verbose:           o.verbose,
		Steps:             steps,
	}
	if err := o.applyCard(cfg, stderr); err != nil {
		return nil, err
	}
	if o.verbose {
		cfg.Logf = func(format string, args ...any) {
			fmt.Fprintf(stderr, "[paylink] "+format+"\n", args...)
		}
	}
	return cfg, nil
}

func splitProxyPool(raw string) ([]string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	if strings.HasPrefix(raw, "@") {
		path := strings.TrimPrefix(raw, "@")
		content, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("读取代理池文件 %s: %w", path, err)
		}
		var out []string
		for _, line := range strings.Split(string(content), "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			out = append(out, line)
		}
		return out, nil
	}
	var out []string
	for _, item := range strings.FieldsFunc(raw, func(char rune) bool { return char == ',' || char == '\n' }) {
		item = strings.TrimSpace(item)
		if item != "" {
			out = append(out, item)
		}
	}
	return out, nil
}

func loadProxyState(cfg *paylink.Config, stderr io.Writer) *paylink.ProxyState {
	state, err := paylink.LoadProxyState(cfg.ProxyStatePath, cfg.ProxyCooldown)
	if err != nil {
		// 状态文件只是优化项，读失败不该阻断任务。
		fmt.Fprintf(stderr, "读取代理状态失败（继续直连/固定代理）: %v\n", err)
		state, _ = paylink.LoadProxyState("", cfg.ProxyCooldown)
	}
	return state
}

func selectProxy(cfg *paylink.Config, state *paylink.ProxyState) error {
	candidates := make([]string, 0, len(cfg.ProxyPool)+1)
	if cfg.Proxy != "" {
		candidates = append(candidates, cfg.Proxy)
	}
	candidates = append(candidates, cfg.ProxyPool...)
	if len(candidates) == 0 {
		return nil
	}
	chosen, err := state.Pick(candidates)
	if err != nil {
		return err
	}
	cfg.Proxy = chosen
	return nil
}

func runExtract(ctx context.Context, cfg *paylink.Config, opts *options, stdout, stderr io.Writer, state *paylink.ProxyState) int {
	progress := stderr
	if opts.quiet {
		progress = nil
	}
	extractor, err := paylink.NewExtractor(cfg, progress)
	if err != nil {
		fmt.Fprintf(stderr, "初始化失败: %v\n", err)
		return exitUsage
	}
	defer extractor.Close()
	profile := extractor.Profile()
	fmt.Fprintf(stderr, "档案 %s · %s/%s · pm=%s · 出口=%s\n",
		profile.Name, cfg.Country, cfg.Currency, profile.StripePMType, proxyLabel(cfg.Proxy))

	result, runErr := extractor.Run(ctx)
	state.Report(cfg.Proxy, runErr == nil && result.OK)

	if opts.cardID != "" && !cfg.DryRun {
		recordCardOutcome(opts, result, stderr)
	}

	report := extractReport{
		Mode:        modeExtract,
		GeneratedAt: time.Now(),
		Result:      result,
	}
	if writeErr := writeJSON(stdout, opts, report); writeErr != nil {
		fmt.Fprintf(stderr, "写出 JSON 失败: %v\n", writeErr)
	}
	if result.Error != "" {
		fmt.Fprintf(stderr, "失败: %s\n", result.Error)
	}
	summaryOut := stdout
	if opts.jsonPath == "-" {
		summaryOut = stderr
	}
	fmt.Fprint(summaryOut, result.Summary())

	switch {
	case runErr == nil && result.Paylink != "":
		return exitOK
	case runErr == nil && result.OK:
		// 卡直付跑通没有跳转链接，靠 OK / status 判定。
		return exitOK
	case runErr == nil && cfg.DryRun:
		return exitOK
	case errors.Is(ctx.Err(), context.Canceled):
		return exitAborted
	default:
		return exitFlowFail
	}
}

type extractReport struct {
	Mode        string          `json:"mode"`
	GeneratedAt time.Time       `json:"generated_at"`
	Result      *paylink.Result `json:"result"`
}

type detectReport struct {
	Mode        string                 `json:"mode"`
	GeneratedAt time.Time              `json:"generated_at"`
	Results     []paylink.DetectResult `json:"results"`
}

func runDetect(ctx context.Context, cfg *paylink.Config, opts *options, stdout, stderr io.Writer, state *paylink.ProxyState) int {
	keys := splitList(opts.detectList)
	progress := stderr
	if opts.quiet {
		progress = nil
	}
	fmt.Fprintf(stderr, "探测 %d 个档案 · 出口=%s\n", len(keys), proxyLabel(cfg.Proxy))
	results, err := paylink.Detect(ctx, cfg, keys, progress)
	state.Report(cfg.Proxy, err == nil)

	report := detectReport{
		Mode:        modeDetect,
		GeneratedAt: time.Now(),
		Results:     results,
	}
	if writeErr := writeJSON(stdout, opts, report); writeErr != nil {
		fmt.Fprintf(stderr, "写出 JSON 失败: %v\n", writeErr)
	}
	available := 0
	for _, result := range results {
		if result.Available {
			available++
		}
	}
	fmt.Fprintf(stdout, "可用通道 %d/%d\n", available, len(results))
	if err != nil {
		fmt.Fprintf(stderr, "探测失败: %v\n", err)
		return exitFlowFail
	}
	return exitOK
}

func writeJSON(stdout io.Writer, opts *options, payload any) error {
	if opts.jsonPath == "" {
		return nil
	}
	var raw []byte
	var err error
	if opts.prettyJSON {
		raw, err = json.MarshalIndent(payload, "", "  ")
	} else {
		raw, err = json.Marshal(payload)
	}
	if err != nil {
		return err
	}
	if opts.jsonPath == "-" {
		_, err = fmt.Fprintln(stdout, string(raw))
		return err
	}
	if dir := filepath.Dir(opts.jsonPath); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	return os.WriteFile(opts.jsonPath, append(raw, '\n'), 0o600)
}

func printProfiles(stdout io.Writer) {
	fmt.Fprintln(stdout, "profile    country/currency  pm type    确认方式     跳转形态             月费参考")
	for _, profile := range paylink.AllProfiles() {
		fmt.Fprintln(stdout, " "+profile.Describe())
	}
}

func splitList(raw string) []string {
	var out []string
	for _, item := range strings.Split(raw, ",") {
		item = strings.TrimSpace(item)
		if item != "" {
			out = append(out, item)
		}
	}
	return out
}

func proxyLabel(proxy string) string {
	if proxy == "" {
		return "direct"
	}
	return proxy
}
