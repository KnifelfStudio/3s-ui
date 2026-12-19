# CantaBox

sing-box 服务端管理面板，从零构建。单用户（单管理员），无多管理员/角色/审计/分销。以 GPL-3.0 开源（`LICENSE`）。

## 文档

- `README.md`：功能简介、部署（Docker / 脚本 + systemd）、恢复、升级、API 调用、许可证
- `docs/guide.md`：使用指南，按菜单介绍各功能的配置；界面或行为有用户可见的变化时同步更新
- `docs/architecture.md`：目录结构、分层、数据模型、关键流程；改架构或流程时同步更新

工作方式：一次会话只做一件事（一个功能或一个问题），只读 CLAUDE.md、`docs/architecture.md` 和要改的代码；完成就停，然后 commit。实现细节与"为什么"写在代码注释里。

## 技术栈（已定）

- 后端：Go，单二进制，前端构建产物内嵌，SQLite 存储
- 前端：Vue 3 + TypeScript + shadcn-vue（reka-ui）+ Tailwind CSS v4，shadcn Luma 风格（`reka-luma`）、由 zinc 调成偏紫的灰阶、登录页 aurora 的蓝作 primary（令牌是 `web/src/styles/globals.css` 里的 CSS 变量；后台不加光晕、不做半透明），暗色（缺省，`html.dark`）与亮色可切换；外壳是官方 shadcn Sidebar 左侧栏加顶栏；图标用 `@lucide/vue`，toast 用 `vue-sonner`
- sing-box：作为子进程由面板管理，不编进面板，以便面板内升级/回滚核心
- 配置：数据库是唯一真相来源；面板生成 `config.json`，应用前先 `sing-box check`，失败自动回滚到上一份可用配置
- 证书：在面板里直接引用 Caddy 的 certmagic 库（Caddy 自动 HTTPS 的同一套机制），不运行 Caddy 本体。证书落盘到数据目录，续签事件触发后更新 sing-box 使用的证书并重载。验证方式：HTTP-01（80 端口）和 DNS-01（libdns 提供商，支持泛域名）；不用 TLS-ALPN-01，因为 443 被 sing-box 占用
- 流量统计：使用 sing-box 的 V2Ray API（编译 tag `with_v2ray_api`，官方发行版不带，所以镜像与安装包内置 `make core` 自编译的核心）
- 部署：Docker Compose 优先（host 网络，数据卷持久化，sing-box 二进制放在数据卷里以便面板内升级）；另提供非 Docker 的安装脚本 + systemd，支持 Rocky Linux 9 与 Debian 系

## 已确认的需求

- 客户端：Clash Meta（主）、sing-box；另给一种只有各协议分享链接的 v2ray 订阅（base64，不带分流）。订阅只做这三种格式
- 协议：VLESS、VMess、Trojan、Hysteria2、TUIC、AnyTLS、Naive、Snell（sing-box 1.14 起自带入站；多用户 userkey 只有 sing-box 客户端支持，Clash Meta 与 v2ray 订阅里没有 Snell 节点）。不做 Shadowsocks 等其他协议
- DNS 托管在 Cloudflare，DNS-01 先对接它
- 端口：面板默认监听 `0.0.0.0:9527`（设置里的面板端口，缺省 9527），明文 HTTP 与 HTTPS 共用它，直接访问即可用，不依赖任何前置代理。sing-box 的各协议入站直接由 Docker host 网络对外暴露，默认随机高端口。80 只在证书 HTTP-01 验证期间由面板临时监听（缺省；systemd 单元的 `AmbientCapabilities=CAP_NET_BIND_SERVICE` 给了这项权限；Hysteria2 端口跳跃的 nft 转发另需 `CAP_NET_ADMIN`，Docker 里面板以 root 运行）；入站不能用 80/443
- 容器拓扑：面板容器用 host 网络。面板监听地址缺省是所有地址、端口取设置里的面板端口；环境变量 `PANEL_LISTEN` 显式指定时以它为准（此时设置里的端口被锁住），只想本机可达就设 `127.0.0.1:9527`；前面可以另放反向代理，但不是必需的
- 地址设置：设置里有"面板基础域名"与"面板端口"（订阅链接的前缀由它们推出，面板在用证书时是 https；面板 HTTPS 就在面板端口上，证书按基础域名从证书页里现找，没有证书时明文照常可用，不另开 HTTPS 端口）和"节点地址"（分享链接和订阅里的节点地址，默认是服务器域名）；入站端口就是对外端口，不做单独的对外端口映射
- 面板若放在前置代理之后：登录限速需要真实客户端 IP，监听器支持可选的 PROXY protocol（默认关，只能用环境变量 `PANEL_PROXY_PROTOCOL` / `-proxy-protocol` 开，不是设置项）；HTTP-01 验证缺省由面板临时监听 80 端口，默认推荐 DNS-01
- 界面：暗色为主（保留亮色切换）；默认只呈现简单配置，复杂项收进"高级"选项卡（入站弹窗例外：照 3x-ui 分成基础/协议参数/传输/安全，外加「高级」，基础页填完名称就能保存）；默认值要合理，基础表单只让用户填必要信息

