package paylink

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

var (
	// ErrNoCredentials 表示既没有 accessToken 也没有 Cookie。
	ErrNoCredentials = errors.New("paylink: 缺少登录态，需要 -cookie / -session-token 或 -access-token")
	// ErrSessionExpired 表示 /api/auth/session 没吐出 accessToken，Cookie 通常已失效。
	ErrSessionExpired = errors.New("paylink: 登录态已失效，/api/auth/session 未返回 accessToken（重新登录后换 Cookie，注意 cf_clearance）")
	// ErrChannelClosed 表示该结账会话没有开放目标支付方式。
	ErrChannelClosed = errors.New("paylink: 当前结账会话未开放目标支付方式")
	// ErrNoRedirect 表示链路跑完但没拿到 redirect_to_url。
	ErrNoRedirect = errors.New("paylink: 链路结束仍未拿到 redirect_to_url")
	// ErrSessionFailed 表示支付会话进入失败态。
	ErrSessionFailed = errors.New("paylink: 支付会话失败")
	// ErrCardRequired 表示卡直付缺少卡号 / 有效期 / CVV / 持卡人。
	ErrCardRequired = errors.New("paylink: 卡直付缺少支付要素")
	// ErrPriceMismatch 表示税务快照金额或币种与断言不一致，必须弃单重建。
	ErrPriceMismatch = errors.New("paylink: 金额断言失败，已放弃该结账会话")
	// ErrAuthRequired 表示发卡行要求 3DS 验证，链路需要 OTP 才能继续。
	ErrAuthRequired = errors.New("paylink: 发卡行要求 3DS 验证")
)

// flowState 是 12 步之间接力的内部状态。Stripe 每步都会滚动更新 eid / mrid，
// 下一步必须拿上一步刚吐出来的值，不能并发，也不能复用旧值。
type flowState struct {
	AccessToken                 string
	SessionID                   string
	PublishableKey              string
	PaymentMethodTypes          []string
	CustomerSessionClientSecret string
	MerchantReferenceID         string
	EID                         string
	PaymentMethodID             string
	ExpectedAmount              int64
	Currency                    string
	Status                      string
	FailureCode                 string
	Paylink                     string
	TaxPayload                  map[string]any
	CustomerPayload             map[string]any
	Snapshot                    map[string]any
	Confirmed                   bool
	Approved                    bool
}

// Extractor 串行执行整条提链链路。
type Extractor struct {
	cfg     *Config
	client  *Client
	rec     *Recorder
	profile Profile
	state   *flowState
}

// NewExtractor 校验配置、解析支付档案并落地 HTTP 客户端。
func NewExtractor(cfg *Config, out io.Writer) (*Extractor, error) {
	if cfg == nil {
		return nil, errors.New("paylink: 配置为空")
	}
	if err := cfg.Normalize(); err != nil {
		return nil, err
	}
	profile, err := cfg.resolve()
	if err != nil {
		return nil, err
	}
	if profile.StripePMType == "card" {
		if err := cfg.prepareCard(); err != nil {
			return nil, err
		}
	}
	client, err := NewClient(cfg)
	if err != nil {
		return nil, err
	}
	return &Extractor{
		cfg:     cfg,
		client:  client,
		rec:     NewRecorder(out, cfg.Verbose),
		profile: profile,
		state: &flowState{
			EID:      newElementID(),
			Currency: cfg.Currency,
		},
	}, nil
}

// Extract 是一次性便捷入口：构建 Extractor、跑完整链路、关连接。
func Extract(ctx context.Context, cfg *Config, out io.Writer) (*Result, error) {
	extractor, err := NewExtractor(cfg, out)
	if err != nil {
		return nil, err
	}
	defer extractor.Close()
	return extractor.Run(ctx)
}

// Profile 返回本次生效的支付档案。
func (e *Extractor) Profile() Profile { return e.profile }

// Close 释放连接。
func (e *Extractor) Close() { e.client.Close() }

