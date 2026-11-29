package paylink

import (
	"encoding/json"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// OpenAI 与 Stripe 的响应在不同时期会换包装层（有时平铺，有时塞进
// checkout_session / payment_method_configuration 里），所以取值统一走
// 「多路径候选 + 兜底深搜」的组合，而不是硬绑一个 JSON 结构。

// dig 按路径逐级取 map 里的值。
func dig(root map[string]any, path ...string) (any, bool) {
	var current any = root
	for _, key := range path {
		object, ok := current.(map[string]any)
		if !ok {
			return nil, false
		}
		next, ok := object[key]
		if !ok {
			return nil, false
		}
		current = next
	}
	return current, true
}

// digAny 依次尝试多条路径，返回第一个命中的值。
func digAny(root map[string]any, paths ...[]string) (any, bool) {
	for _, path := range paths {
		if value, ok := dig(root, path...); ok && value != nil {
			return value, true
		}
	}
	return nil, false
}

// digString 取字符串；数字会被格式化成字符串。
func digString(root map[string]any, paths ...[]string) string {
	value, ok := digAny(root, paths...)
	if !ok {
		return ""
	}
	switch typed := value.(type) {
	case string:
		return typed
	case json.Number:
		return typed.String()
	case float64:
		return strconv.FormatFloat(typed, 'f', -1, 64)
	case int64:
		return strconv.FormatInt(typed, 10)
	}
	return ""
}

// digInt64 取整数；接受数字与纯数字字符串。
func digInt64(root map[string]any, paths ...[]string) (int64, bool) {
	value, ok := digAny(root, paths...)
	if !ok {
		return 0, false
	}
	return asInt64(value)
}

// digStrings 取字符串数组，也会把单个字符串当单元素数组处理。
func digStrings(root map[string]any, paths ...[]string) []string {
	value, ok := digAny(root, paths...)
	if !ok {
		return nil
	}
	switch typed := value.(type) {
	case []any:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			if text, ok := item.(string); ok {
				out = append(out, text)
			}
		}
		return out
	case []string:
		return typed
	case string:
		if typed == "" {
			return nil
		}
		return []string{typed}
	}
	return nil
}

// digMap 取子对象。
func digMap(root map[string]any, paths ...[]string) map[string]any {
	value, ok := digAny(root, paths...)
	if !ok {
		return nil
	}
	object, _ := value.(map[string]any)
	return object
}

func asInt64(value any) (int64, bool) {
	switch typed := value.(type) {
	case float64:
		return int64(typed), true
	case int64:
		return typed, true
	case int:
		return int64(typed), true
	case json.Number:
		parsed, err := typed.Int64()
		if err != nil {
			return 0, false
		}
		return parsed, true
	case string:
		parsed, err := strconv.ParseInt(strings.TrimSpace(typed), 10, 64)
		if err != nil {
			return 0, false
		}
		return parsed, true
	}
	return 0, false
}

// findValues 深搜指定键，返回全部命中值（先序）。
func findValues(node any, key string) []any {
	var out []any
	var walk func(any)
	walk = func(current any) {
		switch typed := current.(type) {
		case map[string]any:
			keys := make([]string, 0, len(typed))
			for name := range typed {
				keys = append(keys, name)
			}
			sort.Strings(keys)
			if value, ok := typed[key]; ok {
				out = append(out, value)
			}
			for _, name := range keys {
				walk(typed[name])
			}
		case []any:
			for _, item := range typed {
				walk(item)
			}
		}
	}
	walk(node)
	return out
}

// findURL 在深搜命中的值里找第一条像跳转地址的字符串。
func findURL(node any, key string) string {
	for _, value := range findValues(node, key) {
		switch typed := value.(type) {
		case string:
			if isHTTPURL(typed) {
				return typed
			}
		case map[string]any:
			if url := digString(typed, []string{"url"}); url != "" {
				return url
			}
		}
	}
	// redirect_to_url 有时是字符串本身。
	for _, value := range findValues(node, "redirect_url") {
		if text, ok := value.(string); ok && isHTTPURL(text) {
			return text
		}
	}
	return ""
}

// fallbackURLPattern 是最后一层兜底：直接从原始响应体里捞 Stripe 的跳转串。
var fallbackURLPattern = regexp.MustCompile(`https://(?:hooks|checkout|pay)\.stripe\.com/[A-Za-z0-9._~:/?#\[\]@!$&'()*+,;=%-]+`)

