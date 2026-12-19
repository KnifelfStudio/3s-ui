# 订阅详情页

## 背景与目的

参照 3x-ui：订阅者用浏览器打开自己的订阅地址 `/sub/<令牌>`，看到一个详情页，而不是现在的一段 Clash YAML（浏览器认不出格式，落到缺省的 Clash）。页面给订阅者自己看：本周期的流量、到期，和订阅地址及其二维码。客户端拉订阅的行为不变。

## 目标

- 浏览器打开订阅地址看到详情页：用户名与状态、已用 / 配额（进度条，不限量写"不限"）、上下行、到期时间（或"永不过期"）、每月重置日（有的话）。
- 订阅地址：缺省是"自动识别"那条（即页面自己的地址），可切 Clash Meta / sing-box / v2ray 的显式地址；每条带复制与二维码（同后台分享弹窗）。
- 中英文与明暗主题跟面板一致，可切换。

## 非目标

- 每个节点单独的分享链接与二维码（订阅者要的是订阅；需要时再加，数据在 `share.Nodes` 里现成）。
- 各家客户端的"一键导入"深链接按钮、流量历史图表、"最后在线"。

## 约束

- 不能暴露面板路径：页面与它的资源都在 `/sub/<令牌>/` 之下，不引用 `/<面板路径>/…`；没有有效令牌时一切仍是默认 404，与不存在的路径无异（资源也要凭令牌，否则一个固定的资源地址就是面板的指纹）。
- 页面里只有订阅者本来就能拿到的东西：`Subscription-Userinfo` 头里已有的流量与到期、用户名、他手里的订阅地址。不放节点凭据。

## 做法（选定：B，前端第二个入口）

考虑过的三种：
- A. Go `html/template` 直接拼整页：最快，但中英文案与样式要在 Go 里再写一份（违反"文案一律经 `t()`"），二维码要新引 Go 库。
- **B. 前端构建加第二个入口 `sub.html`**（选定）：复用 `QrPanel`、`CopyButton`、`Progress`、`StatusTag`、`ThemeToggle`、`LocaleMenu`、文案与令牌；代价是 Vite 多入口、Go 注入数据、资源路由三处接线。
- C. 插件把整页内联成单文件：要新依赖，只省掉资源路由，不划算。

### 后端

| 位置 | 改动 |
|---|---|
| `subscription.Service.Info(ctx, token)` | 返回 `Info{Name, State, Up, Down, Used, QuotaBytes, ExpiresAt, ResetDay}`；令牌无效 / 用户停用是 `ErrNotFound`（复用 `s.user`）。用量与 `responseHeaders` 同一个口径：`user.Evaluate`，跨过重置日还没清零的按零 |
| `httpapi.handleSubscription` | 没有 `?format=` 且 `Accept` 含 `text/html` 时送页面，否则照旧渲染订阅。客户端都不发 `text/html`；带 `?format=` 的地址在浏览器里仍是原文（"浏览器里看看"的用途保留）。令牌无效时两条路都是同样的 404 |
| 送页面 | 读 `sub.html`，在 `<head>` 后注入 `<base href="/sub/<令牌>/">` 与 `<script type="application/json" id="sub-data">`（`encoding/json` 默认转义 `<>&`，放进 script 安全）；`Cache-Control: no-store`。`sub.html` 不存在（没构建前端）就退回渲染订阅 |
| `GET /sub/{token}/assets/{file}` | 先 `Info` 验令牌，再从静态文件系统送 `assets/<file>`；不认的、不存在的都是默认 404 |

`/sub` 下的路由也登记在 `openapi.yaml` 里（`openapi_test` 核对），所以页面行为写进 `GET /sub/{token}`，另加 `GET /sub/{token}/assets/{file}`。

### 前端

- `web/sub.html` + `web/src/sub/main.ts` + `web/src/sub/SubscriptionPage.vue`；`vite.config.ts` 的 `build.rollupOptions.input` 加上它，公共代码由 Vite 拆成共享块（都在 `assets/` 下）。
- `main.ts`：先 `applyThemeMode(loadThemeMode())`，读 `#sub-data`，挂载（不装 router）。订阅地址 = `document.baseURI` 去掉末尾斜杠（页面自己被打开的地址，必然可达）。
- 页面：顶部名称 + `StatusTag` + 语言 / 主题切换；流量卡；订阅卡（`ToggleGroup` 选格式，`formatUrl` 拼地址，`QrPanel`）。文案放 `locales/*/subPage.ts`，能用的现成键（状态名、`share.*`）直接用。
- `sub.html` 带 `<meta name="robots" content="noindex, nofollow">`；`Referrer-Policy: no-referrer` 已由面板对所有响应发出。

## 测试

- Go：`Info` 的口径（重置日跨过按零、停用 404）表驱动；handler：浏览器拿到注入了数据与 base 的页面、客户端 UA 与 `?format=` 拿到订阅、无效令牌的页面与资源都是 404、有效令牌能取资源、用户名里的 `</script>` 被转义。
- 前端：页面在不限量 / 有配额时的显示，切换格式后地址与二维码跟着变。

## 文档

`docs/architecture.md` 的订阅一节与前端结构、`docs/guide.md` 用户与订阅一节。

## 留给实现时决定

- 页面宽度与是否铺节点网络背景（我的倾向：居中、`max-w-xl`，不铺背景）。
- 开发时看这个页面要先 `make build`（Vite 开发服务器上没有注入的数据），在 `vite.config.ts` 注释里说明。