// Run 按 1→12 的顺序跑完整条链路。任何非可选步骤失败都会中断并带出已经记录的
// 步骤明细，方便对照是哪一步被风控拦下。
func (e *Extractor) Run(ctx context.Context) (*Result, error) {
	started := time.Now()
	result := &Result{
		Profile:           e.profile.Name,
		Country:           e.cfg.Country,
		Currency:          e.cfg.Currency,
		PaymentMethodType: e.profile.StripePMType,
		StartedAt:         started,
	}
	if e.cfg.DryRun {
		result.Steps = e.plan()
		for _, record := range result.Steps {
			e.rec.planf(record)
		}
		result.FinishedAt = time.Now()
		result.DurationMS = result.FinishedAt.Sub(started).Milliseconds()
		return result, nil
	}

	runErr := e.runSteps(ctx)

	result.CheckoutSessionID = e.state.SessionID
	result.PublishableKey = e.state.PublishableKey
	result.PaymentMethodID = e.state.PaymentMethodID
	result.ExpectedAmount = e.state.ExpectedAmount
	result.AmountDisplay = FormatAmount(e.state.ExpectedAmount, e.state.Currency)
	result.PaymentMethodTypes = e.state.PaymentMethodTypes
	result.Status = e.state.Status
	result.Paylink = e.state.Paylink
	result.FailureCode = e.state.FailureCode
	result.CardRef = e.cfg.CardRef
	result.CardLast4 = e.cfg.CardLast4
	result.Steps = e.rec.Records()
	if e.state.Currency != "" {
		result.Currency = e.state.Currency
	}
	if runErr != nil {
		if result.FailureCode == "" {
			result.FailureCode = failureCodeForError(runErr)
		}
		result.Error = Redact(runErr.Error())
	}
	if runErr == nil && result.FailureCode == "" {
		result.FailureCode = FailureSucceeded
	}
	if e.profile.StripePMType == "card" {
		// 卡直付没有 redirect_to_url：扣款提交成功即算跑通。
		result.OK = runErr == nil && cardSettled(e.state.Status)
	} else {
		result.OK = runErr == nil && e.state.Paylink != ""
	}
	result.FinishedAt = time.Now()
	result.DurationMS = result.FinishedAt.Sub(started).Milliseconds()
	return result, runErr
}

func (e *Extractor) runSteps(ctx context.Context) error {
	steps := []struct {
		name string
		fn   func(context.Context) error
	}{
		{StepSession, e.stepSession},
		{StepCreateCheckout, e.stepCreateCheckout},
		{StepInit, e.stepInit},
		{StepOAITaxes, e.stepOAITaxes},
		{StepStripeTaxRegion, e.stepStripeTaxRegion},
		{StepStripeCustomer, e.stepStripeCustomer},
		{StepOAISnapshot, e.stepOAISnapshot},
		{StepPreConfirm, e.stepPreConfirm},
		{StepCreatePaymentMethod, e.stepCreatePaymentMethod},
		{StepConfirm, e.stepConfirm},
		{StepApprove, e.stepApprove},
		{StepRetrieve, e.stepPoll},
	}
	for _, step := range steps {
		if !e.cfg.stepEnabled(step.name) {
			contextStep := e.openStep(step.name)
			contextStep.skip("步骤被配置禁用")
			continue
		}
		err := step.fn(ctx)
		if err != nil {
			return err
		}
	}
	if e.profile.StripePMType == "card" {
		if cardSettled(e.state.Status) {
			return nil
		}
		return ErrNoRedirect
	}
	if e.state.Paylink == "" {
		return ErrNoRedirect
	}
	return nil
}

// plan 输出干跑计划，不发任何请求。
func (e *Extractor) plan() []StepRecord {
	names := []string{
		StepSession, StepCreateCheckout, StepInit, StepOAITaxes, StepStripeTaxRegion,
		StepStripeCustomer, StepOAISnapshot, StepPreConfirm, StepCreatePaymentMethod,
		StepConfirm, StepApprove, StepRetrieve,
	}
	records := make([]StepRecord, 0, len(names))
	for _, name := range names {
		step := e.cfg.Steps[name]
		record := StepRecord{Name: name, Method: step.Method, Path: e.endpoint(name)}
		if step.Enabled != nil && !*step.Enabled {
			record.Skipped = true
			record.SkipReason = "步骤被配置禁用"
		}
		if name == StepPreConfirm && !e.profile.PreConfirm {
			record.Skipped = true
			record.SkipReason = "该通道无需 pre_confirm"
		}
		records = append(records, record)
	}
	return records
}

