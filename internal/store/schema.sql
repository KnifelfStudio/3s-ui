-- 面板最新的完整库结构，只用来建新库（store.DB.Init）。老库靠 upgrade/ 里的脚本升上来：改这里必须同时加一份升级脚本，
-- 见 upgrade/README.md。

-- 面板设置：键值形式。值一律存文本，类型转换由使用方负责。
CREATE TABLE IF NOT EXISTS settings (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
) STRICT;

-- 唯一的管理员。CHECK 把表限制为最多一行：面板没有多管理员，也不会有。
-- totp_secret 非空而 totp_enabled = 0 表示"已生成、尚未用验证码确认"，此时登录不受影响；
-- 密钥必须能还原出来才能算验证码，所以只能明文（base32）存放，无法像密码那样存哈希。
-- totp_last_step 是最近一次被接受的 30 秒时间步：不大于它的验证码一律拒绝（防重放）。
CREATE TABLE IF NOT EXISTS admin (
    id             INTEGER PRIMARY KEY CHECK (id = 1),
    username       TEXT    NOT NULL,
    password_hash  TEXT    NOT NULL,
    totp_secret    TEXT    NOT NULL DEFAULT '',
    totp_enabled   INTEGER NOT NULL DEFAULT 0 CHECK (totp_enabled IN (0, 1)),
    totp_last_step INTEGER NOT NULL DEFAULT 0
) STRICT;

-- 登录会话。id_hash 是 cookie 令牌的 SHA-256，库泄露时拿不到可用的令牌。
-- 时间为 Unix 秒；expires_at 是当前到期时间，会随使用顺延。
CREATE TABLE IF NOT EXISTS sessions (
    id_hash    TEXT PRIMARY KEY,
    created_at INTEGER NOT NULL,
    expires_at INTEGER NOT NULL
) STRICT;

-- API Token。库里只有令牌的 SHA-256（泄露的库拿不到可用的令牌）和用于在列表里辨认的末 4 位。
-- AUTOINCREMENT：撤销后 id 不会被新令牌复用，避免过期的页面或脚本按旧 id 误撤销新令牌。
-- 时间为 Unix 秒；last_used_at 为 NULL 表示从未使用。
CREATE TABLE IF NOT EXISTS api_tokens (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    token_hash   TEXT    NOT NULL UNIQUE,
    hint         TEXT    NOT NULL,
    note         TEXT    NOT NULL,
    created_at   INTEGER NOT NULL,
    last_used_at INTEGER
) STRICT;

-- 入站。listener / tls / transport / options 是各自一列 JSON（结构见 internal/inbound），读写都经过 Go 类型，
-- 不在 SQL 里查询它们的内部字段。
-- name 与 port 全局唯一：端口按数字去重，不区分 TCP/UDP，这样"端口冲突"只有一种含义；
-- 停用的入站同样占着端口，重新启用时不会撞上别的入站。
-- AUTOINCREMENT：id 会进 sing-box 的 tag 和后续的用户凭据，删除后不复用，避免旧数据指向新入站。
-- node_address 是该入站自己的节点地址（分享链接与订阅里的服务器），空串表示沿用设置里的全局地址。
-- created_at 为 Unix 秒。
CREATE TABLE IF NOT EXISTS inbounds (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    name         TEXT    NOT NULL UNIQUE,
    protocol     TEXT    NOT NULL CHECK (protocol IN ('vless', 'vmess', 'trojan', 'hysteria2', 'tuic', 'anytls', 'naive', 'snell')),
    port         INTEGER NOT NULL UNIQUE CHECK (port BETWEEN 1 AND 65535),
    enabled      INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    node_address TEXT    NOT NULL DEFAULT '',
    listener     TEXT    NOT NULL,
    tls          TEXT    NOT NULL,
    transport    TEXT    NOT NULL,
    options      TEXT    NOT NULL,
    created_at   INTEGER NOT NULL
) STRICT;

