# 订阅详情页 Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 浏览器打开 `/sub/<令牌>` 看到订阅者自己的流量、到期与订阅地址（含二维码），客户端拉订阅不变。

**Architecture:** `subscription.Service.Info` 给出用户与本周期用量；`httpapi` 在 `Accept: text/html` 且没有 `?format=` 时送前端第二个入口 `sub.html`，注入 `<base href="/sub/<令牌>/">` 与 JSON 数据；页面资源凭令牌从 `/sub/<令牌>/assets/<文件>` 取。前端是独立的小 Vue 应用，复用面板的组件、文案与主题。

**Tech Stack:** Go 1.x `net/http`、`encoding/json`；Vue 3 + TS、Vite 8 多入口、vitest。

**Spec:** `docs/superpowers/specs/2026-12-19-subscription-page-design.md`

## Global Constraints

- 没有有效令牌时，页面与资源的响应与面板之外任何不存在的路径完全相同（默认 404，无 `Allow`）。
- 页面不引用 `/<面板路径>/…`；`sub.html` 带 `<meta name="robots" content="noindex">` 与 `<meta name="referrer" content="no-referrer">`。
- 页面响应 `Cache-Control: no-store`；`/sub/<令牌>` 的两种响应都带 `Vary: Accept`。
- 用量口径与 `Subscription-Userinfo` 相同（`user.Evaluate`，跨过重置日未清零按零）。
- 界面文案经 `t()`，中英两份；颜色只用令牌，状态色经 `stateTag`（`utils/users.ts`）。
- 不动 `openapi.yaml`（`/sub` 不在 `routeMux` 里）。

## Review Focus

- 用户名含 `</script>`、`"`、`<`：注入的 JSON 不能跳出 `<script>`（Task 2 测）。
- 浏览器带 `?format=clash`、`?format=`（空值）：仍给原文，不给页面（Task 2 测：`Query().Has("format")`）。
- 前端没构建（`Static` 里没有 `sub.html`）：浏览器拿到原来的订阅内容，不是 500（Task 2 测）。
- 资源名是 `..`、不存在的文件、目录：默认 404（Task 2 测）。
- 页面在没有注入数据时（开发服务器、面板路径下的 `/<面板路径>/sub.html`）：显示一句不可用，不白屏不报错（Task 3 测 `readSubPageData` 返回 null）。

---

### Task 1: `subscription.Service.Info`

**Files:**
- Modify: `internal/subscription/service.go`（加 `Info` 类型与方法；`Render` 改用它算头）
- Modify: `internal/subscription/headers.go`（`responseHeaders` 改吃 `Info`）
- Test: `internal/subscription/service_test.go`

**Interfaces:**
- Produces:
  ```go
  // Info 是订阅者自己可以看的：用户名、状态与本周期用量（口径同 Subscription-Userinfo）。
  type Info struct {
      Name       string
      State      user.State
      Up, Down   int64      // 本周期，跨过重置日还没清零的按零
      QuotaBytes int64      // 0 不限
      ExpiresAt  *time.Time // nil 永不过期
      ResetDay   int        // 0 不重置
  }
  func (s *Service) Info(ctx context.Context, token string) (Info, error) // 无效/停用 ErrNotFound
  ```
  `responseHeaders(i Info) map[string]string`（内部）。

- [ ] **Step 1: 写失败的测试 `TestInfo`**（表驱动，复用 `newStore` 与 `TestRenderHeaders` 的时钟设置 `now=2026-11-20 12:00 UTC`）：
  - `tok-alice`（配额 100 GiB、到期 2026-12-31、重置日 1，period Up 2 Down 3 Since now-1h）→ `Info{Name:"alice", State: user.StateActive, Up:2, Down:3, QuotaBytes:100<<30, ExpiresAt:&expires, ResetDay:1}`
  - `tok-carol`（配额 1000，Up 500 Down 1000）→ `State: user.StateExhausted, Up:500, Down:1000`
  - `tok-alice` 的 period `Since` 改成 2026-10-15 → `Up:0, Down:0`
  - `tok-bob`（停用）、`nope`、`""` → `errors.Is(err, ErrNotFound)`
- [ ] **Step 2:** `go test ./internal/subscription -run TestInfo` → 编译失败（`Info` 未定义）。
- [ ] **Step 3:** 实现 `Info`：`s.user` → `Store.Period` → `info(u, p, now, loc)`（纯函数，内部用 `user.Evaluate` 取 `State` 与是否 `Reset`）。`Render` 改为同样取 `info(...)` 再 `responseHeaders(info)`，`responseHeaders` 的输出逐字节不变。
- [ ] **Step 4:** `go test ./internal/subscription` → PASS（`TestRenderHeaders` 不改也过）。
- [ ] **Step 5:** commit `feat(subscription): Info 给订阅详情页用量与状态`

