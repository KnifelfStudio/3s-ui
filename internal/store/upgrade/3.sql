-- 订阅规则管理：订阅的分流表从写死的 rules.Table() 改为库里的 sub_rules，默认行与 Table() 一致。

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
