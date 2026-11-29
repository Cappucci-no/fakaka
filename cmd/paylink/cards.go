package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/Fakaka/internal/paylink"
)

// cardUsage 是 `paylink cards` 的帮助文本。
const cardUsage = `paylink cards —— 卡库管理

用法：
  paylink cards list   [-cards cards.json] [-status active] [-q 关键字] [-json]
  paylink cards add    -number 卡号 -expiry MM/YY -cvc CVV -holder 姓名 [-label 备注名]
                       [-country US] [-state Oregon] [-postal 97201] [-city Portland]
                       [-line1 地址1] [-email 邮箱] [-status active] [-3ds unknown] [-notes 备注] [-json]
  paylink cards show   -id card_xxx [-json]
  paylink cards reveal -id card_xxx [-json]
  paylink cards update -id card_xxx [-label/-number/-expiry/-cvc/-holder/-country/-state/-postal/-city/-line1/-email/-status/-3ds/-notes]
  paylink cards events [-id card_xxx] [-limit 200] [-json]   # 不给 -id 就是全库流水
  paylink cards result -id card_xxx -result succeeded [-3ds none] [-note 备注]
  paylink cards delete -id card_xxx
  paylink cards next
  paylink cards export -out cards.plain.json

环境变量：
  PAYLINK_API_BASE     主站地址：配置后所有卡库操作走 API（推荐，生产唯一写法）
  PAYLINK_API_TOKEN    后台访问令牌（JWT 或 admin API Token）
  PAYLINK_CARDS        文件模式卡库路径（离线迁移/兜底用）
  PAYLINK_CARD_KEY     卡库主密钥（32 字节原文 / 64 位 hex / base64），留空用 <卡库>.key
`

// 卡库文件与密钥文件都在 0600，管理命令不需要跑提链链路。
func runCardsCommand(_ context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, cardUsage)
		return exitUsage
	}
	action, rest := args[0], args[1:]
	switch action {
	case "list":
		return cardList(rest, stdout, stderr)
	case "add":
		return cardAdd(rest, stdout, stderr)
	case "show":
		return cardShow(rest, stdout, stderr)
	case "reveal":
		return cardReveal(rest, stdout, stderr)
	case "update":
		return cardUpdate(rest, stdout, stderr)
	case "events":
		return cardEvents(rest, stdout, stderr)
	case "result":
		return cardResult(rest, stdout, stderr)
	case "delete":
		return cardDelete(rest, stdout, stderr)
	case "next":
		return cardNext(rest, stdout, stderr)
	case "export":
		return cardExport(rest, stdout, stderr)
	case "help", "-h", "--help":
		fmt.Fprint(stdout, cardUsage)
		return exitOK
	default:
		fmt.Fprintf(stderr, "未知卡片子命令 %q\n\n%s", action, cardUsage)
		return exitUsage
	}
}

// cardFields 收拢 add / update 共用的入参。
type cardFields struct {
	label   *string
	number  *string
	expiry  *string
	cvc     *string
	holder  *string
	country *string
	state   *string
	postal  *string
	city    *string
	line1   *string
	email   *string
	status  *string
	threeDS *string
	notes   *string
}

func bindCardFields(fs *flag.FlagSet) *cardFields {
	fields := &cardFields{}
	fields.label = fs.String("label", "", "备注名，如 SupayCard 主卡")
	fields.number = fs.String("number", "", "卡号（空格 / 连字符会被忽略，自动过 Luhn）")
	fields.expiry = fs.String("expiry", "", "有效期 MM/YY")
	fields.cvc = fs.String("cvc", "", "CVV（Amex 4 位，其余 3 位）")
	fields.holder = fs.String("holder", "", "持卡人姓名（卡面拼音）")
	fields.country = fs.String("country", "", "账单国家两位码，如 US")
	fields.state = fs.String("state", "", "账单州 / 省，如 Oregon")
	fields.postal = fs.String("postal", "", "账单邮编，如 97201")
	fields.city = fs.String("city", "", "账单城市")
	fields.line1 = fs.String("line1", "", "账单地址第一行")
	fields.email = fs.String("email", "", "账单邮箱")
	fields.status = fs.String("status", "", "卡状态：active / paused / dead")
	fields.threeDS = fs.String("3ds", "", "3DS 观测：unknown / none / required（也认 未测 / 无 / 有）")
	fields.notes = fs.String("notes", "", "备注")
	return fields
}

