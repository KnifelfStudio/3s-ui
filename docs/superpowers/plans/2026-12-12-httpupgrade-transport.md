# HTTPUpgrade 传输 Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** VLESS / VMess / Trojan 入站可选 HTTPUpgrade 传输，分享链接、两种订阅与体检同步认它。

**Architecture:** 新增传输类型 `httpupgrade`，复用 `Transport.Path` / `Transport.Host`，沿用 ws 的校验（缺省随机路径、与 Reality 互斥）。每层在现有 ws 的 `switch` 里加一支。`transport` 是 JSON 列，不升级库表。

**Tech Stack:** Go（表驱动测试）、Vue 3 + TypeScript（vitest）。

**Spec:** `docs/superpowers/specs/2026-12-12-httpupgrade-transport-design.md`

## Global Constraints

- 传输的类型名是 `httpupgrade`（sing-box、分享链接、vmess JSON 的 `net` 同名）。
- 服务端与订阅里 sing-box 的结构是 `{"type":"httpupgrade","path":…,"host":…}`：Host 是独立字段，**不放进 `headers`**（与 ws 不同）；`host` 为空时省略。
- 不写 `insecure`/`skip-cert-verify`；不改库表；没用到时生成的 `config.json` 逐字节不变。
- 界面文案经 `t()`，中英两份都加；`go vet`、`gofmt`、`make test` 必须通过。
- 改了 API 的枚举要同步 `internal/httpapi/openapi.yaml`。

## Review Focus

- Reality 加 httpupgrade：保存被拒（与 ws 同）。
- 既有 ws 入站的配置、链接、订阅逐字节不变（现有 ws 用例不改一个字）。
- `host` 为空：服务端、sing-box 订阅、Clash、链接都不写 host 字段。
- 编辑入站把传输从 httpupgrade 切到 grpc：残留的 `path`/`host` 被清掉。
- Cloudflare 体检：httpupgrade 走 ws 同一条放行路径，端口检查照旧。

---

### Task 1: inbound 模型与服务端渲染

**Files:**
- Modify: `internal/inbound/model.go`（常量，约 46 行）、`internal/inbound/spec.go`（三协议的 `transports`，`normalizeTransport`）
- Modify: `internal/core/inbounds.go`（`renderTransport`）
- Test: `internal/inbound/spec_test.go`、`internal/core/inbounds_test.go`

**Interfaces:**
- Produces: `inbound.TransportHTTPUpgrade TransportType = "httpupgrade"`；入站能存 `Transport{Type: TransportHTTPUpgrade, Path, Host}`；`core.renderTransport` 对它返回 `{"type":"httpupgrade","path":p}`，Host 非空时加 `"host":h`。

- [ ] **Step 1: 写失败的测试**
  - `spec_test.go` 加三例（沿用 ws 用例的写法）：`"vless TLS over httpupgrade gets a random path"`（`withCert(Inbound{... Transport{Type: TransportHTTPUpgrade}})`，期望 `Path` 以 `/` 开头）；`"reality does not run over httpupgrade"`（报错）；`"httpupgrade path must start with a slash"`（`Path: "x"` 报错）。再加一例：`Hysteria2` 带 httpupgrade 报错（同 142 行 ws 的用例）。
  - `spec_test.go` 加一例：transport 从 httpupgrade 改为 grpc 后，`Path`、`Host` 为空。
  - `core/inbounds_test.go`：在 241 行附近的渲染表里加 `Transport{Type: TransportHTTPUpgrade, Path: "/p", Host: "h.example.com"}` → `"transport": {"type":"httpupgrade","path":"/p","host":"h.example.com"}`；再加 Host 为空的一例，期望没有 `host` 键；在 89 行附近的 `check` 用例表里加 `"vless tls httpupgrade"` 与 `"trojan tls httpupgrade"`（让 `sing-box check` 的测试也过一遍）。