// endpoint 拼出某一步的完整 URL，支持 {session_id} / {payment_method_id} 占位，
// 也支持在覆盖表里直接写绝对地址（换域名或走自建镜像时用）。
func (e *Extractor) endpoint(step string) string {
	pattern := e.cfg.Steps[step].Path
	replacements := make([]string, 0, 4)
	if e.state.SessionID != "" {
		replacements = append(replacements, "{session_id}", e.state.SessionID)
	}
	if e.state.PaymentMethodID != "" {
		replacements = append(replacements, "{payment_method_id}", e.state.PaymentMethodID)
	}
	if len(replacements) > 0 {
		pattern = strings.NewReplacer(replacements...).Replace(pattern)
	}
	if strings.HasPrefix(pattern, "http://") || strings.HasPrefix(pattern, "https://") {
		return e.withKey(step, pattern)
	}
	base := e.cfg.OAIBaseURL
	if stripeStep[step] {
		base = e.cfg.StripeBaseURL
	}
	return e.withKey(step, base+pattern)
}

// withKey 给 Stripe 端点补 publishable key 查询参数：结账页正是用公钥免鉴权调用
// payment_pages 系列接口的。
func (e *Extractor) withKey(step, rawURL string) string {
	if !stripeStep[step] || e.state.PublishableKey == "" {
		return rawURL
	}
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return rawURL
	}
	query := parsed.Query()
	if query.Get("key") != "" {
		return rawURL
	}
	query.Set("key", e.state.PublishableKey)
	parsed.RawQuery = query.Encode()
	return parsed.String()
}

func (e *Extractor) headers(step string) map[string]string {
	merged := map[string]string{}
	for name, value := range e.cfg.stepHeaders(step) {
		merged[name] = value
	}
	return merged
}

func (e *Extractor) postJSON(ctx context.Context, step, rawURL string, payload any, extra map[string]string) (*Response, error) {
	headers := e.headers(step)
	for name, value := range extra {
		headers[name] = value
	}
	spec := RequestSpec{Step: step, Method: http.MethodPost, URL: rawURL, Headers: headers, JSON: payload}
	response, err := e.client.Do(ctx, spec)
	return MustOK(step, spec, response, err)
}

func (e *Extractor) postForm(ctx context.Context, step, rawURL string, form url.Values) (*Response, error) {
	spec := RequestSpec{Step: step, Method: http.MethodPost, URL: rawURL, Headers: e.headers(step), Form: form}
	response, err := e.client.Do(ctx, spec)
	return MustOK(step, spec, response, err)
}

func (e *Extractor) get(ctx context.Context, step, rawURL string) (*Response, error) {
	spec := RequestSpec{Step: step, Method: http.MethodGet, URL: rawURL, Headers: e.headers(step)}
	response, err := e.client.Do(ctx, spec)
	return MustOK(step, spec, response, err)
}

func (e *Extractor) bearer() map[string]string {
	return map[string]string{"Authorization": "Bearer " + e.state.AccessToken}
}

// isNotFoundOrMethod 用于识别可选的 OpenAI 快照类端点是否已经改路径。
func isNotFoundOrMethod(err error) bool {
	var httpErr *HTTPError
	if errors.As(err, &httpErr) {
		return httpErr.Status == http.StatusNotFound || httpErr.Status == http.StatusMethodNotAllowed
	}
	return false
}

func (e *Extractor) stepSession(ctx context.Context) error {
	step := e.openStep(StepSession)
	if e.cfg.AccessToken != "" {
		e.state.AccessToken = e.cfg.AccessToken
		step.skip("使用外部传入的 accessToken")
		return nil
	}
	if e.cfg.CookieHeader == "" {
		step.fail(ErrNoCredentials)
		return ErrNoCredentials
	}
	response, err := e.get(ctx, StepSession, e.endpoint(StepSession))
	if err != nil {
		step.fail(err)
		return err
	}
	token := digString(response.JSON,
		[]string{"accessToken"},
		[]string{"access_token"},
		[]string{"session", "accessToken"},
	)
	if token == "" {
		step.note("响应 %d 未包含 accessToken", response.StatusCode)
		step.fail(ErrSessionExpired)
		return ErrSessionExpired
	}
	e.state.AccessToken = token
	email := digString(response.JSON, []string{"user", "email"})
	expires := digString(response.JSON, []string{"expires"})
	step.note("账号 %s，token 长度 %d，到期 %s", maskEmail(email), len(token), expires)
	step.done(response.StatusCode)
	return nil
}

