-- 补上 v1.0.1 之后的两处变化。版本 1 有两种库：v1.0.1 及更早建的（没有 sub_rules、设置里还有旧键），
-- 和之后直接按新结构建的（已有 sub_rules、旧键已不存在）。两者的 user_version 都是 1，所以本脚本必须幂等。

-- 面板地址设置改版：「面板对外地址」拆成面板基础域名（panel.domain）与面板端口（panel.port，缺省 9527 不必迁移），
-- 面板 HTTPS 不再有独立端口与手选证书（证书按基础域名现找），PROXY protocol 只留环境变量，核心路径不再是设置项。

-- 基础域名取旧面板对外地址的主机：去掉协议与端口（IPv6 字面量保留方括号里的部分，不带括号）。
INSERT OR REPLACE INTO settings (key, value)
SELECT 'panel.domain',
       CASE
           WHEN rest LIKE '[%' THEN substr(rest, 2, instr(rest, ']') - 2)
           WHEN instr(rest, ':') > 0 THEN substr(rest, 1, instr(rest, ':') - 1)
           ELSE rest
       END
FROM (SELECT lower(substr(value, instr(value, '://') + 3)) AS rest FROM settings WHERE key = 'panel.public_url' AND instr(value, '://') > 0)
WHERE rest <> '';

-- 没有旧面板对外地址、但开过面板 HTTPS 的：取它选用的证书的域名（泛域名没法当作访问用的域名，跳过）。
INSERT OR IGNORE INTO settings (key, value)
SELECT 'panel.domain', c.domain
FROM certs c
WHERE c.id = (SELECT CAST(value AS INTEGER) FROM settings WHERE key = 'panel.https_cert')
  AND c.domain NOT LIKE '*%';

DELETE FROM settings WHERE key IN ('panel.public_url', 'panel.https_cert', 'panel.https_port', 'panel.proxy_protocol', 'core.binary_path');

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

INSERT INTO sub_rules (position, type, value, target, enabled)
SELECT * FROM (VALUES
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
    (16, 'MATCH', '', 'proxy', 1))
WHERE NOT EXISTS (SELECT 1 FROM sub_rules);
