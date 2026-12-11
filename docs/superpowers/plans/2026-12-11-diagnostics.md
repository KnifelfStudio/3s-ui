# 体检与跳转链接 Implementation Plan（诊断助手第一步）

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 顶栏打开诊断面板，一键检查面板与各启用入站的解析、证书、Cloudflare 套壳、端口监听与实际连通，每条结果可点击直达修改处。

**Architecture:** 新包 `internal/diag` 只做判定，经 `Source`/`Net`/`Prober` 三个小接口取数据，由 `app` 装配。后端返回原因码加参数，文字全在前端 locales。链接目标是前后端共用的一份固定清单。

**Tech Stack:** Go 标准库、现有 sing-box 核心（`tools fetch`）、Vue 3 + shadcn-vue。不加任何新依赖。

**Spec:** `docs/superpowers/specs/2026-12-11-agent-diagnostics-design.md`（AI 对话与记忆是后两份计划，本计划不做）

## Global Constraints

- 分层：`httpapi` 只做协议转换；`diag` 不引用 `store`、`core`、`subscription`、`health`、`panelhttps`
- 不改表结构，不改生成的 `config.json`
- 凭据与私钥不进响应、日志、错误信息
- 端点用 `requireSession`，同步 `internal/httpapi/openapi.yaml`
- 界面文案经 `t()`，中英两份；颜色只用 Tailwind 令牌，状态色经 `utils/tone.ts`
- `components/ui/` 不手改
- Cloudflare HTTPS 端口 `2053/2083/2087/2096/8443`；HTTP 端口 `8080/8880/2052/2082/2086/2095`
- 连通测试地址 `https://www.gstatic.com/generate_204`
- 提交信息用中文，`feat:`/`test:`/`docs:` 前缀；在分支 `feat/agent-diagnostics` 上

## Review Focus

1. 域名在服务器上被 `/etc/hosts` 解析到回环（Debian 常见）：应说"无法判断"，不能说指向别处（Task 2）
2. 查不到本机公网地址（云主机 NAT 且访问 Cloudflare 失败）：应说"无法判断"，不能误报（Task 2）
3. A 记录指向本机、AAAA 指向别处：应警告，不能算通过（Task 2）
4. Hysteria2 开了端口跳跃：本机发出的包不经 nft prerouting，连通测试必须走监听端口，否则必然误报失败（Task 4）
5. 点链接时入站已删除、或编辑弹窗正开着：前者提示不存在，后者不能覆盖未保存的内容（Task 6）

## 原因码（Task 1、2、7 共用）

链接列：`edit:<页>` = `{target:"edit-inbound", id, tab:<页>}`。"节点地址链接" = 入站填了自己的节点地址时 `edit:basic`，否则 `settings-general`。