func (e *Extractor) stepCreateCheckout(ctx context.Context) error {
	step := e.openStep(StepCreateCheckout)
	payload := map[string]any{
		"entry_point": e.cfg.EntryPoint,
		"plan_name":   e.cfg.PlanName,
		"billing_details": map[string]any{
			"country":  e.cfg.Country,
			"currency": e.cfg.Currency,
		},
		"checkout_ui_mode": e.cfg.CheckoutUIMode,
	}
	mergeExtraJSON(payload, e.cfg.Steps[StepCreateCheckout].ExtraJSON)

	response, err := e.postJSON(ctx, StepCreateCheckout, e.endpoint(StepCreateCheckout), payload, e.bearer())
	if err != nil {
		step.fail(err)
		return err
	}

	sessionID := SessionID(response.JSON)
	if sessionID == "" {
		err := fmt.Errorf("paylink: 建单响应缺少 checkout_session_id: %s", Snippet(response.Body, 300))
		step.fail(err)
		return err
	}
	e.state.SessionID = sessionID
	e.state.PublishableKey = PublishableKey(response.JSON)
	e.state.PaymentMethodTypes = PaymentMethodTypes(response.JSON)
	if data := digMap(response.JSON, []string{"checkout_session"}); data != nil {
		if secret := CustomerSessionSecret(data); secret != "" {
			e.state.CustomerSessionClientSecret = secret
		}
	}
	if secret := CustomerSessionSecret(response.JSON); secret != "" {
		e.state.CustomerSessionClientSecret = secret
	}
	step.note("session %s，pk %s，pm 列表 %v", e.state.SessionID, shortKey(e.state.PublishableKey), e.state.PaymentMethodTypes)
	step.done(response.StatusCode)
	return nil
}

func (e *Extractor) stepInit(ctx context.Context) error {
	step := e.openStep(StepInit)
	form := url.Values{}
	form.Set("key", e.state.PublishableKey)
	form.Set("eid", e.state.EID)
	form.Set("guid", newGUID())
	form.Set("redirect_type", "url")
	form.Set("browser_locale[lang]", primaryLang(e.cfg.Lang))
	form.Set("browser_locale[country]", e.cfg.Country)
	form.Set("browser_timezone", e.cfg.Timezone)
	mergeExtraForm(form, e.cfg.Steps[StepInit].ExtraForm)

	response, err := e.postForm(ctx, StepInit, e.endpoint(StepInit), form)
	if err != nil {
		step.fail(err)
		return err
	}

	if secret := CustomerSessionSecret(response.JSON); secret != "" {
		e.state.CustomerSessionClientSecret = secret
	}
	if reference := MerchantReferenceID(response.JSON); reference != "" {
		e.state.MerchantReferenceID = reference
	}
	if eid := ElementID(response.JSON); eid != "" {
		e.state.EID = eid
	}
	if types := PaymentMethodTypes(response.JSON); len(types) > 0 {
		e.state.PaymentMethodTypes = types
	}
	if currency := Currency(response.JSON); currency != "" {
		e.state.Currency = strings.ToUpper(currency)
	}
	amount, ok := AmountTotal(response.Body)
	if !ok || amount <= 0 {
		err := fmt.Errorf("paylink: init 未返回可用金额: %s", Snippet(response.Body, 300))
		step.fail(err)
		return err
	}
	e.state.ExpectedAmount = amount
	if !containsString(e.state.PaymentMethodTypes, e.profile.StripePMType) {
		err := fmt.Errorf("%w：期望 %s，会话可用 %v", ErrChannelClosed, e.profile.StripePMType, e.state.PaymentMethodTypes)
		step.note("%s", err.Error())
		step.fail(err)
		return err
	}
	step.note("mrid %s，cuss %s，金额 %d（%s）", shortKey(e.state.MerchantReferenceID),
		shortKey(e.state.CustomerSessionClientSecret), amount, FormatAmount(amount, e.state.Currency))
	step.done(response.StatusCode)
	return nil
}

// stepOAITaxes 更新 OpenAI 侧税务地址。该步会改动应付总额，所以第 9 步的
// expected_amount 必须用税务后的值，不能沿用 init 的裸价。
func (e *Extractor) stepOAITaxes(ctx context.Context) error {
	step := e.openStep(StepOAITaxes)
	taxPayload := map[string]any{
		"checkout_session_id": e.state.SessionID,
		"billing_details": map[string]any{
			"country":     e.cfg.Country,
			"currency":    e.cfg.Currency,
			"name":        e.cfg.BillingName,
			"email":       e.cfg.BillingEmail,
			"postal_code": e.cfg.BillingPostalCode,
			"address": map[string]any{
				"country":     e.cfg.addressCountry(),
				"state":       e.cfg.BillingState,
				"postal_code": e.cfg.BillingPostalCode,
				"line1":       e.cfg.BillingLine1,
				"city":        e.cfg.BillingCity,
			},
		},
	}
	mergeExtraJSON(taxPayload, e.cfg.Steps[StepOAITaxes].ExtraJSON)
	e.state.TaxPayload = taxPayload

	response, err := e.postJSON(ctx, StepOAITaxes, e.endpoint(StepOAITaxes), taxPayload, e.bearer())
	if err != nil {
		if e.cfg.stepOptional(StepOAITaxes) && isNotFoundOrMethod(err) {
			step.note("端点未命中，按抓包校正 path 后重试")
			step.done(http.StatusNotFound)
			return nil
		}
		step.fail(err)
		return err
	}
	if amount, ok := AmountTotal(response.Body); ok && amount > 0 {
		e.state.ExpectedAmount = amount
	}
	step.note("税务后金额 %d（%s）", e.state.ExpectedAmount, FormatAmount(e.state.ExpectedAmount, e.state.Currency))
	step.done(response.StatusCode)
	return nil
}