func (f cardFields) input() paylink.CardInput {
	return paylink.CardInput{
		Label:   *f.label,
		Number:  *f.number,
		Expiry:  *f.expiry,
		CVC:     *f.cvc,
		Holder:  *f.holder,
		Status:  *f.status,
		ThreeDS: *f.threeDS,
		Notes:   *f.notes,
		Billing: paylink.BillingAddress{
			Country:    *f.country,
			State:      *f.state,
			PostalCode: *f.postal,
			City:       *f.city,
			Line1:      *f.line1,
			Email:      *f.email,
		},
	}
}

// parseCardFlags 解析子命令参数；-h 视为成功退出。
func parseCardFlags(fs *flag.FlagSet, args []string, stderr io.Writer) (int, bool) {
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK, false
		}
		fmt.Fprintf(stderr, "参数错误: %v\n", err)
		return exitUsage, false
	}
	return exitOK, true
}

func cardList(args []string, stdout, stderr io.Writer) int {
	flags := newCardFlags("list", stderr)
	status := flags.fs.String("status", "", "只看某个状态：active / paused / dead")
	query := flags.fs.String("q", "", "按 BIN / 后四位 / 持卡人 / 备注搜索")
	asJSON := flags.fs.Bool("json", false, "输出 JSON")
	if code, ok := parseCardFlags(flags.fs, args, stderr); !ok {
		return code
	}
	store, code, ok := flags.backend(stderr)
	if !ok {
		return code
	}
	views := store.List(paylink.CardFilter{Status: *status, Query: *query})
	if *asJSON {
		return printJSON(stdout, stderr, map[string]any{"cards": views, "count": len(views)})
	}
	if len(views) == 0 {
		fmt.Fprintf(stdout, "卡库 %s 里没有匹配的卡\n", store.Path())
		return exitOK
	}
	tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\t卡片\tBIN\t有效期\t持卡人\t状态\t3DS\t使用\t最近结果")
	for _, view := range views {
		status := view.Status
		if view.Expired {
			status += "(过期)"
		}
		usage := fmt.Sprintf("%d", view.UsageCount)
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
			view.ID, view.NumberMasked, view.Bin, view.Expiry, view.Holder,
			status, view.ThreeDS, usage, emptyDash(view.LastResult))
	}
	_ = tw.Flush()
	fmt.Fprintf(stdout, "\n共 %d 张 / 库内 %d 张 · %s\n", len(views), store.Count(), store.Path())
	return exitOK
}

func cardAdd(args []string, stdout, stderr io.Writer) int {
	flags := newCardFlags("add", stderr)
	fields := bindCardFields(flags.fs)
	asJSON := flags.fs.Bool("json", false, "输出 JSON")
	if code, ok := parseCardFlags(flags.fs, args, stderr); !ok {
		return code
	}
	store, code, ok := flags.backend(stderr)
	if !ok {
		return code
	}
	view, err := store.Create(fields.input())
	if err != nil {
		fmt.Fprintf(stderr, "新增失败: %v\n", err)
		return exitUsage
	}
	if *asJSON {
		return printJSON(stdout, stderr, view)
	}
	fmt.Fprintf(stdout, "已写入 %s：%s %s，有效期 %s，持卡人 %s\n",
		view.ID, view.Brand, view.NumberMasked, view.Expiry, view.Holder)
	fmt.Fprintf(stdout, "卡库 %s（AES-256-GCM 加密，列表只露 BIN 与后四位）\n", store.Path())
	return exitOK
}

func cardShow(args []string, stdout, stderr io.Writer) int {
	flags := newCardFlags("show", stderr)
	id := flags.fs.String("id", "", "卡片 ID")
	asJSON := flags.fs.Bool("json", false, "输出 JSON")
	if code, ok := parseCardFlags(flags.fs, args, stderr); !ok {
		return code
	}
	store, code, ok := flags.backend(stderr)
	if !ok {
		return code
	}
	view, err := store.Get(*id)
	if err != nil {
		fmt.Fprintf(stderr, "查询失败: %v\n", err)
		return exitFlowFail
	}
	if *asJSON {
		return printJSON(stdout, stderr, view)
	}
	printCardDetail(stdout, view)
	return exitOK
}

