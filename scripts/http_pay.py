#!/usr/bin/env python3
"""ChatGPT Plus 纯 HTTP 代充（零浏览器依赖）。

链路四步：
  1. sentinel 令牌纯算  —— 25 项指纹数组 + FNV-1a PoW，不启动浏览器
  2. 建单              —— POST /backend-api/payments/checkout  → cs_live_
  3. 取支付参数        —— GET  .../checkout/openai_llc/{cs}     → pk_live_
  4. 确认支付          —— POST api.stripe.com/v1/payment_pages/{cs}/confirm
                          用 payment_method_data 直接传卡，绕开 Stripe 的
                          publishable-key tokenization 限制（该限制只封 payment_methods）

免税州：卡上直接带 US-OR 97201 账单地址，Stripe 按它算税，VAT 归零。

依赖：
  pip install curl_cffi --target=/tmp/pylibs
  PYTHONPATH=/tmp/pylibs python3 http_pay.py

环境变量：
  ST_FILE       sessionToken 文件（默认 /tmp/st10.txt）
  AT_FILE       accessToken 文件（默认 /tmp/at10.txt）
  ACCOUNT_ID    ChatGPT-Account-Id（默认按当前账号）
  DEVICE_ID     oai-did（默认按当前设备）
  PH_PROXY      PH 住宅代理，如 http://host:8080；留空则直连
  PH_PROXY_USER / PH_PROXY_PASS   代理认证
  CARD_NUMBER / CARD_EXP_M / CARD_EXP_Y / CARD_CVC
  CONFIRM=1     才真正提交支付（默认只跑到取 pk 为止）
"""

import base64
import json
import os
import sys
import time
import uuid
from datetime import datetime, timedelta, timezone

from curl_cffi import requests

# ── 账号与出口 ────────────────────────────────────────────────────────────
AT = open(os.environ.get("AT_FILE", "/tmp/at10.txt")).read().strip()
ST = open(os.environ.get("ST_FILE", "/tmp/st10.txt")).read().strip()
ACCOUNT_ID = os.environ.get("ACCOUNT_ID", "74bba740-16fd-4a54-b7ff-e4152ce3f2c5")
DEVICE_ID = os.environ.get("DEVICE_ID", "62cb75e5-9a69-4011-a8c0-b054de3f07d2")
USER_AGENT = os.environ.get(
    "USER_AGENT",
    "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) "
    "AppleWebKit/537.36 (KHTML, like Gecko) Chrome/158.0.0.0 Safari/537.36",
)
TZ = timezone(timedelta(hours=8))

PROXY_HOST = os.environ.get("PH_PROXY", "").strip()
PROXY_USER = os.environ.get("PH_PROXY_USER", "").strip()
PROXY_PASS = os.environ.get("PH_PROXY_PASS", "").strip()

CARD = {
    "number": os.environ.get("CARD_NUMBER", "5378727137200532"),
    "exp_month": os.environ.get("CARD_EXP_M", "11"),
    "exp_year": os.environ.get("CARD_EXP_Y", "2028"),
    "cvc": os.environ.get("CARD_CVC", "634"),
}
BILLING = {
    "name": os.environ.get("BILLING_NAME", "API User"),
    "country": os.environ.get("BILLING_COUNTRY", "US"),
    "state": os.environ.get("BILLING_STATE", "OR"),
    "postal_code": os.environ.get("BILLING_ZIP", "97201"),
    "city": os.environ.get("BILLING_CITY", "Portland"),
    "line1": os.environ.get("BILLING_LINE1", "1000 SW Broadway"),
}

# 浏览器指纹候选：建单返回 400 说明 TLS 指纹没对上，逐个降级重试
IMPERSONATE_VERSIONS = ["chrome131", "chrome133", "chrome136", "chrome124", "chrome120"]

COOKIE = f"__Secure-next-auth.session-token={ST}; oai-did={DEVICE_ID}"

BASE_HEADERS = {
    "Authorization": f"Bearer {AT}",
    "Cookie": COOKIE,
    "ChatGPT-Account-Id": ACCOUNT_ID,
    "OAI-Device-Id": DEVICE_ID,
    "oai-did": DEVICE_ID,
    "OAI-Language": "en-US",
    "originator": "chatgpt.com",
    "Accept": "*/*",
    "Accept-Language": "en-US",
}


def _proxies() -> dict | None:
    if not PROXY_HOST:
        return None
    if PROXY_USER:
        auth = f"{PROXY_USER}:{PROXY_PASS}@"
        url = PROXY_HOST.replace("://", f"://{auth}", 1)
    else:
        url = PROXY_HOST
    return {"http": url, "https": url}


