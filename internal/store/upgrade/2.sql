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