func (e *Extractor) stepStripeTaxRegion(ctx context.Context) error {
	step := e.openStep(StepStripeTaxRegion)
	form := url.Values{}
	form.Set("key", e.state.PublishableKey)
	form.Set("eid", e.state.EID)
	form.Set("guid", newGUID())
	setIfNotEmpty(form, "customer_session_client_secret", e.state.CustomerSessionClientSecret)
	setIfNotEmpty(form, "tax_region[country]", e.cfg.Country)
	setIfNotEmpty(form, "tax_region[postal_code]", e.cfg.BillingPostalCode)
	setIfNotEmpty(form, "tax_region[line1]", e.cfg.BillingLine1)
	setIfNotEmpty(form, "tax_region[city]", e.cfg.BillingCity)
	mergeExtraForm(form, e.cfg.Steps[StepStripeTaxRegion].ExtraForm)

	response, err := e.postForm(ctx, StepStripeTaxRegion, e.endpoint(StepStripeTaxRegion), form)
	if err != nil {
		if e.cfg.stepOptional(StepStripeTaxRegion) && isNotFoundOrMethod(err) {
			step.note("端点未命中，跳过")
			step.done(http.StatusNotFound)
			return nil
		}
		step.fail(err)
		return err
	}
	step.done(response.StatusCode)
	return nil
}

func (e *Extractor) stepStripeCustomer(ctx context.Context) error {
	step := e.openStep(StepStripeCustomer)
	customerPayload := map[string]any{
		"name":  e.cfg.BillingName,
		"email": e.cfg.BillingEmail,
		"address": map[string]any{
			"country":     e.cfg.addressCountry(),
			"state":       e.cfg.BillingState,
			"postal_code": e.cfg.BillingPostalCode,
			"line1":       e.cfg.BillingLine1,
			"city":        e.cfg.BillingCity,
		},
	}
	e.state.CustomerPayload = customerPayload

	form := url.Values{}
	form.Set("key", e.state.PublishableKey)
	form.Set("eid", e.state.EID)
	form.Set("guid", newGUID())
	setIfNotEmpty(form, "customer_session_client_secret", e.state.CustomerSessionClientSecret)
	setIfNotEmpty(form, "customer[name]", e.cfg.BillingName)
	setIfNotEmpty(form, "customer[email]", e.cfg.BillingEmail)
	setIfNotEmpty(form, "customer[address][country]", e.cfg.addressCountry())
	setIfNotEmpty(form, "customer[address][state]", e.cfg.BillingState)
	setIfNotEmpty(form, "customer[address][postal_code]", e.cfg.BillingPostalCode)
	setIfNotEmpty(form, "customer[address][line1]", e.cfg.BillingLine1)
	setIfNotEmpty(form, "customer[address][city]", e.cfg.BillingCity)
	mergeExtraForm(form, e.cfg.Steps[StepStripeCustomer].ExtraForm)

	response, err := e.postForm(ctx, StepStripeCustomer, e.endpoint(StepStripeCustomer), form)
	if err != nil {
		if e.cfg.stepOptional(StepStripeCustomer) && isNotFoundOrMethod(err) {
			step.note("端点未命中，跳过")
			step.done(http.StatusNotFound)
			return nil
		}
		step.fail(err)
		return err
	}
	step.done(response.StatusCode)
	return nil
}