// RedirectURL 取出 Stripe 的第三方收银台跳转地址。
//
// 取法按可靠性排序：next_action.redirect_to_url.url（文章给的最终形态）→
// payment_intent / setup_intent 下的同名字段 → 深搜 → 原始文本正则兜底。
func RedirectURL(root map[string]any, raw []byte) string {
	candidates := [][]string{
		{"next_action", "redirect_to_url", "url"},
		{"next_action", "redirect_to_url"},
		{"redirect_to_url", "url"},
		{"payment_intent", "next_action", "redirect_to_url", "url"},
		{"payment_intent", "next_action", "redirect_to_url"},
		{"setup_intent", "next_action", "redirect_to_url", "url"},
		{"next_action", "url"},
	}
	for _, path := range candidates {
		if value := digString(root, path); isHTTPURL(value) {
			return value
		}
	}
	if url := findURL(root, "redirect_to_url"); url != "" {
		return url
	}
	if len(raw) > 0 {
		if match := fallbackURLPattern.Find(raw); match != nil {
			return string(match)
		}
	}
	return ""
}

// AmountTotal 取应付金额（最小货币单位）。
//
// 铁律：优先税务更新后的快照 snapshot.amount_total；init 刚返回的裸价在加完当地
// 增值税后通常会变，拿裸价去 confirm 会因差一分钱被拒。
func AmountTotal(raw []byte) (int64, bool) {
	var root map[string]any
	if err := json.Unmarshal(raw, &root); err != nil {
		return 0, false
	}
	paths := [][]string{
		{"snapshot", "amount_total"},
		{"amount_total"},
		{"total_summary", "total"},
		{"total"},
		{"amount_due"},
		{"payment_intent", "amount"},
	}
	if amount, ok := digInt64(root, paths...); ok && amount > 0 {
		return amount, true
	}
	if updated := digMap(root, []string{"snapshot"}); updated != nil {
		if amount, ok := digInt64(updated, []string{"amount_total"}, []string{"total"}); ok && amount > 0 {
			return amount, true
		}
	}
	return 0, false
}

// Status 取支付会话状态。
func Status(root map[string]any) string {
	return digString(root,
		[]string{"status"},
		[]string{"payment_page", "status"},
		[]string{"payment_intent", "status"},
		[]string{"snapshot", "status"},
	)
}

// SessionID 兼容 checkout_session_id / session_id / nested checkout_session。
func SessionID(root map[string]any) string {
	return digString(root,
		[]string{"checkout_session_id"},
		[]string{"session_id"},
		[]string{"checkout_session", "id"},
		[]string{"checkout_session", "session_id"},
		[]string{"id"},
	)
}

// PublishableKey 取 Stripe 公钥。
func PublishableKey(root map[string]any) string {
	return digString(root,
		[]string{"publishable_key"},
		[]string{"publishableKey"},
		[]string{"checkout_session", "publishable_key"},
		[]string{"stripe_publishable_key"},
	)
}

// PaymentMethodTypes 取该会话允许的支付方式列表。
func PaymentMethodTypes(root map[string]any) []string {
	types := digStrings(root,
		[]string{"payment_method_types"},
		[]string{"checkout_session", "payment_method_types"},
		[]string{"payment_method_configuration", "payment_method_types"},
	)
	if len(types) == 0 {
		if page := digMap(root, []string{"payment_page"}); page != nil {
			types = digStrings(page, []string{"payment_method_types"})
		}
	}
	return types
}

// CustomerSessionSecret 取 cuss_ 开头的客户会话密钥，后续每步都要带上。
func CustomerSessionSecret(root map[string]any) string {
	return digString(root,
		[]string{"payment_method_configuration", "customer_session_client_secret"},
		[]string{"customer_session_client_secret"},
		[]string{"customer_session", "client_secret"},
		[]string{"customer_session_client_secret", "secret"},
	)
}

// MerchantReferenceID 取 mri_ 商户引用号。
func MerchantReferenceID(root map[string]any) string {
	return digString(root,
		[]string{"payment_method_configuration", "merchant_reference_id"},
		[]string{"merchant_reference_id"},
		[]string{"payment_page", "merchant_reference_id"},
	)
}

// ElementID 取 Stripe 的 eid，下一步必须带上刚吐出来的新值。
func ElementID(root map[string]any) string {
	return digString(root,
		[]string{"eid"},
		[]string{"element_id"},
		[]string{"payment_page", "eid"},
	)
}

// Currency 取结账会话币种。
func Currency(root map[string]any) string {
	return digString(root,
		[]string{"currency"},
		[]string{"snapshot", "currency"},
		[]string{"payment_page", "currency"},
	)
}

func isHTTPURL(value string) bool {
	return strings.HasPrefix(value, "https://") || strings.HasPrefix(value, "http://")
}