| code | status | params | 链接 | 中文文案（改法在 → 后） |
|---|---|---|---|---|
| dns_local | ok | host | | {host} 指向本机 |
| dns_cloudflare | ok | host | | {host} 经过 Cloudflare 代理 |
| dns_other | warn | host, ips | 节点地址链接 | {host} 有地址不指向本机：{ips} → 核对 DNS 记录；用中转或前置时可忽略 |
| dns_unresolved | fail | host, error | 节点地址链接 | {host} 解析失败：{error} → 到 DNS 服务商添加记录 |
| dns_loopback | skip | host | | {host} 在本机被解析到回环地址（多半是 /etc/hosts），无法判断 |
| dns_local_unknown | skip | host, ips | | 查不到本机公网地址，无法判断 {host}（{ips}）是否指向本机 |
| dns_no_address | fail | | settings-general | 没有节点地址 → 填写节点地址 |
| cdn_ok | ok | port | | 协议与端口可以经过 Cloudflare |
| cdn_protocol | fail | protocol | edit:basic | {protocol} 无法经过 Cloudflare → 改用 VLESS/VMess/Trojan 加 WebSocket，或关闭该记录的橙云 |
| cdn_reality | fail | | edit:security | Reality 无法经过 Cloudflare → 关闭橙云，或改用 TLS 加 WebSocket |
| cdn_transport | fail | | edit:transport | 裸 TCP 无法经过 Cloudflare → 把传输改为 WebSocket |
| cdn_grpc | fail | | edit:transport | Cloudflare 只代理 443 上的 gRPC，而入站不能用 443 → 把传输改为 WebSocket；已配回源端口改写可忽略 |
| cdn_port | fail | port, allowed | edit:basic | Cloudflare 不代理端口 {port} → 改用 {allowed} |
| cdn_ssl_mode | warn | | | 面板读不到 Cloudflare 的设置 → 确认 SSL/TLS 模式是"完全（严格）" |
| cdn_http01 | warn | | certs | 域名开了橙云，HTTP-01 续签可能失败 → 改用 DNS-01 |
| cert_ok | ok | days | | 证书有效，剩 {days} 天 |
| cert_expiring | warn | days | certs | 证书只剩 {days} 天 → 续签或更换 |
| cert_expired | fail | | certs | 证书已过期 → 续签或更换 |
| cert_renew_failed | warn | error | certs | 最近一次续签失败：{error} |
| cert_not_issued | fail | error | certs | 证书还没签发成功：{error} |
| cert_not_cover | fail | sni, domain | edit:security | 证书 {domain} 不覆盖 {sni} → 换证书或改 SNI |
| cert_ip_host | fail | | edit:security | 用 IP 连接且没填 SNI，客户端无法校验证书 → 填写 SNI |
| handshake_ok | ok | | | 本机 TLS 握手与证书校验通过 |
| handshake_failed | fail | error | logs | 本机 TLS 握手失败：{error} |
| listen_ok | ok | | | 核心正在监听端口 |
| listen_failed | fail | detail | logs | 端口没有在监听：{detail} |
| listen_unknown | skip | | | 暂时无法判断端口是否在监听 |
| connect_ok | ok | | | 本机经节点访问成功（不代表国内能连上，也不代表云防火墙已放行） |
| connect_ok_hop | ok | | | 本机经监听端口访问成功；跳跃端口段未验证（同样不代表国内能连上） |
| connect_failed | fail | error | logs | 经节点访问失败：{error} → 看核心日志；部分云厂商不允许服务器访问自己的公网地址 |
| connect_no_user | skip | | users | 没有可用的用户，跳过连通测试 |
| connect_no_core | skip | | versions | 没有安装核心，跳过连通测试 |
| connect_unsupported | skip | | | 内置核心不支持这种协议的客户端，跳过连通测试 |
| panel_no_domain | skip | | settings-general | 没设置面板基础域名 |
| panel_https_on | ok | | | 面板 HTTPS 正常 |
| panel_https_stale | warn | error | certs | 证书文件重新读取失败，仍在用上一份：{error} |
| panel_no_cert | fail | | certs | 没有覆盖面板域名的证书 → 申请或上传 |
| panel_https_error | fail | error | certs | 面板证书读不出来：{error} |
| panel_cdn_port | fail | port, allowed | settings-general | Cloudflare 不代理面板端口 {port} → 改用 {allowed}，或关闭橙云 |

---

### Task 1: diag 的类型与 Cloudflare 规则

**Files:** Create `internal/diag/diag.go`（类型、码）、`internal/diag/cdn.go`、`internal/diag/cdn_test.go`

**Interfaces — Produces:**

```go
type Status string // "ok" "warn" "fail" "skip"
type Link struct { Target string; ID int64; Tab string }
type Finding struct { Check string; Status Status; Code string; Params map[string]string; Link *Link }
// Check: "dns" "cert" "cdn" "listen" "connect" "https"
type Subject struct { Kind string /* "panel" | "inbound" */; ID int64; Name string; Findings []Finding }
type Report struct { RanAt time.Time; Subjects []Subject }
var Codes []string       // 上表全部 code
var LinkTargets []string // home inbounds users connections outbounds routing dns certs
                         // settings-general settings-security settings-notify settings-rules settings-template
                         // logs backup versions update new-inbound new-user edit-inbound
func isCloudflare(a netip.Addr) bool
func cdnFindings(in inbound.Inbound) []Finding
```