## 功能范围

做：服务器状态、流量统计、各协议入站创建、TLS 自动续签（含 DNS-01/泛域名）、多用户与配额（流量/到期）、订阅（Clash Meta/sing-box/v2ray，带剩余流量头）、分享链接与二维码、登录加固（默认凭据必须先改、2FA、限速、Turnstile 人机验证、API Token）、备份与迁移、核心升级回滚、日志查看、Telegram 告警、路由/出站/Warp/DNS 管理。

不做：多管理员与角色、审计日志、分销代理、用户限速与设备数限制（非硬需求，推后）。多节点聚合推后，单机稳定后再评估。

## 约定

- 回复与文档使用中文
- 本项目追求优雅的架构设计和代码风格，这条优先于"能省则省"：
  - 分层清晰、职责单一：HTTP 层只做协议转换，业务逻辑在 service 层，数据访问在 store 层，依赖单向向下，通过小接口在使用方定义、构造时注入
  - 子项目按功能模块分包（如 inbound、user、traffic、cert、subscription），模块之间只通过明确的接口交互，不互相引用内部细节
  - 抽象要有真实理由（多个实现、需要隔离外部系统如 sing-box 进程、便于测试），不为抽象而抽象
  - Go 风格：遵循 Effective Go 与标准库惯例，`gofmt`/`go vet` 必须通过，错误显式返回并加上下文（`%w`），`context` 贯穿调用链，避免全局可变状态，命名简短准确
  - 前端：Vue 3 组合式 API + TypeScript，按功能拆分组件和 composable；颜色与间距只用 Tailwind 工具类和官方令牌（`bg-background`、`text-muted-foreground`、`border`…），不写硬编码颜色，状态色只经 `utils/tone.ts`；`components/ui/` 由 shadcn-vue CLI 生成，不手改（文件头注明原因的几处除外；`shadcn-vue apply`/`add --overwrite` 会把这几处覆盖掉，重新生成后要带回来，`ui/a11y.test.ts` 与 `Progress.test.ts` 守着）；界面文案一律经 `t()` 取自 `web/src/locales`，不在源码里写中文（有测试盯着：`web/src/locales/hardcoded.test.ts`）
  - 页面布局按标准后台：页面根是 `p-4 md:p-6`（块与块之间 `flex flex-col gap-4`），铺满内容区、不设最大宽度；列表页宽屏用带表头的多列 `DataTable`，手机宽度（`useIsMobile`，不到 768px）仍是"名称加说明、操作换到下面"的单列。行内启停/编辑/删除用 `RowActions.vue`（开关是 `EnableSwitch`）；表单用 `FormField`、`FormDialog`、`NumberInput`、`PasswordInput`、`OptionalSelect`、`SwitchField`
  - 核心逻辑（配置生成、配额判定、订阅格式转换）配表驱动的单元测试
  - 注释说明"为什么"，不复述代码

## 构建与测试

需要 Go（版本见 `go.mod`）和 Node。前端产物内嵌进二进制（`web/embed.go`），`web/dist` 里只提交 `.gitkeep`，所以没构建前端时 `go vet`/`go test` 也能直接跑。