### Task 2: HTTP 层送页面与资源

**Files:**
- Modify: `internal/httpapi/subscription_handlers.go`（接口加 `Info`；`handleSubscription` 分流；新 `handleSubscriptionAsset`；`servePage`）
- Modify: `internal/httpapi/static.go`（把 `serveIndex` 里的注入抽成 `injectHead(page []byte, snippet string) ([]byte, bool)`，两处共用）
- Modify: `internal/httpapi/httpapi.go:133-134`（注册 `"/"+subscriptionPath+"{token}/"+assetsPath+"{file}"`，`assetsPath = "assets/"` 与 `ruleSetPath` 并列）
- Test: `internal/httpapi/subscription_test.go`；`httpapi_test.go:238` 的 `Static` 加 `"sub.html"`

**Interfaces:**
- Consumes: Task 1 的 `subscription.Info`、`Service.Info`。
- Produces（前端依赖的注入格式）：
  - `<head>` 之后紧跟 `<base href="/sub/<url.PathEscape(token)>/">`（`html.EscapeString`）与 `<script type="application/json" id="sub-data">…</script>`
  - JSON：`{"name":string,"state":"active|expiring|exhausted|expired|disabled","up_bytes":n,"down_bytes":n,"used_bytes":n,"quota_bytes":n,"expires_at":RFC3339|null,"reset_day":n}`（`used_bytes = up+down`；字段名与后台 `User` 一致，前端好复用 `usageText` 等）。映射用 httpapi 里的 `subPageData` 结构体（带 json tag），service 不带 tag。

- [ ] **Step 1: 写失败的测试**（`fakeSubscriptions.Info`：`good` → `Info{Name: "a</script><b>\"x", State: user.StateActive, Up: 1, Down: 2, QuotaBytes: 3}`，其余 `ErrNotFound`；`Static` 里 `sub.html` = `<html><head></head><body>sub</body></html>`、`assets/app.js` 已有）
  - `TestSubscriptionPage`：`GET /sub/good` 带 `Accept: text/html,application/xhtml+xml` → 200、`text/html; charset=utf-8`、`no-store`、`Vary` 含 `Accept`；body 含 `<base href="/sub/good/">`；从 `id="sub-data">` 到 `</script>` 截出的 JSON 能 `json.Unmarshal`，`name` 还原为原串、`used_bytes == 3`；body 里 `</script>` 只出现一次。`hn.subs.renders` 为空（没渲染订阅）。
  - 同一 `Accept` 加 `?format=clash`、`?format=` → 原订阅 `node-1\n`；不带 `Accept` → 原订阅，且带 `Vary: Accept`。
  - `GET /sub/bad` 带 `Accept: text/html` → 与 `/nothing-here` 相同的 404。
  - `Static` 去掉 `sub.html`（单独建 harness 或改 MapFS）→ 带 `Accept: text/html` 拿到 `node-1\n`。
  - `TestSubscriptionAssets`：`GET /sub/good/assets/app.js` → 200 `console.log(1)`；`HEAD` 200；`/sub/bad/assets/app.js`、`/sub/good/assets/nope.js`、`/sub/good/assets/..`、`POST /sub/good/assets/app.js` → 与 `/nothing-here` 相同的 404（无 `Allow`）。
- [ ] **Step 2:** `go test ./internal/httpapi -run 'TestSubscription(Page|Assets)'` → 失败。
- [ ] **Step 3:** 实现：
  - `handleSubscription`：先设 `Vary: Accept`；`!r.URL.Query().Has("format") && strings.Contains(r.Header.Get("Accept"), "text/html")` 时调 `s.servePage(w, r, token)`，它在 `sub.html` 不存在时返回 `false` 走原逻辑。`Info` 的 `ErrNotFound` → `http.NotFound`，其他错误同现有的 500 处理（不记路径）。
  - `handleSubscriptionAsset`：方法不是 GET/HEAD → `http.NotFound`；`Info` 验令牌；`fs.Stat(s.cfg.Static, "assets/"+file)` 不是常规文件 → `http.NotFound`；否则 `http.ServeFileFS`。
  - 注释写清：为什么看 `Accept`（客户端都不发 `text/html`）、为什么 `?format=` 时不给页面、为什么资源也凭令牌、缺 `sub.html` 时退回订阅。
- [ ] **Step 4:** `go test ./internal/httpapi` → PASS（含原有 `TestSubscriptionEndpoint`、openapi 一致性测试）。
- [ ] **Step 5:** commit `feat(httpapi): 浏览器打开订阅地址送详情页`