- [ ] **Step 1: 写失败测试** `cdn_test.go`

```go
func TestCDNFindings(t *testing.T) {
	ws := inbound.Transport{Type: inbound.TransportWS}
	tcp := inbound.Transport{Type: inbound.TransportTCP}
	grpc := inbound.Transport{Type: inbound.TransportGRPC}
	crt := inbound.TLS{Mode: inbound.TLSCert}
	none := inbound.TLS{Mode: inbound.TLSNone}
	reality := inbound.TLS{Mode: inbound.TLSReality}
	for _, tt := range []struct {
		name  string
		proto inbound.Protocol
		port  int
		tls   inbound.TLS
		tr    inbound.Transport
		want  []string
	}{
		{"ws tls on 8443", inbound.VLESS, 8443, crt, ws, []string{"cdn_ok", "cdn_ssl_mode"}},
		{"random port", inbound.VLESS, 31842, crt, ws, []string{"cdn_port"}},
		{"plain ws on 8080", inbound.VMess, 8080, none, ws, []string{"cdn_ok"}},
		{"plain ws on https port", inbound.VMess, 8443, none, ws, []string{"cdn_port"}},
		{"hysteria2", inbound.Hysteria2, 8443, crt, inbound.Transport{}, []string{"cdn_protocol"}},
		{"reality", inbound.VLESS, 8443, reality, tcp, []string{"cdn_reality"}},
		{"grpc", inbound.Trojan, 8443, crt, grpc, []string{"cdn_grpc"}},
		{"bare tcp", inbound.Trojan, 8443, crt, tcp, []string{"cdn_transport"}},
	} {
		got := codes(cdnFindings(inbound.Inbound{Protocol: tt.proto, Port: tt.port, TLS: tt.tls, Transport: tt.tr}))
		if !slices.Equal(got, tt.want) {
			t.Errorf("%s: %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestIsCloudflare(t *testing.T) {
	for ip, want := range map[string]bool{"104.16.1.1": true, "172.67.0.1": true, "2606:4700::1111": true, "8.8.8.8": false, "::ffff:104.16.1.1": true} {
		if got := isCloudflare(netip.MustParseAddr(ip)); got != want {
			t.Errorf("isCloudflare(%s) = %v", ip, got)
		}
	}
}

func codes(fs []Finding) (out []string) {
	for _, f := range fs {
		out = append(out, f.Code)
	}
	return
}
```

- [ ] **Step 2:** `go test ./internal/diag` → 编译失败
- [ ] **Step 3: 实现。** 判定顺序：协议（只放 VLESS/VMess/Trojan）→ Reality → gRPC → 非 WS → 端口；命中即返回。链接的 `ID` 填 `in.ID`。IP 段写成 `[]netip.Prefix` 字面量，内容取自 `curl https://www.cloudflare.com/ips-v4` 与 `ips-v6`（注释里写来源与抓取日期），比较前 `a.Unmap()`
- [ ] **Step 4:** `go test ./internal/diag` → PASS
- [ ] **Step 5:** 提交 `feat: diag 的结果类型与 Cloudflare 套壳规则`

### Task 2: diag.Service

**Files:** Create `internal/diag/service.go`、`internal/diag/service_test.go`

**Interfaces — Consumes:** Task 1。**Produces:**

```go
type Panel struct { Domain string; Port int; HTTPS string /* off|no_cert|on|error */; HTTPSError string }
type Target struct {
	In     inbound.Inbound // 只含启用的
	Host   string          // 生效的节点地址，取不到为 ""
	SNI    string          // share.Node.ServerName()
	Listen string          // health.State，没有结果为 ""
	ListenDetail string
}
type Input struct { Panel Panel; Inbounds []Target; Certs []cert.Cert }
type Source interface { Load(ctx context.Context, requestHost string) (Input, error) }
type Net interface {
	Resolve(ctx context.Context, host string) ([]netip.Addr, error)
	LocalAddrs(ctx context.Context) (addrs []netip.Addr, complete bool) // complete=false：公网地址没查到
	Handshake(ctx context.Context, addr, sni string) error              // 含证书链、域名、有效期校验
}
type Prober interface { Probe(ctx context.Context, in inbound.Inbound, host string) error }
var ErrNoUser, ErrNoCore, ErrUnsupported error
type Config struct { Source Source; Net Net; Prober Prober; Now func() time.Time; ProbeTimeout time.Duration /* 缺省 10s */ }
func New(cfg Config) (*Service, error)
func (s *Service) Run(ctx context.Context, requestHost string) (Report, error) // 只有 Source.Load 出错才返回 error
```

