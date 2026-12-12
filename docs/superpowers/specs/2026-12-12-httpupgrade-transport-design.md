# HTTPUpgrade 传输（入站传输补全 第 1 轮）

## 背景与目的

VLESS / VMess / Trojan 入站的传输层目前只有 TCP、WebSocket、gRPC。HTTPUpgrade 是 sing-box 自带的传输：握手阶段是一次 HTTP Upgrade，之后就是裸流，没有 WebSocket 的帧开销，同样能经 CDN（Cloudflare 支持）。补上它是"入站传输与多路复用补全"的第 1 轮（共三轮：① HTTPUpgrade ② multiplex ③ Trojan fallback 与 AnyTLS padding_scheme）。

## 目标

- 三个协议的入站可选 HTTPUpgrade，配置路径与 Host，缺省路径随机生成（同 ws）。
- 分享链接、Clash Meta 订阅、sing-box 订阅都带上对应参数，客户端拿到即可用。
- 体检的 Cloudflare 套壳判定认它（和 ws 一样能过）。

## 非目标

- h2（`http`）与 QUIC 传输：gRPC 已覆盖 HTTP/2，QUIC 传输 Clash Meta 不支持。
- ws 的 early data、自定义 headers：留给以后。
- 不做库表升级：`transport` 是 JSON 列，`path`/`host` 两个字段原样复用。

## 做法（各层各一处）

| 层 | 改动 |
|---|---|
| `inbound` | 新增 `TransportHTTPUpgrade = "httpupgrade"`，加入三个协议的 `transports`；`normalizeTransport` 与 ws 同一套：缺省随机路径、校验 `pathRe` 与 Host；与 Reality 互斥（同 ws，报错信息改成"websocket 与 httpupgrade 不能用 Reality"） |
| `core.renderTransport` | `{"type":"httpupgrade","path":…,"host":…}`。注意 sing-box 里 Host 是独立字段，不是 ws 那样放进 `headers` |
| `share` | VLESS/Trojan 链接 `type=httpupgrade&path=&host=`；VMess 的 JSON `net:"httpupgrade"` |
| `subscription` | sing-box：同服务端结构。Clash：`network: ws` 加 `ws-opts.v2ray-http-upgrade: true`（mihomo 的写法，实现时对照其文档/源码核对） |
| `diag/cdn.go` | `cdn_transport` 的放行条件从"只有 ws"改成"ws 或 httpupgrade"；`cdn_transport` 的修复文案提一下 HTTPUpgrade |
| 前端 | `TransportType`、`TRANSPORT_LABELS`、表单里 ws 的路径/Host 两个输入对 httpupgrade 也显示（复用 `wsPath`/`wsHost`），中英文案 |
| 文档 | `openapi.yaml` 的 `enum` 与说明、`docs/guide.md` 传输一行、`docs/architecture.md` 若提到传输则同步 |

## 测试

表驱动，跟着现有 ws 用例走：`spec_test`（缺省路径、非法路径、Reality 互斥、QUIC 协议拒绝）、`core` 渲染、`share` 链接、两种订阅、`diag` 的 cdn 判定；前端 `inbounds.test.ts` 表单往返。

## 待实现时确认

- Clash 里 HTTPUpgrade 的精确字段名（`v2ray-http-upgrade`，是否还要 `v2ray-http-upgrade-fast-open`）。
- v2rayN/Shadowrocket 对 `type=httpupgrade` 的支持是共识写法，但分享链接没有标准，以主流客户端为准。