func cardReveal(args []string, stdout, stderr io.Writer) int {
	flags := newCardFlags("reveal", stderr)
	id := flags.fs.String("id", "", "卡片 ID")
	asJSON := flags.fs.Bool("json", false, "输出 JSON")
	if code, ok := parseCardFlags(flags.fs, args, stderr); !ok {
		return code
	}
	store, code, ok := flags.backend(stderr)
	if !ok {
		return code
	}
	reveal, err := store.Reveal(*id)
	if err != nil {
		fmt.Fprintf(stderr, "读取明文失败: %v\n", err)
		return exitFlowFail
	}
	if *asJSON {
		return printJSON(stdout, stderr, reveal)
	}
	fmt.Fprintf(stdout, "卡号\t%s\n有效期\t%s\nCVV\t%s\n持卡人\t%s\n账单地址\t%s\n状态\t%s\n3DS\t%s\n",
		reveal.Number, reveal.Expiry, reveal.CVC, reveal.Holder,
		billingLine(reveal.Billing), reveal.Status, reveal.ThreeDS)
	fmt.Fprintln(stderr, "提示：明文仅本次输出，已记一条 reveal 审计事件。")
	return exitOK
}

func cardUpdate(args []string, stdout, stderr io.Writer) int {
	flags := newCardFlags("update", stderr)
	id := flags.fs.String("id", "", "卡片 ID")
	fields := bindCardFields(flags.fs)
	asJSON := flags.fs.Bool("json", false, "输出 JSON")
	if code, ok := parseCardFlags(flags.fs, args, stderr); !ok {
		return code
	}
	store, code, ok := flags.backend(stderr)
	if !ok {
		return code
	}
	view, err := store.Update(*id, fields.input())
	if err != nil {
		fmt.Fprintf(stderr, "修改失败: %v\n", err)
		return exitUsage
	}
	if *asJSON {
		return printJSON(stdout, stderr, view)
	}
	fmt.Fprintf(stdout, "已更新 %s：状态 %s，3DS %s，有效期 %s\n", view.ID, view.Status, view.ThreeDS, view.Expiry)
	return exitOK
}

func cardEvents(args []string, stdout, stderr io.Writer) int {
	flags := newCardFlags("events", stderr)
	id := flags.fs.String("id", "", "卡片 ID，留空输出全库流水")
	limit := flags.fs.Int("limit", 200, "全库流水条数上限（最大 1000）")
	asJSON := flags.fs.Bool("json", false, "输出 JSON")
	if code, ok := parseCardFlags(flags.fs, args, stderr); !ok {
		return code
	}
	store, code, ok := flags.backend(stderr)
	if !ok {
		return code
	}
	if strings.TrimSpace(*id) == "" {
		upper := *limit
		if upper <= 0 || upper > 1000 {
			upper = 1000
		}
		entries := store.AllEvents(upper)
		if *asJSON {
			return printJSON(stdout, stderr, map[string]any{"events": entries, "count": len(entries)})
		}
		if len(entries) == 0 {
			fmt.Fprintln(stdout, "暂无流水")
			return exitOK
		}
		tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "时间\t卡片\t动作\t说明")
		for _, entry := range entries {
			fmt.Fprintf(tw, "%s\t%s %s\t%s\t%s\n",
				entry.At.Format(time.RFC3339), entry.NumberMasked, entry.CardID,
				entry.Action, emptyDash(entry.Note))
		}
		_ = tw.Flush()
		return exitOK
	}
	events, err := store.Events(*id)
	if err != nil {
		fmt.Fprintf(stderr, "读取流水失败: %v\n", err)
		return exitFlowFail
	}
	if *asJSON {
		return printJSON(stdout, stderr, map[string]any{"events": events})
	}
	if len(events) == 0 {
		fmt.Fprintln(stdout, "暂无流水")
		return exitOK
	}
	tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "时间\t动作\t说明")
	for _, event := range events {
		fmt.Fprintf(tw, "%s\t%s\t%s\n", event.At.Format(time.RFC3339), event.Action, emptyDash(event.Note))
	}
	_ = tw.Flush()
	return exitOK
}