-- 用户：使用代理的人（不是面板管理员）。
-- quota_bytes 为 0 表示不限流量；expires_at 为 NULL 表示永不过期，Unix 秒；reset_day 为 0 表示不重置，
-- 1–31 是每月重置流量的日子（日子大于当月天数时按月末算）。
-- suspended 是"为什么暂停这个用户"：'' 正常，'quota' 本周期流量用尽，'expired' 已到期。
-- 它和管理员的启用开关（enabled）是两回事：enabled 是管理员的意愿，suspended 由配额判定算出并随条件变化自动恢复，
-- 否则重置日到了无从分辨"该自动恢复"还是"管理员停的"。生成配置时两者都要放行（见 Users.ActiveBindings）。
-- sub_token 是订阅链接里的令牌。订阅链接要把它原样展示给管理员，所以只能明文存放，无法像 API Token 那样存哈希。
-- AUTOINCREMENT：id 是流量统计与路由规则引用用户的键，删除后不复用。name 原样作为 sing-box 里的用户名（字符限制见 user.normalize）。
CREATE TABLE IF NOT EXISTS users (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    name        TEXT    NOT NULL UNIQUE,
    enabled     INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    suspended   TEXT    NOT NULL DEFAULT '' CHECK (suspended IN ('', 'quota', 'expired')),
    quota_bytes INTEGER NOT NULL DEFAULT 0 CHECK (quota_bytes >= 0),
    expires_at  INTEGER,
    reset_day   INTEGER NOT NULL DEFAULT 0 CHECK (reset_day BETWEEN 0 AND 31),
    sub_token   TEXT    NOT NULL UNIQUE,
    created_at  INTEGER NOT NULL
) STRICT;

-- 用户在某个入站下的凭据。各协议用到的字段不同（VLESS/VMess 用 uuid，Trojan 等用 password，TUIC 两个都用），
-- 不用的留空串。用户或入站被删除时绑定随之消失，配置下一次生成时自然不再包含。
CREATE TABLE IF NOT EXISTS user_inbounds (
    user_id    INTEGER NOT NULL REFERENCES users(id)    ON DELETE CASCADE,
    inbound_id INTEGER NOT NULL REFERENCES inbounds(id) ON DELETE CASCADE,
    uuid       TEXT    NOT NULL DEFAULT '',
    password   TEXT    NOT NULL DEFAULT '',
    PRIMARY KEY (user_id, inbound_id)
) STRICT, WITHOUT ROWID;

-- 删除入站时按 inbound_id 级联；主键只覆盖以 user_id 开头的查询。
CREATE INDEX IF NOT EXISTS user_inbounds_inbound ON user_inbounds (inbound_id);

-- 用户流量。两份都由采集器按增量累加：
--   traffic_totals 是"当前周期"的总量，配额判定读它，重置日到了清零；每个用户一行。
--     reset_at 是这份累计的起点：行首次创建的时间，或最近一次重置的时间。
--   traffic_daily  是按天的汇总，给图表用，不随重置清零。
-- 用户删除时记录随之消失（级联）；日期是采集器所在时区的 YYYY-MM-DD。
CREATE TABLE IF NOT EXISTS traffic_totals (
    user_id    INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    up_bytes   INTEGER NOT NULL DEFAULT 0 CHECK (up_bytes >= 0),
    down_bytes INTEGER NOT NULL DEFAULT 0 CHECK (down_bytes >= 0),
    reset_at   INTEGER NOT NULL DEFAULT 0,
    updated_at INTEGER NOT NULL
) STRICT;

CREATE TABLE IF NOT EXISTS traffic_daily (
    user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    day        TEXT    NOT NULL,
    up_bytes   INTEGER NOT NULL DEFAULT 0 CHECK (up_bytes >= 0),
    down_bytes INTEGER NOT NULL DEFAULT 0 CHECK (down_bytes >= 0),
    PRIMARY KEY (user_id, day)
) STRICT, WITHOUT ROWID;