- [ ] **Step 1: 写失败测试。** 假实现：`fakeSource{in Input}`；`fakeNet{hosts map[string][]netip.Addr; local []netip.Addr; complete bool; hsErr error; hsCalls atomic.Int32}`（`hosts` 里没有的名字返回错误，IP 字面量不经它）；`fakeProber func(ctx, inbound.Inbound, string) error`。基准场景：本机 `203.0.113.7`、`complete=true`、一个启用的 Trojan TLS TCP 入站（端口 31000，Host 与 SNI 都是 `n.example.com`，`Listen:"ok"`，面板证书覆盖它、剩 60 天）。表驱动，每例改一处，断言该入站的 code 里有/没有指定值：

| 改动 | 必须出现 | 不得出现 |
|---|---|---|
| 无 | dns_local, cert_ok, handshake_ok, listen_ok, connect_ok | |
| A 本机 + AAAA `2001:db8::9` | dns_other | dns_local |
| 解析到 `127.0.1.1` | dns_loopback | dns_other |
| `local` 空、`complete=false` | dns_local_unknown | dns_other |
| 解析到 `104.16.1.1`，证书 http-01 | dns_cloudflare, cdn_transport, cdn_http01 | |
| Host 是 `203.0.113.7`、SNI "" | dns_local, cert_ip_host | handshake_ok, handshake_failed |
| Host "" | dns_no_address, listen_ok | connect_ok |
| 证书剩 13 天 | cert_expiring | cert_ok |
| `NotAfter` 已过 | cert_expired | |
| `LastResult=ResultError` | cert_renew_failed | |
| `Status=StatusFailed` | cert_not_issued | |
| SNI `other.test`（解析到本机） | cert_not_cover | |
| `hsErr` 非空 | handshake_failed | handshake_ok |
| `Listen:"not_listening"` | listen_failed | |
| Hysteria2 | | handshake_ok（且 `hsCalls == 0`） |
| Hysteria2 带 `Options.PortRange` | connect_ok_hop | connect_ok |
| prober 返回 ErrNoUser / ErrNoCore / ErrUnsupported | 对应的 connect_* | |

另三个用例：面板对象（`panel_no_domain`；`HTTPS:"no_cert"` → `panel_no_cert`；域名在 CF 且端口 9527 → `panel_cdn_port`）；`ProbeTimeout=50ms` 且某入站的 prober 阻塞到 `ctx.Done()` → 它是 `connect_failed`，另一个仍 `connect_ok`；链接断言：`dns_other` 在 `NodeAddress==""` 时链到 `settings-general`，非空时链到 `edit-inbound`/`basic`。

- [ ] **Step 2:** `go test ./internal/diag` → 失败
- [ ] **Step 3: 实现。** 结果顺序固定：面板在前，入站按 id。对象之间并发（上限 4，`sync.WaitGroup` 加带缓冲 channel），`LocalAddrs` 每次 Run 只调一次。DNS 判定顺序：解析失败 → 任一回环 → 任一 CF → 全部在 local → `complete=false` → other（`ips` 列不在 local 的）。SNI 与 Host 不同且非 Reality 时，对 SNI 再出一条解析结果；CDN 检查只看 Host 的结果。证书检查只对 `TLSCert`：`CertID!=0` 按记录判，手填路径只做握手。握手只对 `In.Network()=="tcp"`，地址是监听地址（空或未指定用 `127.0.0.1`）。错误文字截到 300 字符。`Host==""` 时不做解析与连通测试；`Listen` 为 `occupied_by_other` 同样是 `listen_failed`，`unknown` 或空是 `listen_unknown`；面板对象的解析结果链到 `settings-general`
- [ ] **Step 4:** `go test -race ./internal/diag` → PASS
- [ ] **Step 5:** 提交 `feat: diag 体检判定`