- [ ] **Step 2: 运行确认失败：** `go test ./internal/inbound ./internal/core -run 'Transport|Inbound' -v`，期望编译失败（常量不存在）。

- [ ] **Step 3: 实现**
  - `model.go` 加常量 `TransportHTTPUpgrade TransportType = "httpupgrade"`。
  - `spec.go`：VLESS、VMess、Trojan 的 `transports` 末尾加它；`normalizeTransport` 里 Reality 互斥判断改成 ws 与 httpupgrade 都拒绝，报错 `"reality cannot be used with websocket or httpupgrade, choose tcp or grpc"`；`case TransportWS:` 改为 `case TransportWS, TransportHTTPUpgrade:`，校验报错里的 "websocket" 保持不变即可（路径校验同一套）。
  - `core/inbounds.go` 的 `renderTransport` 加 `case inbound.TransportHTTPUpgrade`。

- [ ] **Step 4: 运行确认通过：** 同 Step 2 的命令，PASS；再跑 `go test ./internal/core -run Real` 确认真实 `sing-box check` 接受该配置（没装核心时该测试自行跳过，按现有行为）。

- [ ] **Step 5: Commit**（与后续任务合并为一个 commit 也可，见末尾）。

### Task 2: 分享链接与两种订阅

**Files:**
- Modify: `internal/share/link.go`（`transportQuery`、VMess 的 `switch in.Transport.Type`）
- Modify: `internal/subscription/singbox.go`（`singBoxTransport`）、`internal/subscription/clash.go`（`clashWS` 结构与 `clashTransport`）
- Test: `internal/share/link_test.go`、`internal/subscription/singbox_test.go`、`internal/subscription/clash_test.go`

**Interfaces:**
- Consumes: Task 1 的 `inbound.TransportHTTPUpgrade`。
- Produces: VLESS/Trojan 链接带 `type=httpupgrade&path=…`（`host` 非空才写）；VMess JSON `net:"httpupgrade"`，`host`、`path`；sing-box 订阅 `{"type":"httpupgrade","path":…,"host":…}`；Clash `network: ws` 加 `ws-opts: {path, headers: {Host}, v2ray-http-upgrade: true}`。

- [ ] **Step 1: 写失败的测试**，各沿用 ws 用例的形状：`link_test.go`（VLESS 的查询参数表与 VMess 的 JSON 表各一例，Host 有、无各一）、`singbox_test.go`（`vless tls over httpupgrade with a host`，期望里 `host` 是顶层键、没有 `headers`）、`clash_test.go`（期望 `network: ws` 与 `v2ray-http-upgrade: true`）。

- [ ] **Step 2: 运行确认失败：** `go test ./internal/share ./internal/subscription -v`。

- [ ] **Step 3: 实现**
  - `share/link.go`：`transportQuery` 与 VMess 各加一支。
  - `subscription/singbox.go`：`singBoxTransport` 加一支，`host` 非空才写。
  - `subscription/clash.go`：`clashWS` 加 `HTTPUpgrade bool \`yaml:"v2ray-http-upgrade,omitempty"\``；`clashTransport` 加一支，`px.Network = "ws"`。**对照 mihomo 的文档确认字段名**（设计文档的待确认项）；确认不了就停下来问。

- [ ] **Step 4: 运行确认通过：** 同 Step 2。

### Task 3: 体检、API 文档与使用指南

**Files:**
- Modify: `internal/diag/cdn.go`（69-71 行）
- Modify: `internal/httpapi/openapi.yaml`（`enum: [tcp, ws, grpc]` 两处，`path`/`host` 的描述）
- Modify: `docs/guide.md`（入站「传输」一行）；`docs/architecture.md` 若提到传输再同步
- Modify: `web/src/locales/zh-CN/diag.ts`、`web/src/locales/en/diag.ts`（`cdn_transport` 的 fix 文案）
- Test: `internal/diag/cdn_test.go`