def new_session(impersonate: str = "chrome131") -> requests.Session:
    """建一个带 Chrome TLS 指纹的会话。"""
    return requests.Session(impersonate=impersonate, proxies=_proxies())


# ── sentinel 令牌（纯算，不依赖浏览器）──────────────────────────────────────


def _b64(obj) -> str:
    return base64.b64encode(json.dumps(obj, separators=(",", ":")).encode()).decode()


def _fnv1a32(text: str) -> str:
    """前端 sentinel 用的哈希：FNV-1a 32 位 + 两次雪崩。"""
    h = 2166136261
    for ch in text:
        h ^= ord(ch) & 0xFFFF
        h = (h * 16777619) & 0xFFFFFFFF
    h ^= h >> 16
    h = (h * 2246822507) & 0xFFFFFFFF
    h ^= h >> 13
    h = (h * 3266489909) & 0xFFFFFFFF
    h ^= h >> 16
    return format(h & 0xFFFFFFFF, "08x")


def _js_date() -> str:
    now = datetime.now(TZ)
    return now.strftime("%a %b %d %Y %H:%M:%S GMT+0800") + " (Philippine Standard Time)"


def _fingerprint(attempt: int = 0, elapsed_ms: float = 0.0) -> list:
    """复刻前端 getConfig() 的 25 项指纹数组。"""
    return [
        2340,                     # screen.width + screen.height
        _js_date(),               # String(new Date())
        None,                     # performance.memory?.jsHeapSizeLimit
        attempt,                  # 会被 check() 覆盖
        USER_AGENT,
        "",                       # document.scripts 摘要
        "20260810913b",           # document data-build
        "en-US",                  # navigator.language
        "en-US,en",               # navigator.languages
        elapsed_ms,               # 会被 check() 覆盖
        "hardwareConcurrency-8",
        "",                       # Object.keys(document) 摘要
        "",                       # Object.keys(window) 摘要
        round(time.time() * 1000 % 1_000_000, 3),   # performance.now()
        "sid-" + uuid.uuid4().hex[:10],             # sessionId
        "",
        8,                        # navigator.hardwareConcurrency
        time.time() * 1000,       # performance.timeOrigin
        0, 0, 0, 0, 0, 0, 0,      # window 特征位
    ]


def solve_sentinel(session: requests.Session) -> tuple[str | None, str]:
    """跑 prepare → 解 PoW → finalize，返回令牌与诊断信息。"""
    headers = dict(BASE_HEADERS)
    headers["Content-Type"] = "application/json"

    requirements = "gAAAAAC" + _b64(_fingerprint(1, 0))
    resp = session.post(
        "https://chatgpt.com/backend-api/sentinel/chat-requirements/prepare",
        headers=headers,
        json={"p": requirements},
        timeout=30,
    )
    if resp.status_code != 200:
        return None, f"prepare {resp.status_code} {resp.text[:150]}"

    prep = resp.json()
    pow_cfg = prep.get("proofofwork") or {}
    if not pow_cfg.get("required"):
        return None, "prepare 未返回 proofofwork"

    seed, difficulty = pow_cfg["seed"], pow_cfg["difficulty"]
    answer, tried = None, 0
    started = time.time()
    while tried < 3_000_000:
        encoded = _b64(_fingerprint(tried, (time.time() - started) * 1000))
        if _fnv1a32(seed + encoded)[: len(difficulty)] <= difficulty:
            answer = encoded + "~S"
            break
        tried += 1
    if not answer:
        return None, "PoW 未命中"

    resp = session.post(
        "https://chatgpt.com/backend-api/sentinel/chat-requirements/finalize",
        headers=headers,
        json={
            "prepare_token": prep["prepare_token"],
            "proofofwork": "gAAAAAB" + answer,
            "so": prep.get("so"),
        },
        timeout=30,
    )
    if resp.status_code != 200:
        return None, f"finalize {resp.status_code} {resp.text[:150]}"

    data = resp.json()
    return data.get("token"), f"persona={data.get('persona')} tried={tried}"


# ── 三个业务调用 ──────────────────────────────────────────────────────────