### Task 3: 本机网络实现

**Files:** Create `internal/diag/hostnet.go`、`internal/diag/hostnet_test.go`

**Interfaces — Produces:** `type HostNet struct{ TraceURL string /* 缺省 https://www.cloudflare.com/cdn-cgi/trace */; RootCAs *x509.CertPool /* 测试用 */ }`，实现 `Net`

- [ ] **Step 1: 失败测试**：`parseTrace([]byte("fl=1\nip=203.0.113.7\nts=2\n"))` 得到该地址与 true，无 `ip=` 行得 false；`LocalAddrs` 指向返回上述文本的 `httptest.Server` 时结果含它且 `complete`，指向已关闭的地址时 `complete=false`；`Handshake` 对 `httptest.NewTLSServer`（RootCAs 放它的证书，sni `example.com`）返回 nil，sni 换 `wrong.test` 返回错误
- [ ] **Step 2:** 运行确认失败
- [ ] **Step 3: 实现。** `Resolve` 用 `net.DefaultResolver.LookupNetIP(ctx, "ip", host)`，5 秒超时。`LocalAddrs` = 网卡地址 + 分别以 `tcp4`、`tcp6` 拨号请求 TraceURL（各 5 秒，任一成功即 complete）。`Handshake` 用 `tls.Dialer`，5 秒超时
- [ ] **Step 4:** `go test ./internal/diag` → PASS
- [ ] **Step 5:** 提交 `feat: 体检的本机网络探测`

### Task 4: 连通测试与数据装配

**Files:**
- Create `internal/core/fetch.go`、`internal/core/fetch_test.go`、`internal/subscription/probe.go`、`internal/subscription/probe_test.go`、`internal/app/diag.go`、`internal/app/diag_test.go`
- Modify `internal/core/fakecore_test.go`（仿 `CORE_FAKE_COMPILE_ARGS`/`_FAIL` 加 `CORE_FAKE_FETCH_ARGS`/`_FAIL`）

**Interfaces — Produces:**

```go
func (m *core.Manager) Fetch(ctx context.Context, config []byte, outbound, url string) error
const subscription.ProbeTag = "node"
func subscription.ProbeConfig(n share.Node) ([]byte, error)
func newDiag(db *store.DB, mgr *core.Manager, hs *health.Service, https *panelhttps.Service, st *settings.Service, certs *cert.Service) (*diag.Service, error)
```

- [ ] **Step 1: 失败测试**
  - `fetch_test.go`：仿 `ruleset_compile_test.go` 三个用例（参数是 `fetch ... -c <文件> -o node <url>` 且临时目录事后不存在；失败信息带核心原话、不含 `os.TempDir()`；未安装返回 `ErrNotInstalled`）。另一个用 `realSingBox(t)`：配置 `{"outbounds":[{"type":"direct","tag":"node"}]}`，对 `httptest.Server` 成功，对已关闭的端口返回错误
  - `probe_test.go`：Hysteria2 节点带 `PortRange:"20000-30000"`，结果里 `outbounds[0]` 的 `tag=="node"`、`server_port` 等于入站端口、没有 `server_ports`、`tls` 里没有 `insecure`；`route.default_domain_resolver=="local"`。再对除 Naive 外的每种协议，若 `../../.tools/sing-box/sing-box` 存在则 `check` 通过
  - `diag_test.go`：真实临时库里放一个启用和一个停用的入站，`Load` 只返回启用的；没有生效用户时 `Probe` 返回 `diag.ErrNoUser`；Naive 返回 `diag.ErrUnsupported`；节点地址取不到时 `Host==""` 且 `Load` 不报错