// stepOAISnapshot 保存 OpenAI 侧结账快照，并在快照里读回最终金额。
// 这一步是「amount_total 走快照」的落地位置：如果快照给了新价，以它为准。
func (e *Extractor) stepOAISnapshot(ctx context.Context) error {
	step := e.openStep(StepOAISnapshot)
	payload := map[string]any{
		"checkout_session_id":   e.state.SessionID,
		"payment_method_types":  e.state.PaymentMethodTypes,
		"amount_total":          e.state.ExpectedAmount,
		"currency":              e.state.Currency,
		"billing_details":       digMap(e.state.TaxPayload, []string{"billing_details"}),
		"customer":              e.state.CustomerPayload,
		"merchant_reference_id": e.state.MerchantReferenceID,
	}
	mergeExtraJSON(payload, e.cfg.Steps[StepOAISnapshot].ExtraJSON)

	response, err := e.postJSON(ctx, StepOAISnapshot, e.endpoint(StepOAISnapshot), payload, e.bearer())
	if err != nil {
		if e.cfg.stepOptional(StepOAISnapshot) && isNotFoundOrMethod(err) {
			step.note("端点未命中，回退到 init 金额")
			step.done(http.StatusNotFound)
			return nil
		}
		step.fail(err)
		return err
	}
	e.state.Snapshot = response.JSON
	if amount, ok := AmountTotal(response.Body); ok && amount > 0 {
		e.state.ExpectedAmount = amount
	}
	step.note("快照金额 %d（%s）", e.state.ExpectedAmount, FormatAmount(e.state.ExpectedAmount, e.state.Currency))
	if err := e.checkAmount(step); err != nil {
		return err
	}
	step.done(response.StatusCode)
	return nil
}

// stepPreConfirm 是 0x00 提到的冷门分支：kakao_pay 与 momo 少这一步，confirm 会
// 一直停在 incomplete，参数看着全对就是拿不到跳转地址。
func (e *Extractor) stepPreConfirm(ctx context.Context) error {
	step := e.openStep(StepPreConfirm)
	if !e.profile.PreConfirm {
		step.skip("该通道无需 pre_confirm")
		return nil
	}
	form := url.Values{}
	form.Set("key", e.state.PublishableKey)
	form.Set("eid", e.state.EID)
	form.Set("guid", newGUID())
	form.Set("expected_payment_method_type", e.profile.StripePMType)
	setIfNotEmpty(form, "customer_session_client_secret", e.state.CustomerSessionClientSecret)
	mergeExtraForm(form, e.cfg.Steps[StepPreConfirm].ExtraForm)

	response, err := e.postForm(ctx, StepPreConfirm, e.endpoint(StepPreConfirm), form)
	if err != nil {
		step.fail(err)
		return err
	}
	e.state.Status = Status(response.JSON)
	step.note("%s 握手完成，status=%s", e.profile.StripePMType, e.state.Status)
	step.done(response.StatusCode)
	return nil
}

func (e *Extractor) stepCreatePaymentMethod(ctx context.Context) error {
	step := e.openStep(StepCreatePaymentMethod)
	form := url.Values{}
	form.Set("key", e.state.PublishableKey)
	form.Set("type", e.profile.StripePMType)
	form.Set("guid", newGUID())
	form.Set("eid", e.state.EID)
	setIfNotEmpty(form, "customer_session_client_secret", e.state.CustomerSessionClientSecret)
	if e.profile.StripePMType == "card" {
		// 卡直付：卡号 / 有效期 / CVV 直接进 payment_method；账单地址用卡上登记的
		// 地址（通常是 US-OR 免税地址），与结账区域 Country（PH 价格）互不影响。
		form.Set("card[number]", e.cfg.CardNumber)
		form.Set("card[exp_month]", fmt.Sprintf("%02d", e.cfg.CardExpMonth))
		form.Set("card[exp_year]", strconv.Itoa(e.cfg.CardExpYear))
		form.Set("card[cvc]", e.cfg.CardCVC)
	}
	setIfNotEmpty(form, "billing_details[name]", e.cfg.BillingName)
	setIfNotEmpty(form, "billing_details[address][country]", e.cfg.addressCountry())
	setIfNotEmpty(form, "billing_details[address][state]", e.cfg.BillingState)
	setIfNotEmpty(form, "billing_details[address][postal_code]", e.cfg.BillingPostalCode)
	setIfNotEmpty(form, "billing_details[address][line1]", e.cfg.BillingLine1)
	setIfNotEmpty(form, "billing_details[address][city]", e.cfg.BillingCity)
	mergeExtraForm(form, e.cfg.Steps[StepCreatePaymentMethod].ExtraForm)

	response, err := e.postForm(ctx, StepCreatePaymentMethod, e.endpoint(StepCreatePaymentMethod), form)
	if err != nil {
		e.noteFailure(err)
		step.fail(err)
		return err
	}
	paymentMethodID := digString(response.JSON, []string{"id"})
	if paymentMethodID == "" {
		err := fmt.Errorf("paylink: 创建 PaymentMethod 未返回 id: %s", Snippet(response.Body, 300))
		step.fail(err)
		return err
	}
	e.state.PaymentMethodID = paymentMethodID
	if e.profile.StripePMType == "card" {
		step.note("pm %s（卡后四位 %s）", paymentMethodID, e.cfg.CardLast4)
	} else {
		step.note("pm %s", paymentMethodID)
	}
	step.done(response.StatusCode)
	return nil
}