func cardResult(args []string, stdout, stderr io.Writer) int {
	flags := newCardFlags("result", stderr)
	id := flags.fs.String("id", "", "卡片 ID")
	result := flags.fs.String("result", "", "结果：succeeded / card_declined / authentication_required / incorrect_cvc …")
	threeDS := flags.fs.String("3ds", "", "顺带更新 3DS 观测")
	note := flags.fs.String("note", "", "备注")
	asJSON := flags.fs.Bool("json", false, "输出 JSON")
	if code, ok := parseCardFlags(flags.fs, args, stderr); !ok {
		return code
	}
	store, code, ok := flags.backend(stderr)
	if !ok {
		return code
	}
	view, err := store.RecordResult(*id, *result, *threeDS, *note)
	if err != nil {
		fmt.Fprintf(stderr, "记录失败: %v\n", err)
		return exitUsage
	}
	if *asJSON {
		return printJSON(stdout, stderr, view)
	}
	fmt.Fprintf(stdout, "已记录 %s：结果 %s，3DS %s，累计使用 %d 次，状态 %s\n",
		view.ID, view.LastResult, view.ThreeDS, view.UsageCount, view.Status)
	return exitOK
}

func cardDelete(args []string, stdout, stderr io.Writer) int {
	flags := newCardFlags("delete", stderr)
	id := flags.fs.String("id", "", "卡片 ID")
	if code, ok := parseCardFlags(flags.fs, args, stderr); !ok {
		return code
	}
	store, code, ok := flags.backend(stderr)
	if !ok {
		return code
	}
	if err := store.Delete(*id); err != nil {
		fmt.Fprintf(stderr, "删除失败: %v\n", err)
		return exitFlowFail
	}
	fmt.Fprintf(stdout, "已删除 %s，库内剩 %d 张\n", *id, store.Count())
	return exitOK
}

func cardNext(args []string, stdout, stderr io.Writer) int {
	flags := newCardFlags("next", stderr)
	asJSON := flags.fs.Bool("json", false, "输出 JSON")
	if code, ok := parseCardFlags(flags.fs, args, stderr); !ok {
		return code
	}
	store, code, ok := flags.backend(stderr)
	if !ok {
		return code
	}
	view, err := store.NextActive()
	if err != nil {
		fmt.Fprintf(stderr, "选卡失败: %v\n", err)
		return exitFlowFail
	}
	if *asJSON {
		return printJSON(stdout, stderr, view)
	}
	fmt.Fprintf(stdout, "下一次可用：%s %s（%s），3DS %s\n", view.ID, view.NumberMasked, view.Brand, view.ThreeDS)
	return exitOK
}

func cardExport(args []string, stdout, stderr io.Writer) int {
	flags := newCardFlags("export", stderr)
	out := flags.fs.String("out", "", "导出路径（明文，0600）")
	if code, ok := parseCardFlags(flags.fs, args, stderr); !ok {
		return code
	}
	if strings.TrimSpace(*out) == "" {
		fmt.Fprintln(stderr, "缺少 -out，导出的是明文卡库，必须显式给路径")
		return exitUsage
	}
	if flags.apiMode() {
		fmt.Fprintln(stderr, "库模式下不再导出明文文件：请用数据库备份，或对单卡用 reveal")
		return exitUsage
	}
	store, err := paylink.OpenCardStore(*flags.path)
	if err != nil {
		fmt.Fprintf(stderr, "打开卡库失败: %v\n", err)
		return exitFlowFail
	}
	count, err := store.Export(*out)
	if err != nil {
		fmt.Fprintf(stderr, "导出失败: %v\n", err)
		return exitFlowFail
	}
	fmt.Fprintf(stdout, "已导出 %d 张到 %s（0600，用完记得删）\n", count, *out)
	return exitOK
}