- [ ] **Step 2:** `go test ./internal/core ./internal/subscription ./internal/app` → 失败
- [ ] **Step 3: 实现。** `Fetch` 照 `Compile` 的写法（`MkdirTemp`、配置 0600、超时 15 秒、错误里把目录换成 `.` 并截 300 字符），命令 `tools fetch --disable-color -c <cfg> -o <outbound> <url>`。`ProbeConfig` 复用 `singBoxOutbound`，先清掉节点副本的 `Options.PortRange`，配置只有 `log.level=error`、一个 `local` DNS 服务器、这个出站、`default_domain_resolver`。`app` 的 prober 从 `ActiveBindings` 取该入站第一个绑定，经 `share.Nodes` 组节点，`core.ErrNotInstalled` 换成 `diag.ErrNoCore`。`Load` 用 `settings.NodeHost`（入站自己的优先，`ErrNodeAddressRequired` 当空串）、`health.Report()`、`panelhttps.Status`、`settings.Runtime().ActivePort`
- [ ] **Step 4:** `make core`（若 `.tools` 里没有）后重跑上面三个包 → PASS，确认真实核心的用例没有被跳过
- [ ] **Step 5:** 提交 `feat: 经节点的连通测试与体检数据装配`

### Task 5: API

**Files:** Create `internal/httpapi/diag_handlers.go`、`internal/httpapi/diag_test.go`；Modify `internal/httpapi/httpapi.go`（`Config.Diag`、必填检查、路由）、`httpapi_test.go`（harness 加 `fakeDiag`）、`openapi.yaml`、`internal/app/app.go`（`newDiag`）

**Interfaces — Produces:** `type DiagService interface{ Run(ctx context.Context, requestHost string) (diag.Report, error) }`；`POST /api/v1/diagnostics`，响应

```json
{"ran_at":"2026-12-11T00:00:00Z","subjects":[{"kind":"inbound","id":3,"name":"vless-ws","findings":[
  {"check":"cdn","status":"fail","code":"cdn_port","params":{"port":"31842","allowed":"2053 / 2083 / 2087 / 2096 / 8443"},"link":{"target":"edit-inbound","id":3,"tab":"basic"}}]}]}
```

`params` 恒为对象，`link` 无则为 `null`。

- [ ] **Step 1: 失败测试**：无凭据 401；令牌 403 `session_required`；会话下上面这份结果原样序列化；`fakeDiag` 收到的 `requestHost` 等于请求的 Host
- [ ] **Step 2:** `go test ./internal/httpapi` → 失败
- [ ] **Step 3: 实现。** `requireSession`（它让服务器对外发请求并用用户凭据拨号）。handler 里用 `http.NewResponseController(w).SetWriteDeadline` 放宽到 60 秒（忽略不支持的错误），整个 Run 套 45 秒 context。openapi 条目仿 `/api/v1/health/check`，`x-session-only: true`
- [ ] **Step 4:** `go test ./internal/httpapi ./internal/app` → PASS
- [ ] **Step 5:** 提交 `feat: 体检 API`

### Task 6: 跳转链接

**Files:** Create `web/src/utils/panelLinks.ts`、`panelLinks.test.ts`、`internal/diag/frontend_test.go`；Modify `web/src/views/InboundsView.vue`、`web/src/components/InboundDialog.vue`（新增 prop `initialTab?: string`）、`web/src/locales/{zh-CN,en}/inbounds.ts`

**Interfaces — Produces:** `PANEL_TARGETS`（与 `diag.LinkTargets` 同名同序）、`interface PanelLink { target: string; id?: number; tab?: string }`、`panelRoute(link: PanelLink): RouteLocationRaw | null`

- [ ] **Step 1: 失败测试**

```ts
it('maps targets to routes', () => {
  expect(panelRoute({ target: 'certs' })).toEqual({ name: 'certs' })
  expect(panelRoute({ target: 'routing' })).toEqual({ name: 'routeRules' })
  expect(panelRoute({ target: 'logs' })).toEqual({ name: 'home', query: { open: 'logs' } })
  expect(panelRoute({ target: 'settings-general' })).toEqual(settingsTabRoute('general'))
  expect(panelRoute({ target: 'new-user' })).toEqual({ name: 'users', query: { new: '1' } })
  expect(panelRoute({ target: 'edit-inbound', id: 3, tab: 'security' })).toEqual({ name: 'inbounds', query: { edit: '3', tab: 'security' } })
})
it('rejects anything outside the list', () => {
  expect(panelRoute({ target: 'https://evil.test' })).toBeNull()
  expect(panelRoute({ target: 'edit-inbound' })).toBeNull()
})
```