func (e *Extractor) stepConfirm(ctx context.Context) error {
	step := e.openStep(StepConfirm)
	if err := e.checkAmount(step); err != nil {
		return err
	}
	form := url.Values{}
	form.Set("key", e.state.PublishableKey)
	form.Set("eid", e.state.EID)
	form.Set("guid", newGUID())
	form.Set("payment_method", e.state.PaymentMethodID)
	form.Set("expected_amount", fmt.Sprintf("%d", e.state.ExpectedAmount))
	setIfNotEmpty(form, "customer_session_client_secret", e.state.CustomerSessionClientSecret)
	if e.profile.PreConfirm {
		form.Set("expected_payment_method_type", e.profile.StripePMType)
	}
	mergeExtraForm(form, e.cfg.Steps[StepConfirm].ExtraForm)

	response, err := e.postForm(ctx, StepConfirm, e.endpoint(StepConfirm), form)
	if err != nil {
		e.noteFailure(err)
		step.fail(err)
		return err
	}
	e.state.Confirmed = true
	e.state.Status = Status(response.JSON)
	if redirect := RedirectURL(response.JSON, response.Body); redirect != "" {
		e.state.Paylink = redirect
		step.note("status=%s，直接返回跳转链接", e.state.Status)
		step.done(response.StatusCode)
		return nil
	}
	if e.profile.StripePMType == "card" {
		// 卡直付没有 redirect_to_url：succeeded / processing 就是扣款已提交，
		// requires_action 表示发卡行要 3DS，链路必须停下来等 OTP。
		switch e.state.Status {
		case "succeeded", "processing", "requires_capture":
			step.note("status=%s，扣款已提交", e.state.Status)
			step.done(response.StatusCode)
			return nil
		case "requires_action":
			e.state.FailureCode = FailureAuthenticationRequired
			err := fmt.Errorf("%w：status=%s", ErrAuthRequired, e.state.Status)
			step.note("%s", err.Error())
			step.fail(err)
			return err
		}
	}
	switch e.state.Status {
	case "failed", "canceled":
		if e.state.FailureCode == "" {
			e.state.FailureCode = classifyCardFailure(string(response.Body))
		}
		if e.state.FailureCode == "" {
			e.state.FailureCode = FailureSessionFailed
		}
		err := fmt.Errorf("%w：status=%s，%s", ErrSessionFailed, e.state.Status, Snippet(response.Body, 300))
		step.note("%s", err.Error())
		step.fail(err)
		return err
	case "requires_action", "requires_approval", "incomplete", "":
		step.note("status=%s，进入 approve / 轮询阶段", e.state.Status)
	default:
		step.note("status=%s", e.state.Status)
	}
	step.done(response.StatusCode)
	return nil
}

// stepApprove 处理手动审批分支：部分通道 confirm 后只返回 requires_approval。
func (e *Extractor) stepApprove(ctx context.Context) error {
	step := e.openStep(StepApprove)
	if e.state.Paylink != "" {
		step.skip("confirm 已直接给出跳转链接")
		return nil
	}
	if e.state.Status != "requires_approval" && e.state.Status != "requires_action" {
		step.skip(fmt.Sprintf("status=%s 不需要 approve", e.state.Status))
		return nil
	}
	form := url.Values{}
	form.Set("key", e.state.PublishableKey)
	form.Set("eid", e.state.EID)
	form.Set("guid", newGUID())
	setIfNotEmpty(form, "customer_session_client_secret", e.state.CustomerSessionClientSecret)
	form.Set("expected_amount", fmt.Sprintf("%d", e.state.ExpectedAmount))
	mergeExtraForm(form, e.cfg.Steps[StepApprove].ExtraForm)

	response, err := e.postForm(ctx, StepApprove, e.endpoint(StepApprove), form)
	if err != nil {
		if e.cfg.stepOptional(StepApprove) && isNotFoundOrMethod(err) {
			step.note("未进入审批分支（端点未命中）")
			step.done(http.StatusNotFound)
			return nil
		}
		step.fail(err)
		return err
	}
	e.state.Approved = true
	e.state.Status = Status(response.JSON)
	if redirect := RedirectURL(response.JSON, response.Body); redirect != "" {
		e.state.Paylink = redirect
	}
	step.note("status=%s", e.state.Status)
	step.done(response.StatusCode)
	return nil
}

