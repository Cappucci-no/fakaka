-- 卡池相关表初始化（SQLite）
--
-- 正常启动时由 internal/bootstrap/database/migrations.AutoMigrate 自动建表；
-- 本文件用于手工初始化、DDL 审计与只读环境对照，字段顺序与 GORM 定义一致。
-- 密码学约定：number_cipher / cvc_cipher 是 base64(nonce||ciphertext) 的 AES-256-GCM 密文，
-- 密钥来自 PAYLINK_CARD_KEY（32 字节原文 / 64 位 hex / base64）或 PAYLINK_CARD_KEY_FILE。

PRAGMA foreign_keys = ON;

-- 卡池主表
CREATE TABLE IF NOT EXISTS card_pool_cards (
    id                  TEXT     NOT NULL PRIMARY KEY,
    label               TEXT     NOT NULL DEFAULT '',
    brand               TEXT     NOT NULL DEFAULT '',
    bin                 TEXT     NOT NULL DEFAULT '',
    last4               TEXT     NOT NULL DEFAULT '',
    number_cipher       TEXT     NOT NULL,
    number_hash         TEXT     NOT NULL,
    cvc_cipher          TEXT     NOT NULL,
    exp_month           INTEGER  NOT NULL,
    exp_year            INTEGER  NOT NULL,
    holder              TEXT     NOT NULL DEFAULT '',
    billing_country     TEXT     NOT NULL DEFAULT '',
    billing_state       TEXT     NOT NULL DEFAULT '',
    billing_postal_code TEXT     NOT NULL DEFAULT '',
    billing_line1       TEXT     NOT NULL DEFAULT '',
    billing_city        TEXT     NOT NULL DEFAULT '',
    billing_email       TEXT     NOT NULL DEFAULT '',
    status              TEXT     NOT NULL DEFAULT 'active',
    three_ds            TEXT     NOT NULL DEFAULT 'unknown',
    notes               TEXT     NOT NULL DEFAULT '',
    usage_count         INTEGER  NOT NULL DEFAULT 0,
    last_result         TEXT     NOT NULL DEFAULT '',
    last_used_at        DATETIME,
    created_at          DATETIME NOT NULL,
    updated_at          DATETIME NOT NULL
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_card_pool_cards_number_hash ON card_pool_cards (number_hash);
CREATE INDEX IF NOT EXISTS idx_card_pool_cards_status       ON card_pool_cards (status);
CREATE INDEX IF NOT EXISTS idx_card_pool_cards_brand        ON card_pool_cards (brand);
CREATE INDEX IF NOT EXISTS idx_card_pool_cards_bin          ON card_pool_cards (bin);
CREATE INDEX IF NOT EXISTS idx_card_pool_cards_last4        ON card_pool_cards (last4);
CREATE INDEX IF NOT EXISTS idx_card_pool_cards_exp_year     ON card_pool_cards (exp_year);
CREATE INDEX IF NOT EXISTS idx_card_pool_cards_billing_state ON card_pool_cards (billing_state);
CREATE INDEX IF NOT EXISTS idx_card_pool_cards_billing_postal ON card_pool_cards (billing_postal_code);
CREATE INDEX IF NOT EXISTS idx_card_pool_cards_last_used_at ON card_pool_cards (last_used_at);
CREATE INDEX IF NOT EXISTS idx_card_pool_cards_created_at   ON card_pool_cards (created_at);

-- 卡池审计流水（卡片删除后仍保留，故冗余存掩码与备注名）
CREATE TABLE IF NOT EXISTS card_pool_card_events (
    id         INTEGER  NOT NULL PRIMARY KEY AUTOINCREMENT,
    card_id    TEXT     NOT NULL,
    card_mask  TEXT     NOT NULL DEFAULT '',
    card_label TEXT     NOT NULL DEFAULT '',
    action     TEXT     NOT NULL,
    note       TEXT     NOT NULL DEFAULT '',
    created_at DATETIME NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_card_pool_card_events_card_id    ON card_pool_card_events (card_id);
CREATE INDEX IF NOT EXISTS idx_card_pool_card_events_action     ON card_pool_card_events (action);
CREATE INDEX IF NOT EXISTS idx_card_pool_card_events_created_at ON card_pool_card_events (created_at);

-- 自动充值兑换码（只存哈希；明文仅在发码时返回一次）
CREATE TABLE IF NOT EXISTS card_pool_charge_codes (
    id         INTEGER  NOT NULL PRIMARY KEY AUTOINCREMENT,
    code_hash  TEXT     NOT NULL,
    code_cipher TEXT    NOT NULL DEFAULT '',
    code_mask  TEXT     NOT NULL,
    product    TEXT     NOT NULL,
    status     TEXT     NOT NULL DEFAULT 'unused',
    attempts   INTEGER  NOT NULL DEFAULT 0,
    card_ref   TEXT     NOT NULL DEFAULT '',
    reserved_order_id      INTEGER,
    reserved_order_item_id INTEGER,
    note       TEXT     NOT NULL DEFAULT '',
    used_at    DATETIME,
    created_at DATETIME NOT NULL,
    updated_at DATETIME NOT NULL
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_card_pool_charge_codes_code_hash  ON card_pool_charge_codes (code_hash);
CREATE INDEX IF NOT EXISTS idx_card_pool_charge_codes_product   ON card_pool_charge_codes (product);
CREATE INDEX IF NOT EXISTS idx_card_pool_charge_codes_status    ON card_pool_charge_codes (status);
CREATE INDEX IF NOT EXISTS idx_card_pool_charge_codes_created_at ON card_pool_charge_codes (created_at);
CREATE INDEX IF NOT EXISTS idx_card_pool_charge_codes_reserved_order ON card_pool_charge_codes (reserved_order_id);
CREATE INDEX IF NOT EXISTS idx_card_pool_charge_codes_reserved_item  ON card_pool_charge_codes (reserved_order_item_id);

-- 出口代理池：一条代理同一时刻只服务一个直付任务，失败按次数冷却
CREATE TABLE IF NOT EXISTS card_pool_proxies (
    id             INTEGER  NOT NULL PRIMARY KEY AUTOINCREMENT,
    label          TEXT     NOT NULL DEFAULT '',
    scheme         TEXT     NOT NULL DEFAULT 'http',
    host           TEXT     NOT NULL,
    port           INTEGER  NOT NULL,
    username       TEXT     NOT NULL DEFAULT '',
    password_cipher TEXT    NOT NULL DEFAULT '',
    region         TEXT     NOT NULL DEFAULT '',
    status         TEXT     NOT NULL DEFAULT 'active',
    leased_until   DATETIME,
    lease_owner    TEXT     NOT NULL DEFAULT '',
    cooldown_until DATETIME,
    failures       INTEGER  NOT NULL DEFAULT 0,
    last_ok        DATETIME,
    last_used_at   DATETIME,
    notes          TEXT     NOT NULL DEFAULT '',
    created_at     DATETIME NOT NULL,
    updated_at     DATETIME NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_card_pool_proxies_status         ON card_pool_proxies (status);
CREATE INDEX IF NOT EXISTS idx_card_pool_proxies_region         ON card_pool_proxies (region);
CREATE INDEX IF NOT EXISTS idx_card_pool_proxies_leased_until   ON card_pool_proxies (leased_until);
CREATE INDEX IF NOT EXISTS idx_card_pool_proxies_cooldown_until ON card_pool_proxies (cooldown_until);
CREATE INDEX IF NOT EXISTS idx_card_pool_proxies_last_used_at   ON card_pool_proxies (last_used_at);
CREATE INDEX IF NOT EXISTS idx_card_pool_proxies_created_at     ON card_pool_proxies (created_at);