- `make build`：构建前端再编译，产出 `bin/cantabox`
- `make test`：gofmt 检查、`go vet`、`go test -race`（要 cgo）、前端类型检查、前端单元测试（vitest + happy-dom，`web/src` 下的 `*.test.ts`；只测行为：有逻辑的 composable 与工具函数，以及组件的交互（提交、报错后保留输入、提交中锁按钮、无障碍名称等），不测样子）
- `make dev`：后端（默认 `0.0.0.0:9527`）与 Vite 开发服务器同时运行。Vite 需要面板路径才能转发 `/api`：先跑一次 `make dev-server`，从首次启动日志抄下路径，之后 `PANEL_PATH=<路径> make dev`（后端不在默认端口时再带 `PANEL_LISTEN`）
- 配置：`-listen` / `PANEL_LISTEN`（缺省监听所有地址，端口取设置里的面板端口；显式指定则锁定端口）、`-data` / `PANEL_DATA_DIR`、`-proxy-protocol` / `PANEL_PROXY_PROTOCOL`（命令行优先于环境变量）；只用于本机联调的 `PANEL_TELEGRAM_API`与 `PANEL_WARP_API`，都只接受回环地址
- `make core`：自编译带统计接口的 sing-box（需网络）；`make docker`、`make release` 的细节看 `Makefile`、`Dockerfile`、`scripts/install.sh` 里的注释
- 丢失密码或面板路径：`cantabox reset-admin [-data DIR]`

## 数据库

`internal/store/schema.sql` 是最新的完整表结构，只用来建新库。库版本存在 SQLite 的 `PRAGMA user_version` 里：启动时 `DB.Init` 发现库版本低于代码要求，就在一个事务里依次执行 `internal/store/upgrade/N.sql`（把版本 N-1 升到 N），库比代码新则拒绝启动。改表结构必须同时改 `schema.sql` 并加一份升级脚本（规则见 `upgrade/README.md`，`TestUpgradeMatchesSchema` 盯着两边一致）。升级只写在脚本里，Go 代码里不写 `ALTER TABLE` 或兼容旧库/旧备份的分支；导入的旧备份同样经这些脚本升级。

## 必守规则

改代码前先看这里；理由与细节在代码注释与 `docs/architecture.md` 里。

- 整个面板在 `/<面板路径>/` 下，其余一律 404；唯一例外是订阅端点 `/sub/<令牌>`，无效请求的 404 与不存在的路径完全相同
- 账号还是默认凭据（`admin/admin`，首次启动与 `reset-admin` 之后）时，除读账号、改账号、登出外的端点一律 403 `credentials_change_required`（`httpapi.server.require`），改账号必须同时换掉用户名与密码；新增端点默认就受它管，不要绕开。标记存在 settings 表（`auth.must_change_credentials`）
- 登录之后不再有二次验证（请求体不带 `password`/`code`，`decodeJSON` 拒绝未知字段）。改账号、2FA、Token 管理及多数写入端点用 `requireSession`（API Token 403）；multipart 端点另外必须用 `requireXHR` 防 CSRF
- 秘密只写不读：凭据、私钥不进响应、日志、错误信息；要落库的用 `internal/secret.Box`（主密钥 `secret.key`，备份必带）
- 改核心配置：在同一个 `store.WithTx` 里改库并 `Manager.Apply`，失败整体回滚。锁顺序固定为 SQLite 写锁 → Manager 串行锁；`Builder.Build` 只读
- 没用到某功能时生成的 `config.json` 应逐字节不变（有测试盯着）
- 订阅与出站一律校验证书，不写 `insecure`/`skip-cert-verify`
- 加协议要同时改：`inbound.specs`、`core.inboundKinds`、`share.linkers`、`singBoxProtocols`、`clashProtocols`（v2ray 订阅直接用 `share.linkers`）
- 增删改 API 端点必须同步 `internal/httpapi/openapi.yaml`，否则测试失败
- 界面文案中英两份都加；后端新增的目录文字（类型、字段、条件、通知等）在 `web/src/locales/en/backend.ts` 补译文