**Interfaces:**
- Consumes: Task 1 的常量。

- [ ] **Step 1: 写失败的测试：** `cdn_test.go` 在 ws 的用例旁加 httpupgrade：443 端口、证书 TLS 时 `cdn_ok`（带 `cdn_ssl_mode` 警告，同 ws）；非允许端口时 `cdn_port`。

- [ ] **Step 2: 运行确认失败：** `go test ./internal/diag -run Cdn -v`。

- [ ] **Step 3: 实现：** `cdn.go` 的条件改成 `in.Transport.Type != inbound.TransportWS && in.Transport.Type != inbound.TransportHTTPUpgrade`；`cdn_transport`、`cdn_protocol`、`cdn_reality` 的修复文案里"WebSocket"后补"或 HTTPUpgrade"（中英）；`openapi.yaml` 的枚举与描述（`path`/`host` 注明 ws 与 httpupgrade 共用）；`guide.md` 的传输行改为"TCP、WebSocket（路径、Host）、HTTPUpgrade（路径、Host）、gRPC（服务名）"。

- [ ] **Step 4: 运行确认通过：** `go test ./internal/diag ./internal/httpapi -v`（`httpapi` 有 openapi 一致性测试）。

### Task 4: 前端表单

**Files:**
- Modify: `web/src/api/inbounds.ts`（`TransportType`）、`web/src/utils/inbounds.ts`（`TRANSPORT_LABELS`，约 321 行的 `d.transport === 'ws'` 分支）
- Modify: `web/src/components/InboundDialog.vue`（116、148 行的 Reality 互斥判断；361 行的路径/Host 输入）
- Modify: `web/src/locales/zh-CN/inbounds.ts`、`web/src/locales/en/inbounds.ts`（`wsPath`/`wsHost` 的提示若写死"WebSocket"则改成通用）
- Test: `web/src/utils/inbounds.test.ts`、`web/src/components/InboundDialog.test.ts`

**Interfaces:**
- Consumes: 后端目录里 `transports` 含 `'httpupgrade'` 时界面才出现该选项（目录来自 `/catalog`，无需前端另列）。

- [ ] **Step 1: 写失败的测试：** `inbounds.test.ts`：草稿转请求时 `transport === 'httpupgrade'` 带出 `path`、`host`，不带 `service_name`；从入站还原草稿时 `wsPath`/`wsHost` 被填上。`InboundDialog.test.ts`：目录里给 vless 加 `'httpupgrade'`，选它后出现路径与 Host 输入；切到 Reality 时被还原成 tcp（同 ws 的现有用例）。

- [ ] **Step 2: 运行确认失败：** `cd web && npx vitest run src/utils/inbounds.test.ts src/components/InboundDialog.test.ts`。

- [ ] **Step 3: 实现：** `TransportType` 加 `'httpupgrade'`；`TRANSPORT_LABELS` 加 `httpupgrade: 'HTTPUpgrade'`；`utils/inbounds.ts` 的分支改为 `d.transport === 'ws' || d.transport === 'httpupgrade'`；`InboundDialog.vue` 里三处 `=== 'ws'` 都扩成"ws 或 httpupgrade"（可抽一个本地 `usesPathHost(tr)`，三处共用）。

- [ ] **Step 4: 运行确认通过：** 同 Step 2；再 `make test` 全量（gofmt、vet、go test、类型检查、vitest，含 `hardcoded.test.ts`）。

- [ ] **Step 5: Commit**（一个 commit 即可，信息 `feat: 入站支持 HTTPUpgrade 传输`；含设计与计划文档）。

---

## Self-Review

- 设计文档的每一行都有任务：inbound/core（1）、share/subscription（2）、diag/openapi/guide（3）、前端（4）。
- 类型名全程是 `TransportHTTPUpgrade` / `'httpupgrade'`。
- 待确认项（Clash 字段名）已写进 Task 2 Step 3，确认不了就停。