-- 由 certmagic 托管的证书，或管理员上传的自定义证书。证书与私钥文件本身在数据目录的 certs/ 下，
-- 这里只记域名、状态与最近一次结果，cert_file / key_file 是文件的绝对路径（空串表示还没有）。
-- source 是证书从哪来：'acme'（certmagic 申请与续签）或 'custom'（管理员上传，面板不续签）。
-- names 是证书覆盖的全部域名（规范化后、按证书里的顺序，空格分隔：域名的字符集里没有空格），domain 是上传时的第一个、
-- 替换不改它；ACME 证书只有 domain 一个。
-- challenge 是 'http-01' 或 'dns-01'，dns_provider 是 dns-01 用的提供商 id（http-01 时为空串）；
-- 两者只对 acme 有意义：custom 记录里是列的缺省值，由 store 读出时清空。
-- ACME 邮箱、CA 等设置存在 settings 表的 cert.acme（一个 JSON，整体读写）；DNS 提供商的凭据加密后存在
-- settings 表的 cert.dns.<提供商 id>（见 cert.DNSCredentialKey）。
-- AUTOINCREMENT：删掉的 id 不复用，免得入站绑定证书时指向旧证书的记录悄悄指到新证书上。
-- 时间为 Unix 秒，0 表示没有（not_after 为 0 即还没签发过；last_result_at 为 0 即没有过结果）。
CREATE TABLE IF NOT EXISTS certs (
    id             INTEGER PRIMARY KEY AUTOINCREMENT,
    domain         TEXT    NOT NULL UNIQUE,
    names          TEXT    NOT NULL DEFAULT '',
    source         TEXT    NOT NULL DEFAULT 'acme' CHECK (source IN ('acme', 'custom')),
    challenge      TEXT    NOT NULL DEFAULT 'http-01' CHECK (challenge IN ('http-01', 'dns-01')),
    dns_provider   TEXT    NOT NULL DEFAULT '',
    status         TEXT    NOT NULL CHECK (status IN ('pending', 'issuing', 'issued', 'failed')),
    not_after      INTEGER NOT NULL DEFAULT 0,
    cert_file      TEXT    NOT NULL DEFAULT '',
    key_file       TEXT    NOT NULL DEFAULT '',
    last_result    TEXT    NOT NULL DEFAULT '' CHECK (last_result IN ('', 'ok', 'error')),
    last_error     TEXT    NOT NULL DEFAULT '',
    last_result_at INTEGER NOT NULL DEFAULT 0,
    created_at     INTEGER NOT NULL
) STRICT;

-- 出站。options 是一列 JSON（结构见 internal/route 的 Options），读写都经过 Go 类型。
-- tag 就是出站在 sing-box 里的标签，也是分组成员、detour 引用它的名字，全局唯一；内置的 direct 不在表里。
-- type 没有 CHECK：类型的规则在 route.Normalize，加类型不必为放宽约束重建整张表。
-- sealed_key 是 WireGuard 出站的私钥：它是凭据，不放进 options 那列 JSON（options 同时是 API 的形状）；
-- 这里是 secret.Box 加密后的 base64（aad 绑定用途，主密钥是数据目录里的 secret.key，备份要连它一起带走），
-- 其他类型是空串。
-- created_at 为 Unix 秒。
CREATE TABLE IF NOT EXISTS outbounds (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    tag        TEXT    NOT NULL UNIQUE,
    type       TEXT    NOT NULL,
    options    TEXT    NOT NULL,
    sealed_key TEXT    NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL
) STRICT;

-- 服务端路由规则。规则自上而下匹配，position 是顺序（升序；删除留下的空位无妨，重排时整体改写）。
-- match 是一列 JSON（结构见 internal/route 的 Match），读写都经过 Go 类型；它引用的入站（id）与 outbound 引用的出站（tag）
-- 没有外键：入站与出站被引用时不能删除，由 route 与 inbound 在写事务里检查。
-- action 没有 CHECK：动作的规则在 route.NormalizeRule，加动作不必重建整张表。兜底出站是 settings 的 route.final。
-- created_at 为 Unix 秒。
CREATE TABLE IF NOT EXISTS route_rules (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    position   INTEGER NOT NULL,
    name       TEXT    NOT NULL,
    enabled    INTEGER NOT NULL CHECK (enabled IN (0, 1)),
    match      TEXT    NOT NULL,
    action     TEXT    NOT NULL,
    outbound   TEXT    NOT NULL,
    created_at INTEGER NOT NULL
) STRICT;