// stepPoll 兜住「confirm 返回了但链接还没生成」的情况：第三方钱包与 Stripe 的
// 握手偏慢，通常再轮询十来秒就能拿到，最多等 PollTimeout（默认 90s）。
func (e *Extractor) stepPoll(ctx context.Context) error {
	step := e.openStep(StepRetrieve)
	if e.state.Paylink != "" {
		step.skip("confirm 已直接给出跳转链接")
		return nil
	}
	if e.profile.StripePMType == "card" && cardSettled(e.state.Status) {
		step.skip(fmt.Sprintf("卡直付 status=%s，无跳转链接可等", e.state.Status))
		return nil
	}
	deadline := time.Now().Add(e.cfg.PollTimeout)
	attempt := 0
	var lastStatus string
	for {
		attempt++
		attemptURL := e.endpoint(StepRetrieve)
		if parsed, err := url.Parse(attemptURL); err == nil {
			query := parsed.Query()
			query.Set("guid", newGUID())
			query.Set("eid", e.state.EID)
			parsed.RawQuery = query.Encode()
			attemptURL = parsed.String()
		}
		response, err := e.get(ctx, StepRetrieve, attemptURL)
		if err != nil {
			step.fail(err)
			return err
		}
		lastStatus = Status(response.JSON)
		if lastStatus != "" {
			e.state.Status = lastStatus
		}
		if e.profile.StripePMType == "card" && cardSettled(lastStatus) {
			step.note("卡直付 status=%s，扣款已提交", lastStatus)
			step.done(response.StatusCode)
			return nil
		}
		if redirect := RedirectURL(response.JSON, response.Body); redirect != "" {
			e.state.Paylink = redirect
			step.note("%d 次轮询后取到链接（status=%s）", attempt, lastStatus)
			step.done(response.StatusCode)
			return nil
		}
		switch lastStatus {
		case "failed", "canceled":
			err := fmt.Errorf("%w：轮询时 status=%s", ErrSessionFailed, lastStatus)
			step.fail(err)
			return err
		}
		if time.Now().After(deadline) {
			err := fmt.Errorf("%w：%d 次轮询 / %s 内 status 一直为 %q", ErrNoRedirect, attempt, e.cfg.PollTimeout, lastStatus)
			step.fail(err)
			return err
		}
		select {
		case <-ctx.Done():
			step.fail(ctx.Err())
			return ctx.Err()
		case <-time.After(e.cfg.PollInterval):
		}
	}
}

// setIfNotEmpty 只在有值时写参数：空值参数会让 Stripe 当成显式清空，直接 400。
func setIfNotEmpty(form url.Values, key, value string) {
	if strings.TrimSpace(value) != "" {
		form.Set(key, value)
	}
}

func mergeExtraJSON(base, extra map[string]any) {
	for key, value := range extra {
		base[key] = value
	}
}

func mergeExtraForm(form url.Values, extra map[string]string) {
	for key, value := range extra {
		form.Set(key, value)
	}
}

func containsString(list []string, target string) bool {
	for _, item := range list {
		if item == target {
			return true
		}
	}
	return false
}

func primaryLang(lang string) string {
	trimmed := strings.TrimSpace(lang)
	if trimmed == "" {
		return "en"
	}
	if index := strings.IndexAny(trimmed, "-_"); index > 0 {
		return trimmed[:index]
	}
	return trimmed
}

// newGUID 每个请求都要新的 UUIDv4，Stripe 用它做客端追踪。
func newGUID() string { return uuid.NewString() }

// newElementID 是 Stripe 的 eid：32 位十六进制，去掉短横线即可。
func newElementID() string { return strings.ReplaceAll(uuid.NewString(), "-", "") }

func shortKey(value string) string {
	if value == "" {
		return "-"
	}
	if len(value) <= 12 {
		return value
	}
	return value[:8] + "…" + value[len(value)-4:]
}