// runServeCommand 起卡库管理后台，令牌可由 -admin-token 或 PAYLINK_ADMIN_TOKEN 提供。
func runServeCommand(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("paylink serve", flag.ContinueOnError)
	fs.SetOutput(stderr)
	path := fs.String("cards", paylink.DefaultCardStorePath(), "卡库文件路径")
	listen := fs.String("listen", "127.0.0.1:8787", "监听地址，默认只绑本机")
	token := fs.String("admin-token", os.Getenv("PAYLINK_ADMIN_TOKEN"), "管理后台访问令牌（也可用 PAYLINK_ADMIN_TOKEN）")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		fmt.Fprintf(stderr, "参数错误: %v\n", err)
		return exitUsage
	}
	if strings.TrimSpace(*token) == "" {
		fmt.Fprintln(stderr, "缺少访问令牌：加 -admin-token 或设 PAYLINK_ADMIN_TOKEN（建议 openssl rand -hex 16）")
		return exitUsage
	}
	store, err := paylink.OpenCardStore(*path)
	if err != nil {
		fmt.Fprintf(stderr, "打开卡库失败: %v\n", err)
		return exitFlowFail
	}
	handler, err := paylink.NewCardAdminHandler(paylink.CardAdminOptions{
		Store: store,
		Token: *token,
		Logf: func(format string, args ...any) {
			fmt.Fprintf(stderr, "[card-admin] "+format+"\n", args...)
		},
	})
	if err != nil {
		fmt.Fprintf(stderr, "启动失败: %v\n", err)
		return exitUsage
	}
	listener, err := net.Listen("tcp", *listen)
	if err != nil {
		fmt.Fprintf(stderr, "监听 %s 失败: %v\n", *listen, err)
		return exitFlowFail
	}
	server := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}
	fmt.Fprintf(stdout, "卡库管理后台 http://%s/ · 卡库 %s · 共 %d 张\n",
		browseAddress(listener.Addr()), store.Path(), store.Count())

	errCh := make(chan error, 1)
	go func() { errCh <- server.Serve(listener) }()

	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdownCtx)
		fmt.Fprintln(stdout, "已停止管理后台")
		return exitOK
	case serveErr := <-errCh:
		if errors.Is(serveErr, http.ErrServerClosed) {
			return exitOK
		}
		fmt.Fprintf(stderr, "服务异常退出: %v\n", serveErr)
		return exitFlowFail
	}
}

func printJSON(stdout, stderr io.Writer, payload any) int {
	raw, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		fmt.Fprintf(stderr, "编码 JSON 失败: %v\n", err)
		return exitFlowFail
	}
	fmt.Fprintln(stdout, string(raw))
	return exitOK
}

func printCardDetail(stdout io.Writer, view paylink.CardView) {
	fmt.Fprintf(stdout, "ID\t%s\n卡片\t%s %s\nBIN\t%s\n后四位\t%s\n有效期\t%s%s\n持卡人\t%s\n账单地址\t%s\n状态\t%s\n3DS\t%s\n使用次数\t%d\n最近结果\t%s\n备注\t%s\n创建\t%s\n更新\t%s\n",
		view.ID, view.Brand, view.NumberMasked, view.Bin, view.Last4, view.Expiry,
		expiredSuffix(view.Expired), view.Holder, billingLine(view.Billing), view.Status,
		view.ThreeDS, view.UsageCount, emptyDash(view.LastResult), emptyDash(view.Notes),
		view.CreatedAt.Format(time.RFC3339), view.UpdatedAt.Format(time.RFC3339))
}

func expiredSuffix(expired bool) string {
	if expired {
		return "（已过期）"
	}
	return ""
}

func billingLine(address paylink.BillingAddress) string {
	parts := make([]string, 0, 6)
	for _, value := range []string{address.Country, address.State, address.City, address.PostalCode, address.Line1, address.Email} {
		if strings.TrimSpace(value) != "" {
			parts = append(parts, value)
		}
	}
	if len(parts) == 0 {
		return "-"
	}
	return strings.Join(parts, " / ")
}

func emptyDash(value string) string {
	if strings.TrimSpace(value) == "" {
		return "-"
	}
	return value
}

// browseAddress 把 0.0.0.0 / :: 换成可直接点开的本机地址。
func browseAddress(addr net.Addr) string {
	host, port, err := net.SplitHostPort(addr.String())
	if err != nil {
		return addr.String()
	}
	if host == "" || host == "::" || host == "0.0.0.0" {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, port)
}