-- sing-box 服务端的 DNS。结构同 outbounds 与 route_rules：options、match 是 JSON 列（结构见 internal/route 的
-- DNSOptions、Match），type、action 没有 CHECK（规则在 route.NormalizeDNSServer/NormalizeDNSRule）。
-- dns_servers.tag 是 sing-box 里的服务器标签，规则、兜底与 domain_resolver 按它引用，全局唯一；内置的 local、fakeip 不在表里。
-- 引用（detour 的出站 tag、domain_resolver 与 dns_rules.server 的服务器 tag）没有外键：被引用时不能删、不能改名，
-- 由 route 在写事务里检查。全局设置（兜底、策略、FakeIP）是 settings 的 dns.settings。created_at 为 Unix 秒。
CREATE TABLE IF NOT EXISTS dns_servers (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    tag        TEXT    NOT NULL UNIQUE,
    type       TEXT    NOT NULL,
    options    TEXT    NOT NULL,
    created_at INTEGER NOT NULL
) STRICT;

CREATE TABLE IF NOT EXISTS dns_rules (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    position   INTEGER NOT NULL,
    name       TEXT    NOT NULL,
    enabled    INTEGER NOT NULL CHECK (enabled IN (0, 1)),
    match      TEXT    NOT NULL,
    action     TEXT    NOT NULL,
    server     TEXT    NOT NULL,
    created_at INTEGER NOT NULL
) STRICT;

-- 订阅的分流表（设置里「订阅规则管理」），自上而下第一条命中的生效；自定义规则不在这里，永远排在它前面。
-- type 是 RULE-SET（value 是 Loyalsoldier 规则集名）、DOMAIN、GEOIP、MATCH（value 为空）；target 是 proxy/direct/reject，
-- 都没有 CHECK，规则在 internal/rules 里校验。表里恰有一行 MATCH 且在最后，由 rules.Service 保证。position 在重排时整体改写。
-- 下面的默认行与 rules.Table() 一致（TestSubRulesSeedMatchesTable 盯着），"恢复默认"也以 Table() 为准。
CREATE TABLE IF NOT EXISTS sub_rules (
    id       INTEGER PRIMARY KEY AUTOINCREMENT,
    position INTEGER NOT NULL,
    type     TEXT    NOT NULL,
    value    TEXT    NOT NULL,
    target   TEXT    NOT NULL,
    enabled  INTEGER NOT NULL CHECK (enabled IN (0, 1)),
    UNIQUE (type, value)
) STRICT;

INSERT INTO sub_rules (position, type, value, target, enabled) VALUES
    (1, 'RULE-SET', 'applications', 'direct', 1),
    (2, 'DOMAIN', 'clash.razord.top', 'direct', 1),
    (3, 'DOMAIN', 'yacd.haishan.me', 'direct', 1),
    (4, 'RULE-SET', 'private', 'direct', 1),
    (5, 'RULE-SET', 'reject', 'reject', 1),
    (6, 'RULE-SET', 'icloud', 'direct', 1),
    (7, 'RULE-SET', 'apple', 'direct', 1),
    (8, 'RULE-SET', 'google', 'proxy', 1),
    (9, 'RULE-SET', 'proxy', 'proxy', 1),
    (10, 'RULE-SET', 'direct', 'direct', 1),
    (11, 'RULE-SET', 'lancidr', 'direct', 1),
    (12, 'RULE-SET', 'cncidr', 'direct', 1),
    (13, 'RULE-SET', 'telegramcidr', 'proxy', 1),
    (14, 'GEOIP', 'LAN', 'direct', 1),
    (15, 'GEOIP', 'CN', 'direct', 1),
    (16, 'MATCH', '', 'proxy', 1);