`frontend_test.go` 的 `TestLinkTargetsMatchFrontend`：读 `../../web/src/utils/panelLinks.ts`，取 `PANEL_TARGETS = [ ... ]` 里的单引号字符串，与 `LinkTargets` 相等。

- [ ] **Step 2:** `cd web && npx vitest run src/utils/panelLinks.test.ts` 与 `go test ./internal/diag` → 失败
- [ ] **Step 3: 实现。** `InboundsView` 照 `?new=1` 的 watch 处理 `?edit=<id>&tab=`：先去掉两个参数，`dialogOpen` 已开就什么都不做，`await firstLoad` 后找不到该 id 则 `toast.error(t('inbounds.notFound'))`（"这个入站已经不存在"）。`InboundDialog` 打开时 `tab` 取 `initialTab`，该页不可用则 `basic`；其他打开方式不传它
- [ ] **Step 4:** 两条命令 → PASS；`cd web && npm run typecheck` 通过
- [ ] **Step 5:** 提交 `feat: 面板内跳转链接与按链接编辑入站`

### Task 7: 诊断面板与文档

**Files:** Create `web/src/api/diagnostics.ts`、`web/src/composables/useDiagnostics.ts`、`web/src/utils/diagnostics.ts`（及 `.test.ts`）、`web/src/components/DiagnosticsPanel.vue`、`web/src/components/DiagnosticsDock.vue`、`web/src/locales/{zh-CN,en}/diag.ts`；Modify `web/src/layouts/AppLayout.vue`、两个 `locales/*/index.ts`、`internal/diag/frontend_test.go`、`docs/guide.md`、`docs/architecture.md`

**Interfaces — Produces:** `runDiagnostics(): Promise<DiagReport>`（类型照 Task 5 的 JSON）；`useDiagnostics()` 返回模块级单例 `{ open, report, running, error, run }`；`worstStatus(findings): DiagStatus`（fail > warn > ok > skip）

- [ ] **Step 1: 失败测试**：`worstStatus` 的四种优先级与空数组（`skip`）；Go 的 `TestCodesHaveCopy`：`Codes` 里每个 code 在两份 `diag.ts` 里都有同名键
- [ ] **Step 2:** 运行确认失败
- [ ] **Step 3: 实现**
  - 顶栏 `LocaleMenu` 左边加图标按钮（`Stethoscope`，`aria-label` = `t('diag.title')`）开合面板
  - `DiagnosticsDock`：宽屏是 `SidebarInset` 旁的 `<aside>`（`sticky top-0 h-svh w-96 shrink-0 border-l`，自己滚动，挤窄内容区）；`useIsMobile` 时用右侧 `Sheet`
  - `DiagnosticsPanel`：运行按钮（进行中禁用并转圈）；对象按 `worstStatus` 从差到好排，每条是状态图标、`t('diag.codes.<code>.title', params)`、有则显示 `.fix`、`panelRoute` 非空时一个"前往"按钮。手机上点它先关抽屉再跳。结果只在内存里，切页面保留
  - 没有启用的入站时给一句说明和"新建入站"链接
  - 中文文案照上面的原因码表，另有 `diag.title`="诊断"、`diag.run`="开始体检"、`diag.go`="前往"
  - `guide.md` 在"总览"后加"诊断"一节（查什么、连通测试的局限、会向 Cloudflare 查询本机公网地址）；`architecture.md` 目录结构加 `diag/`，关键流程加一节
- [ ] **Step 4:** `make test` → 全部通过。再 `make dev` 实际走一遍：开面板、跑体检、点一条"前往"落在正确的弹窗分页、手机宽度下抽屉收起
- [ ] **Step 5:** 提交 `feat: 诊断面板`