### Task 3: 前端页面、文案与文档

**Files:**
- Create: `web/sub.html`（同 `index.html`，加两条 meta，入口 `/src/sub/main.ts`）
- Modify: `web/vite.config.ts`（构建多入口 `{ main: 'index.html', sub: 'sub.html' }`；Vite 8 用 `build.rolldownOptions.input`，若类型不认再用 `build.rollupOptions.input`；注释：开发服务器上没有注入数据，看这个页面要先 `make build`）
- Create: `web/src/sub/data.ts`、`web/src/sub/data.test.ts`
- Create: `web/src/sub/main.ts`、`web/src/sub/SubscriptionPage.vue`、`web/src/sub/SubscriptionPage.test.ts`
- Create: `web/src/locales/zh-CN/subPage.ts`、`web/src/locales/en/subPage.ts`；Modify 两个 `index.ts`
- Modify: `web/src/utils/users.ts`（`usageText`/`resetText`/`expiryText` 参数放宽为 `Pick<User, …>`，调用处不变）
- Modify: `docs/architecture.md`（订阅一节加一段详情页；前端结构加 `sub/`）、`docs/guide.md`（用户/订阅一节加一句"浏览器打开订阅地址可看详情"）

**Interfaces:**
- Consumes: Task 2 的注入格式。
- Produces:
  ```ts
  export interface SubPageData { name: string; state: UserState; up_bytes: number; down_bytes: number; used_bytes: number; quota_bytes: number; expires_at: string | null; reset_day: number }
  export function readSubPageData(doc: Document): SubPageData | null // 没有 #sub-data 或解析失败为 null
  export function pageSubscriptionUrl(baseURI: string): string        // 'https://h/sub/tok/' → 'https://h/sub/tok'
  ```

- [ ] **Step 1: 写失败的测试**
  - `data.test.ts`：`readSubPageData` 对含合法 `#sub-data` 的 document 返回对象、没有元素或内容不是 JSON 返回 `null`；`pageSubscriptionUrl('http://h:9527/sub/abc/')` === `'http://h:9527/sub/abc'`。
  - `SubscriptionPage.test.ts`（props `data`、`url='http://h/sub/abc'`）：`quota_bytes: 0` 时显示 `users.usedUnlimited` 的文字；`quota_bytes > 0` 时显示 `users.used` 的文字与重置日；点 ToggleGroup 的 `Clash Meta` 后页面上的地址变成 `http://h/sub/abc?format=clash`；名称出现在标题里。
- [ ] **Step 2:** `cd web && npx vitest run src/sub` → 失败。
- [ ] **Step 3:** 实现：
  - `main.ts`：`applyThemeMode(loadThemeMode())`；`readSubPageData(document)`；`document.title = data?.name ?? 'cantabox'`；`createApp(SubscriptionPage, { data, url: pageSubscriptionUrl(document.baseURI) }).use(i18n).mount('#app')`；引入 `vue-sonner/style.css` 与 `globals.css`。
  - `SubscriptionPage.vue`：根 `p-4 md:p-6`，内容 `mx-auto flex max-w-xl flex-col gap-4`；头部名称 + `StatusTag`（`stateTag(data.state)`）+ `LocaleMenu` + `ThemeToggle`；流量卡（`Progress` 有配额时显示，`usageText`，上 / 下行 `formatBytes`，`resetText`，`expiryText`）；订阅卡（`ToggleGroup`：自动 + `SUBSCRIPTION_FORMATS`，地址文字 + `QrPanel`（它自带复制））；`data` 为 null 时只显示 `subPage.unavailable`。挂上与 `App.vue` 相同的 `Toaster`（`TooltipProvider` 包住）。
  - 文案键（zh-CN 基准）：`subPage.traffic`「本周期流量」、`subPage.upload`「上行」、`subPage.download`「下行」、`subPage.subscription`「订阅地址」、`subPage.hint`「在客户端里添加这个地址；客户端认不出格式时，选它对应的那一种」、`subPage.unavailable`「订阅信息不可用」。其余复用 `users.*`、`share.auto`。
- [ ] **Step 4:** `make test` → 全部通过（含 `hardcoded.test.ts`、类型检查）；`make build` 成功且 `web/dist` 下有 `sub.html`。
- [ ] **Step 5: 实机看一眼**：起 `bin/cantabox`（临时数据目录），建一个用户，浏览器打开其订阅地址看到页面；`curl -s /sub/<令牌>` 仍是 YAML；`curl -H 'Accept: text/html' /sub/bad` 是 404。
- [ ] **Step 6:** commit `feat(web): 订阅详情页`（含文档与 spec、plan）