def create_checkout(sentinel_token: str) -> tuple[int, dict, str]:
    """建单，返回 (状态码, 响应, 实际用的 impersonate 版本)。"""
    body = {
        "plan_name": "chatgptplusplan",
        "checkout_source": "chatgpt_web_merged",
        "entry_point": "sidebar_upsell",
        "billing_details": {"country": "PH", "currency": "PHP"},
        "supports_saved_payment_link": True,
        "checkout_ui_mode": "custom",
        "checkout_appearance": "light",
        "cancel_url": "https://chatgpt.com/?cta_tab=personal&highlight_plan=plus#pricing",
        "purchase_attempt_id": str(uuid.uuid4()),
    }
    last_status, last_data, last_version = 0, {}, ""
    for version in IMPERSONATE_VERSIONS:
        session = new_session(version)
        headers = dict(BASE_HEADERS)
        headers.update(
            {
                "Content-Type": "application/json",
                "OpenAI-Sentinel-Token": json.dumps({"p": sentinel_token}),
                "x-openai-checkout-source": "chatgpt_web_merged",
                "x-openai-web-frontend": "codex_webview",
                "OAI-Telemetry": "[1,null]",
                "Referer": "https://chatgpt.com/",
            }
        )
        resp = session.post(
            "https://chatgpt.com/backend-api/payments/checkout",
            headers=headers,
            json=body,
            timeout=60,
        )
        try:
            data = resp.json()
        except Exception:
            data = {"_raw": resp.text[:400]}
        last_status, last_data, last_version = resp.status_code, data, version
        if resp.status_code != 400:
            break
        print(f"  impersonate={version} -> 400（指纹未过），换下一个")
    return last_status, last_data, last_version


def fetch_checkout_meta(session: requests.Session, cs: str) -> tuple[dict | None, str]:
    """取 checkout 元数据（含 publishable_key）。"""
    resp = session.get(
        f"https://chatgpt.com/backend-api/payments/checkout/openai_llc/{cs}",
        headers=BASE_HEADERS,
        timeout=30,
    )
    if resp.status_code != 200:
        return None, f"{resp.status_code} {resp.text[:150]}"
    return resp.json(), "ok"


def confirm_payment(session: requests.Session, cs: str, publishable_key: str) -> tuple[int, str]:
    """用 payment_method_data 直接传卡完成支付（免税地址写在卡上）。"""
    form = {
        "key": publishable_key,
        "payment_method_data[type]": "card",
        "payment_method_data[card][number]": CARD["number"],
        "payment_method_data[card][exp_month]": CARD["exp_month"],
        "payment_method_data[card][exp_year]": CARD["exp_year"],
        "payment_method_data[card][cvc]": CARD["cvc"],
        "payment_method_data[billing_details][name]": BILLING["name"],
        "payment_method_data[billing_details][address][country]": BILLING["country"],
        "payment_method_data[billing_details][address][state]": BILLING["state"],
        "payment_method_data[billing_details][address][postal_code]": BILLING["postal_code"],
        "payment_method_data[billing_details][address][city]": BILLING["city"],
        "payment_method_data[billing_details][address][line1]": BILLING["line1"],
    }
    headers = {
        "Content-Type": "application/x-www-form-urlencoded",
        "Origin": "https://js.stripe.com",
        "Referer": "https://js.stripe.com/",
    }
    resp = session.post(
        f"https://api.stripe.com/v1/payment_pages/{cs}/confirm",
        headers=headers,
        data=form,
        timeout=60,
    )
    return resp.status_code, resp.text[:800]


# ── 诊断 ──────────────────────────────────────────────────────────────────


def classify(status: int, data: dict) -> str:
    """把建单响应翻译成可执行结论。"""
    detail = (data or {}).get("detail")
    code = detail.get("code", "") if isinstance(detail, dict) else ""
    if status == 200:
        return "ok"
    if status == 429 or "rate_limited" in str(code):
        return "rate_limited：限流，等 2–4 小时窗口"
    if status == 400 and "unusual" in str(detail):
        return "fingerprint：TLS 指纹未过，换 curl_cffi 版本或升级 chrome 版本"
    if status == 401:
        return "auth：accessToken 失效，换 session"
    return f"other({status})"


def main() -> int:
    print(f"代理: {'已配置' if PROXY_HOST else '直连'}")

    session = new_session()
    token, info = solve_sentinel(session)
    print(f"sentinel: {info}")
    if not token:
        return 1

    status, data, version = create_checkout(token)
    print(f"checkout: {status} ({version}) -> {classify(status, data)}")
    if status != 200:
        print(json.dumps(data)[:300])
        return 1

    cs = data.get("checkout_session_id") or ""
    url = data.get("url") or ""
    if not cs and url:
        cs = url.split("/")[-1].split("?")[0]
    print(f"cs: {cs}")

    meta, info = fetch_checkout_meta(session, cs)
    print(f"meta: {info}")
    if not meta:
        return 1
    pk = meta.get("publishable_key", "")
    print(f"pk: {pk[:20]}… amount={meta.get('amount_total')} {meta.get('currency', '')}")

    if os.environ.get("CONFIRM", "0") != "1":
        print("未提交（CONFIRM=1 才 confirm）")
        return 0

    status, body = confirm_payment(session, cs, pk)
    print(f"confirm: {status}")
    print(body)
    return 0 if status == 200 else 1


if __name__ == "__main__":
    sys.exit(main())