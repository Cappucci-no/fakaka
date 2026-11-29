# 商城代充交付方案 · KC-PAY-GPT 对接

> 「KC 干活、商城卖货」分工模型 · 卡密交付 / 薄网关 / 对账 · v2.0

## 文档信息

| 项 | 内容 |
| --- | --- |
| 版本 | v2.0（替代 v1.0 的「提链 + 卡池一体」链路部分） |
| 日期 | 2026-11-28 |
| 模型 | KC-PAY-GPT 执行开通，Fakaka 商城负责卖货与交付 |
| 关联文档 | 《菲律宾区低价免税代充 · 最终卡池管理方案》v1.0（卡池与 PH 免税价的成本锚，仍有效） |
| 适用范围 | CDK 交付、KC 薄网关对接、订单状态映射、积分对账、卡密库存 |

## 1. 变更记录与现状核对

| 版本 | 日期 | 变更 |
| --- | --- | --- |
| v1.0 | 2026-11-28 | 卡池 + 提链一体方案：自建卡池直付与 12 步提链都在商城侧 |
| v2.0 | 2026-11-28 | 撤掉商城侧提链任务链路，改为「KC 执行、商城卖货」；卡池降级为可选实验能力 |

本次重构已在仓库落地，核对结果与声明一致：

| 位置 | 状态 |
| --- | --- |
| internal/modules/paylinktask/ | 已删除，全仓库无 paylinktask 引用 |
| 容器装配 / AutoMigrate / 队列消费者 / 权限策略 | 已移除，paylink_tasks 不再建表 |
| /api/v1/admin/paylink/* | 8 条路由已撤，后台仅保留卡库 |
| 前端 PaylinkTasks.vue 与 api/paylinkTasks.ts | 已删，菜单与 i18n 同步清空 |
| internal/modules/cardpool/ | 保留（10 条 /card-pool/* 管理接口 + 加密卡库） |
| internal/paylink/ 与 cmd/paylink/ | 保留（卡库存储 CardStore 与命令行提链工具） |
| internal/modules/cardsecret/ | 保留（卡密批次、统计、预留、导入导出、自动发货） |

## 2. 目标与职责边界

目标：**买家在商城下单付款后，20 秒内拿到可兑换的 CDK；开通失败自动退款并回收卡密；每天能对上 KC 的积分账。**

| 做 | 不做 |
| --- | --- |
| 商城：商品、订单、支付、退款、卡密库存、自动发货、分销、对账 | 商城：不持卡、不跑浏览器、不直接调 Stripe、不存买家 ChatGPT 密码 |
| KC：CDK 生成、兑换页、浏览器自动开通、卡池、并发控制、任务监控 | KC：不碰商城订单与资金、不做发票与退款、不存买家手机号 |
| 商城通过薄网关调用 KC 开通能力（方案 2） | 商城在 P0 阶段直接对接 KC 的浏览器自动化细节 |

> 边界一句话：钱和货在商城，账号和支付通道在 KC。任何一方越界，风控与责任都会串味。

## 3. 分工拓扑与交付物

```text
Fakaka（商城）                          KC-PAY-GPT（执行）
─────────────────                       ─────────────────────
商品 / 订单 / 支付 / 退款                CDK 生成 / 兑换页
卡密库存 / 自动发货                      浏览器自动开通 / 卡池 / 并发
分销 / 对账 / 后台                       任务监控 / 账单稽核
        │                                        ▲
        │  ① 卖 CDK（方案 1，人工/半自动）        │
        └────────── ② 薄网关调用（方案 2）──────┘

交付物（方案 1）：一串 CDK ──▶ 买家拿去 KC 兑换 ──▶ 充值完成
交付物（方案 2）：商城订单 ──▶ 网关代提交 ──▶ 回调/轮询 ──▶ 自动完成
```

## 4. 术语校正：三个词别混

| 名词 | 是什么 | 新模型下需要吗 | 落在哪 |
| --- | --- | --- | --- |
| 卡密 / CDK | 买家拿去兑换的一串码 | **需要**（卖的就是它） | cardsecret 模块 |
| 卡密库存 | 某商品某 SKU 下可用码的数量与批次 | **需要**（决定能不能卖） | cardsecret 批次与统计 |
| 卡池（虚拟卡） | 用来付 Stripe 的信用卡/虚拟卡 | 不需要（KC 自己管） | cardpool 模块（保留但不接单） |
| 积分 | 商城向 KC 采购开通能力的计价单位 | 方案 2 需要 | supplier_ledger |

结论不变：**新模型下商城真正需要的是「卡密库存」，不是「信用卡卡池」。** 卡池之所以还留着，是因为它已经建好且不跑不耗资源；一旦确定不做卡直付实验，就该按第 8 节把它摘掉。

## 5. 方案 1：纯 CDK 交付（现状，零开发）

### 5.1 流程

```text
1 运营在 KC 后台批量生成 CDK（按 Plus / Pro 5x / Pro 20x 分档）
2 导出 CSV，在商城后台「卡密批次」导入，绑定商品与 SKU，标记来源
3 买家下单付款 → 订单进入待发货 → 自动发货命中 cardsecret 可用码
4 买家拿到 CDK → 到 KC 兑换页粘贴 CDK + 提交 Session → 3–5 分钟自动开通
5 开通失败 → 买家凭证 → 商城按售后规则换码或退款
6 日终：商城侧按售出数量记成本，KC 侧按积分/账单核对
```

### 5.2 优缺点

| 优点 | 缺点 |
| --- | --- |
| 零开发，今天就能卖 | 买家要跳站到 KC，转化率损失 |
| 商城不接触账号与 Session，责任边界干净 | 开通失败与成功商城不可见，售后靠人工 |
| 卡密库存天然防超卖（预留机制） | 无法自动退款、无法自动换码 |
| KC 侧故障不影响商城下单 | 对账只能按售出数量粗算，积分差异查不到明细 |

### 5.3 运营 SOP 要点

- 批次必填来源（KC 单号），一个批次只对一个商品 SKU，方便追溯与售后。
- 导入后立刻看统计：可用 = 0 时商品应自动下架或转为预售，别让买家付了钱拿不到码。
- 售后换码走「作废 + 补发」两步，不要直接改订单备注，否则对账对不上。
- KC 侧价格调整后，商城售价要同步，否则会出现负毛利单。

## 6. 方案 2：薄网关（推荐）

在 KC 上加一层只做「收单 + 排队 + 回调」的 HTTP 网关，商城后端直接调用。不暴露浏览器自动化细节，也不让商城碰账号密码以外的东西。

### 6.1 接口契约总览

| 方法 | 路径 | 用途 | 幂等 | scope |
| --- | --- | --- | --- | --- |
| GET | /api/plans | 套餐与积分单价 | 天然幂等 | plans:read |
| GET | /api/balance | 积分余额与 USD 余额 | 天然幂等 | balance:read |
| POST | /api/pay/inspect | 校验 Session 格式与 AT 有效期 | 按 body 哈希幂等 | pay:write |
| POST | /api/pay | 建开通单（扣积分/预扣） | **必须** Idempotency-Key | pay:write |
| GET | /api/pay/orders/{id} | 查订单终态 | 天然幂等 | tasks:read |
| POST | 商城 callback_url | KC 主动回调终态 | 按 event_id 去重 | — |

### 6.2 请求与响应示例

```text
POST /api/pay
{
  "idempotency_key": "FK20261128-000123",
  "plan_id": "plus",
  "account": { "session": "<__Secure-next-auth.session-token 或 AT>" },
  "callback_url": "https://shop.example.com/api/v1/callbacks/kc",
  "metadata": { "order_no": "FK20261128-000123", "sku": "gpt-plus-1m" }
}
→ 202 Accepted
{ "order_id": "kc_9f2c1", "status": "queued", "points_reserved": 1650, "created_at": "2026-11-28T11:20:03Z" }

GET /api/pay/orders/kc_9f2c1
{ "order_id": "kc_9f2c1", "status": "succeeded", "points_charged": 1650,
  "topup_code_prefix": "GPT-9F2C", "finished_at": "2026-11-28T11:23:41Z" }

POST /api/v1/callbacks/kc        （KC → 商城）
{ "event": "order.succeeded", "event_id": "evt_7a1", "order_id": "kc_9f2c1",
  "idempotency_key": "FK20261128-000123", "points_charged": 1650,
  "finished_at": "2026-11-28T11:23:41Z" }
```

### 6.3 鉴权：直接复用商城现有的 HMAC 方案

仓库里已经有 `internal/upstream/signer.go`：`Fakaka-Api-Key` / `Fakaka-Timestamp` / `Fakaka-Signature`，签名串 `method\npath\ntimestamp\nmd5(body)`，允许 60 秒偏差。KC 网关按同一套实现即可，商城侧零改动。

| 项 | 约定 |
| --- | --- |
| 传输 | HTTPS，禁用降级 |
| 签名头 | Fakaka-Api-Key / Fakaka-Timestamp / Fakaka-Signature |
| 签名串 | METHOD + 换行 + PATH + 换行 + UNIX 秒 + 换行 + md5hex(原始 body) |
| 时间窗 | ±60 秒，超出直接 401 |
| 比较 | hmac.Equal 常量时间比较 |
| 权限 | API Key 带 scope：plans:read / balance:read / pay:write / tasks:read |
| 回调 | KC 用同一套签名回调商城，商城侧验签失败不改订单状态 |

### 6.4 幂等：商城订单号即幂等键

- 商城侧 `Idempotency-Key = 订单号`，一次订单只允许一个上游单。
- KC 侧对 `idempotency_key` 建唯一索引：重复提交返回 **200 + 原订单**，不返回 409，避免商城误判失败而重建。
- 超时重试只换时间戳，不换 key；换了 key 就等于允许重复扣积分。
- 回调按 `event_id` 唯一索引去重，重复投递直接 200 丢弃。

### 6.5 订单状态映射

| 商城订单状态 | KC 状态 | 触发 |
| --- | --- | --- |
| 已付款 / 待发货 | queued | POST /api/pay 成功 |
| 发货中 | running | 轮询或回调首次进入 running |
| 已完成 | succeeded | 回调 order.succeeded，写卡密为已用或记录上游单号 |
| 发货失败 | failed | 回调 order.failed，按失败码决定自动退款或转人工 |
| 已退款 | refunded | 商城发起退款并回调 KC（可选）或仅本地记账 |
| 已取消 | canceled | 买家在开通前取消，KC 释放积分 |

状态机只允许单向推进：queued → running → succeeded / failed。收到更早状态的回调直接丢弃，不覆盖终态。

### 6.6 回调与轮询

| 维度 | Webhook | 轮询 |
| --- | --- | --- |
| 延迟 | 最低（秒级） | 取决于间隔 |
| 流量 | 低 | 高（每单多次） |
| 实现成本 | 需要验签 + 去重 + 重试 | 简单 |
| 可靠性 | 依赖商城可达性 | 商城主动，天然可靠 |
| 结论 | 主通道 | **必须有**，作为兜底 |

推荐：回调为主，轮询兜底，退避 5s → 15s → 30s → 60s → 120s → 300s，30 分钟仍未终态转人工。KC 侧回调失败重试 5 次（1m/5m/15m/1h/6h），仍失败则等商城轮询取走。

### 6.7 失败与补偿矩阵

| 场景 | 表现 | 商城动作 |
| --- | --- | --- |
| 建单超时（连接超时 / 504） | 无响应 | 同一 Idempotency-Key 重试 3 次（指数退避），仍失败转人工 |
| KC 5xx | 500 / 502 | 退避重试，不换 key，不新建订单 |
| 积分不足 | 402 insufficient_points | 停止重试，告警补积分，订单挂起并通知运营 |
| Session 无效 | 422 invalid_session | 不重试，通知买家重提，按规则退款 |
| 上游开通失败 | order.failed + fail_code | 自动退款 + 卡密回库 + 记录失败原因 |
| 回调重放 | 同 event_id 多次 | 去重后 200，不改状态 |
| 回调乱序 | succeeded 后又收到 running | 丢弃旧状态 |
| 验签失败 | 401 | 拒绝并告警，订单保持原状 |
| KC 长时间不可用 | 连续 5 分钟失败 | 熔断，商品转人工交付，避免买家空等 |

### 6.8 积分账本与日对账

- 每次预扣、实扣、退款都写 `supplier_ledger`，带 ref_no（上游单号）与 balance_after。
- 日终拉 `/api/balance`，与本地账本余额比对，差异 > 1 单积分即告警。
- 差异处理顺序：先查未终态订单（可能已扣未回调），再查重复建单（key 未复用），最后找 KC 人工。
- 月度导出两份流水做全量对账，差异单逐条标注原因。

## 7. 商城侧数据模型

```text
CREATE TABLE upstream_orders (
  id                INTEGER PRIMARY KEY,
  order_no          TEXT NOT NULL UNIQUE,          -- 商城订单号 = 幂等键
  supplier          TEXT NOT NULL DEFAULT 'kc',
  plan_id           TEXT NOT NULL,
  status            TEXT NOT NULL,                 -- queued|running|succeeded|failed|refunded|canceled
  supplier_order_id TEXT,
  points_reserved   INTEGER NOT NULL DEFAULT 0,
  points_charged    INTEGER NOT NULL DEFAULT 0,
  session_fingerprint TEXT,                        -- SHA-256，不存明文
  fail_code         TEXT,
  fail_reason       TEXT,
  created_at        DATETIME NOT NULL,
  updated_at        DATETIME NOT NULL,
  finished_at       DATETIME
);
CREATE UNIQUE INDEX idx_upstream_orders_supplier ON upstream_orders(supplier, supplier_order_id);

CREATE TABLE upstream_callbacks (
  id          INTEGER PRIMARY KEY,
  event_id    TEXT NOT NULL UNIQUE,
  supplier    TEXT NOT NULL,
  order_no    TEXT,
  event       TEXT NOT NULL,
  payload_hash TEXT NOT NULL,
  verified    BOOLEAN NOT NULL DEFAULT 0,
  received_at DATETIME NOT NULL
);

CREATE TABLE supplier_ledger (
  id           INTEGER PRIMARY KEY,
  supplier     TEXT NOT NULL,
  entry_type   TEXT NOT NULL,        -- recharge|charge|refund|adjust
  points       INTEGER NOT NULL,     -- 正负号表示方向
  balance_after INTEGER,
  ref_no       TEXT,
  note         TEXT,
  created_at   DATETIME NOT NULL
);
```

硬约束：买家 Session 只存指纹（售后确需复现时用 AES-GCM 加密另存，密钥与卡库分离）；回调 payload 只存哈希，不存明文 Session。

## 8. 卡池的保留与退出路径

卡池现在是一条「不接单」的旁路。两个终局，二选一，别长期悬着。

| 终局 | 动作 | 影响面 |
| --- | --- | --- |
| A 保留（卡直付实验） | 卡池挂 operations 角色，只手工触发，不接订单流；按 v1 文档做租约与 BIN 配额 | 无，现状即可 |
| B 摘除 | 把 CardStore 拆到独立包（只依赖 crypto/shared），paylink 的 flow 移进 cmd/paylink；删 cardpool 模块、页面、RBAC、i18n | architecture 分层测试、容器装配、cmd/paylink 引用、前端菜单 |

#### 拆包三步（选 B 时）

```text
1 新建 internal/cardvault：搬 cards.go 的加密存储与视图，不依赖 flow
2 internal/paylink 只保留 flow/config/profile，import 改为 cardvault
3 删 internal/modules/cardpool、CardPool.vue、cardPool.ts、/card-pool/* 路由与 RBAC 策略，
  同步 i18n 三语；跑 go test ./... 与 pnpm test 收尾
```

## 9. 成本与定价

成本锚仍是菲律宾区免税价：₱982.14 ≈ **$15.40**（详见 v1 文档第 2 节）。KC 在此基础上加执行毛利，商城再加渠道毛利。

```text
商城毛利 = 售价 − (KC 单价 + 支付通道费 2.5% + 售后损耗 3%)

KC 单价（估算区间，按各供应商公开报价口径浮动）
  自持卡直付    ≈ $15.4 成本 + 卡损耗      → 对商城报价 $16.5–18.0
  上游代充转单  ≈ $16–17 成本             → 对商城报价 $18–19.5
  0 元提链      ≈ 0 资金成本               → 按次收服务费
```

| 档位 | KC 报价（估算） | 建议售价 | 毛利 |
| --- | --- | --- | --- |
| Plus 月付 | $16.5–18.0 | ¥138（$19.3） | $1.3–2.8 |
| Pro 5x | $70–80 | ¥560（$78） | 负毛利风险，需单独核价 |
| Pro 20x | $150–165 | ¥1,180（$165） | 薄，建议按实时汇率周调 |

> Pro 档位价差最大，不要用 Plus 的加价率套；按 v1 文档第 11 节的算式逐档核算，负毛利的档位宁可不卖。

## 10. 实施计划

| 阶段 | 范围 | 工期 | 验收 |
| --- | --- | --- | --- |
| P0 契约冻结 | 6.1 端点 + 6.5 状态映射 + 6.7 失败码表，双方确认 | 0.5 天 | 契约文档签字，错误码表无歧义 |
| P1 KC 网关 | Express 路由 + 验签中间件 + 幂等表 + 队列 + 回调重试 | 2–3 天 | 重复提交返回原单；验签失败 401 |
| P2 商城对接 | upstreamapi 新增 KC adapter、订单状态机、自动发货、后台补单 | 2 天 | 下单到完成全链路跑通，失败自动退款 |
| P3 对账告警 | ledger、日对账任务、低库存与失败率告警 | 1 天 | 人为造差异能在当日被发现 |

## 11. 联调用例（验收清单）

| # | 用例 | 期望 |
| --- | --- | --- |
| 1 | 正常下单 → 回调成功 | 订单 completed，积分实扣，卡密标记已用 |
| 2 | 同一订单重复 POST /api/pay | 返回同一 order_id，积分只扣一次 |
| 3 | KC 超时后商城重试 | 复用 key，最终只有一个上游单 |
| 4 | 积分不足 | 402，订单挂起，不自动退款也不重试 |
| 5 | Session 无效 | 422，订单 failed + 提示买家重提 |
| 6 | 回调重放 3 次 | 只处理一次，状态不变 |
| 7 | 回调乱序（先 succeeded 后 running） | running 被丢弃 |
| 8 | 篡改签名 | 401，订单状态不变，告警 |
| 9 | KC 全程不可用 | 熔断转人工，买家侧有明确提示 |
| 10 | 日终对账差异 3 积分 | 告警并定位到具体订单 |

## 12. 风险与应急

| 风险 | 信号 | 预案 |
| --- | --- | --- |
| KC 单点故障 | 连续 5 分钟建单失败 | 熔断 + 人工交付 + 备用供应商 |
| 积分被刷 | 单账号高频建单、同 Session 反复提交 | 限速 + 单日上限 + 风控标记 |
| Session 泄露 | 日志出现明文 token | redact 层过滤 + 入库只存指纹 + 审计 |
| 回调伪造 | 验签失败陡增 | 轮换密钥、限制来源 IP、告警 |
| 上游涨价 | KC /plans 报价变动 | 售价联动规则，毛利 < 8% 自动下架 |
| 买家账号被封连带售后 | 同批订单集中失败 | 按批次冻结、暂停该渠道、核对 KC 侧卡段 |

## 附录 A：调用示例

```text
# 1 查套餐
curl -s https://kc.example.com/api/plans \
  -H "Fakaka-Api-Key: $KEY" -H "Fakaka-Timestamp: $(date +%s)" \
  -H "Fakaka-Signature: $SIG"

# 2 建单（幂等键 = 商城订单号）
curl -s -X POST https://kc.example.com/api/pay \
  -H "Content-Type: application/json" \
  -H "Fakaka-Api-Key: $KEY" -H "Fakaka-Timestamp: $(date +%s)" \
  -H "Fakaka-Signature: $SIG" \
  -d '{"idempotency_key":"FK20261128-000123","plan_id":"plus",
       "account":{"session":"..."},
       "callback_url":"https://shop.example.com/api/v1/callbacks/kc"}'

# 3 查终态
curl -s https://kc.example.com/api/pay/orders/kc_9f2c1 \
  -H "Fakaka-Api-Key: $KEY" -H "Fakaka-Timestamp: $(date +%s)" \
  -H "Fakaka-Signature: $SIG"
```

## 附录 B：KC 侧验签中间件（Node）

```text
const crypto = require('crypto');

function verify(req, secret) {
  const ts = Number(req.header('Fakaka-Timestamp') || 0);
  if (!ts || Math.abs(Date.now() / 1000 - ts) > 60) return false;
  const raw = req.rawBody || Buffer.from(JSON.stringify(req.body || {}));
  const bodyMd5 = crypto.createHash('md5').update(raw).digest('hex');
  const str = `${req.method}\n${req.path}\n${ts}\n${bodyMd5}`;
  const expect = crypto.createHmac('sha256', secret).update(str).digest('hex');
  const got = req.header('Fakaka-Signature') || '';
  return got.length === expect.length &&
         crypto.timingSafeEqual(Buffer.from(got), Buffer.from(expect));
}
// express.json({ verify: (req, _res, buf) => { req.rawBody = buf; } })
```

## 附录 C：商城侧适配器骨架（Go）

```text
// internal/upstream/kc.go —— 复用现有 signer，不新增签名实现
type KCClient struct {
    base  string
    key   string
    secret string
    http  *http.Client
}

func (c *KCClient) CreatePay(ctx context.Context, in CreatePayInput) (*PayOrder, error) {
    body, _ := json.Marshal(in)
    ts := time.Now().Unix()
    sig := upstream.Sign(c.secret, http.MethodPost, "/api/pay", ts, body)
    req, _ := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/api/pay", bytes.NewReader(body))
    req.Header.Set(upstream.HeaderApiKey, c.key)
    req.Header.Set(upstream.HeaderTimestamp, strconv.FormatInt(ts, 10))
    req.Header.Set(upstream.HeaderSignature, sig)
    req.Header.Set("Content-Type", "application/json")
    req.Header.Set("Idempotency-Key", in.OrderNo)
    // 超时 15s，仅对 5xx/超时重试 3 次，幂等键不换
    return c.do(req)
}
```
