# 架构

## 目录结构

```
cantabox/
  cmd/cantabox/main.go        入口，只负责调用 app
  internal/
    app/                   依赖组装与启动/关闭（唯一知道所有模块的地方）
    config/                面板自身配置（监听地址、数据目录、面板路径）
    store/                 SQLite 访问、建表（schema.sql）与按库版本升级（upgrade/N.sql），每个模块一个 repository 文件
    auth/                  登录、会话、2FA、限速、API Token
    turnstile/             登录页的 Cloudflare Turnstile 人机验证：站点密钥与秘密密钥（只写不读，经 secret.Box 加密）、向 Cloudflare 校验令牌
    core/                  sing-box 进程管理、配置生成、校验、应用与回滚
    inbound/               入站 service
    portfwd/               Hysteria2 端口跳跃的端口转发：整表重建面板独占的 nft 表，把一段 UDP 端口重定向到入站端口
    user/                  用户 service、配额判定
    traffic/               流量采集、累计、历史
    conns/                 在线连接：列出、断开、按用户断开（数据源由 core 经 Clash API 实现）
    health/                入站端口健康检查：核心是否在监听每个启用入站的端口，连续失败才告警
    diag/                  体检：解析、证书、Cloudflare 套壳、监听与连通的判定，结果是原因码与跳转目标
    agent/                 诊断助手的 AI 对话：设置（Key 只写不读）、OpenAI 兼容客户端、只读工具与调用循环、发给模型之前的打码、记忆与定时整理
    share/                 分享链接（纯函数，每协议一条；二维码在前端生成）
    settings/              设置页的四项设置：节点地址、面板基础域名、面板端口、面板路径（PROXY protocol 只走环境变量，核心二进制由核心版本管理，都不在设置里）
    panelhttps/            面板端口上的 HTTPS：同一个端口按首字节区分 TLS 与明文（嗅探监听器），握手时按基础域名从证书表里现找证书，有证书时把用基础域名访问的明文请求 307 到 HTTPS
    sysinfo/               服务器状态
    faillog/               后台循环的失败日志去重（同一种失败只记一次，恢复时记一条）
    logbuf/                日志页的环形缓冲区（面板 slog 与 sing-box 输出共用）、级别、清洗与脱敏
    subscription/          订阅
    rules/                 订阅的分流表（默认表、托管行与 Service）、规则集目录、规则集的每日下载、转换与缓存
    cert/                  证书
    backup/  notify/       备份、通知
    telegram/              Telegram Bot API 的共用客户端（通知通道与 Bot 共用，token 不进错误与日志）
    tgbot/                 Telegram Bot：长轮询、白名单、命令与二次确认
    route/                 出站（字段定义、校验、引用与环检测）、路由规则（条件定义、校验、排序、兜底出站、用户条件）与 DNS（服务器、DNS 规则、全局设置；与出站互相引用，所以在同一个包、同一个事务里检查）；WireGuard 出站（Warp）也是这里的一种类型
    warp/                  Cloudflare Warp 的注册客户端（未公开的外部接口隔离在这里，route 经小接口 `WarpRegistrar` 调用，测试换成假的）
    httpapi/               路由、handler、中间件、错误映射
  web/                     Vue 3 + shadcn-vue（reka-ui、Tailwind CSS v4）+ TypeScript
  deploy/                  Docker 镜像的入口脚本（Dockerfile 与 compose.yaml 在仓库根目录）
  scripts/                 install.sh（及其冒烟测试）、systemd 单元；`make release` 把它们与面板、核心打成安装包
  docs/                    guide.md（使用指南，也经 embed.go 嵌进二进制给诊断助手）、architecture.md（本文）、screenshots/（README 的截图，中英各一份，用演示数据拍的）
```

## 分层规则

- `httpapi` → service（`inbound`/`user`/...）→ `store`，依赖只向下。
- service 需要的外部能力（数据库、sing-box、时钟）用**使用方定义的小接口**表达，由 `app` 构造时注入。
- 模块之间只通过接口交互，不读对方内部类型；需要共享的数据结构放在被依赖模块的公开类型里。
- 只有 `core` 知道 sing-box **服务端**配置的 JSON 结构；sing-box **客户端**配置（订阅的一种格式）由 `subscription` 生成。两者是不同的结构，互不引用：订阅不认识 `core.Builder`，`core` 也不认识订阅格式。其他模块不拼 sing-box 的 JSON。
- 全局可变状态一律不用，`context.Context` 贯穿调用链。

## 数据模型（概要，具体字段见 `internal/store/schema.sql`）

库版本记在 SQLite 文件头的 `user_version` 里（代码要求的版本是 1 加 `store/upgrade/` 里的脚本数）。`DB.Init` 在启动时：空库按 `schema.sql` 建表；版本低的在一个事务里依次执行缺的 `upgrade/N.sql`，失败整体回滚；版本比代码高（面板被换回了旧版本）就拒绝启动，以免写坏库。导入备份时 `store.OpenRestore` 对暂存的那份库做同样的事，出自更新面板的备份报 `backup_too_new`。面板自更新失败回滚时连库一起换回更新前的快照，所以旧版本不会遇到被新版本升过的库。

| 表 | 用途 |
|---|---|
| settings | 键值形式的面板设置 |
| admin | 唯一管理员：用户名、密码哈希；TOTP 三列：`totp_secret`（base32 明文，需还原才能算验证码）、`totp_enabled`、`totp_last_step`（最近接受的时间步，防重放） |
| sessions | 登录会话：会话令牌的 SHA-256（`id_hash`）、创建与到期时间（随使用顺延） |
| api_tokens | API Token 的哈希与备注 |
| inbounds | 入站：协议、名称、端口（全局唯一）、启用状态、`node_address`（该入站自己的节点地址，空串沿用全局）；`listener` / `tls` / `transport` / `options` 各一列 JSON（结构见 `internal/inbound`） |
| users | 用户：名称（唯一）、启用（管理员开关）、配额、到期、重置日、订阅 token（明文）、`suspended`（配额判定算出的暂停原因，与 enabled 互不影响） |
| user_inbounds | 用户在某入站下的凭据（uuid/密码，协议用不到的为空串）；对用户和入站都级联删除 |
| traffic_totals | 用户当前周期累计上下行（采集器按增量累加，重置日清零）；`reset_at` 是这份累计的起点 |
| traffic_daily | 按天汇总，用于历史图表，不随重置清零 |
| certs | 证书记录与状态 |
| outbounds | 出站：`tag`（唯一，即 sing-box 标签与引用名）、`type`、`options`（一列 JSON，结构见 `internal/route`）；内置的 direct 不在表里。分组成员与 detour 按 tag 引用其他出站，存在 JSON 里，删除与改 tag 时由 `route` 在事务里检查引用。`sealed_key` 是 WireGuard 私钥经 `secret.Box` 加密后的 base64，单独一列、不进 `options` 与 API；生成配置时 WireGuard 写进 sing-box 的顶层 `endpoints`（与出站共用 tag） |
| route_rules | 路由规则：`position`（顺序，重排时整体改写）、`name`（备注）、`enabled`、`match`（一列 JSON，结构见 `internal/route` 的 `Match`；入站与用户按 id，用户条件在配置里是 `auth_user: <用户名称>`）、`action`（route/reject）、`outbound`（tag，reject 时为空）；兜底出站记在 settings 的 `route.final`（缺省 direct）。引用的出站、入站与用户存在 JSON 里，删除（出站还有改 tag）时在事务里检查，被引用的 409 |
| dns_servers | DNS 服务器：`tag`（唯一，即 sing-box 标签与引用名）、`type`（https/tls/udp/tcp）、`options`（一列 JSON，结构见 `internal/route` 的 `DNSOptions`；detour 按 tag 引用出站，domain_resolver 引用其他服务器）；内置的 local 与 fakeip 不在表里 |
| dns_rules | DNS 规则：与 `route_rules` 同形（`position`、`name`、`enabled`、`match`、`action`），去向列是 `server`（DNS 服务器 tag，reject 时为空）；全局设置（兜底、策略、接管、FakeIP）是 settings 里一个键 `dns.settings`（JSON） |
| sub_rules | 订阅的分流表（设置里的「订阅规则管理」）：`position`（顺序，重排时整体改写）、`type`（RULE-SET/DOMAIN/GEOIP/MATCH）、`value`（RULE-SET 是 Loyalsoldier 规则集名，MATCH 为空）、`target`（proxy/direct/reject）、`enabled`；`(type, value)` 唯一，都没有 CHECK，规则在 `rules.Service` 里校验。默认行由 `schema.sql` 与 `upgrade/2.sql` 灌入，必须等于 `rules.Table()`（`TestSubRulesSeedMatchesTable` 盯着，「恢复默认」用的就是 `Table()`）。恰有一行 `MATCH`（兜底）且在最后，不能关、不能删、不能挪，由 `rules.Service` 保证；读的一侧（`Service.Table`）对手工改库弄丢它也照样补上走代理的兜底。自定义规则不在这张表里，仍是 settings 的 `subscription.custom_rules`，永远排在表前面 |

## 关键流程：应用配置

任何会改变 sing-box 行为的修改（入站、用户、证书、路由）都走同一条路径，由 `core.Manager.Apply` 实现：

1. 各模块修改数据库（同一事务）。
2. `core.Builder` 从数据库完整生成候选配置。
3. 写到临时文件，执行 `sing-box check`，失败则丢弃并把错误返回给调用方，数据库事务回滚。
4. 备份当前生效配置，原子替换。
5. 重启 sing-box（不用 SIGHUP 重载：实测同样断开连接，且新配置启动失败会让进程退出），在限定时间内确认进程就绪并稳定。
6. 健康检查失败：恢复备份、重启，并把失败原因返回。

`Start`/`Restart`（含面板启动时的那一次）有一个明确的例外：从数据库生成的配置没能激活（生成、校验或健康检查失败）且核心没在运行时，`Manager` 会退回磁盘上最近一份可用的 `config.json` 把核心拉起来，错误照常返回并记入状态。这是对"数据库是唯一真相来源"的有意破例，目的是数据库里的配置出了问题时代理仍能继续服务；此时运行中的配置与数据库不一致，修好后下一次 `Apply` 或重启会从数据库重新生成并覆盖它。`Apply` 不做这种回退，失败就回滚事务。

## 关键流程：流量采集

按用户统计流量依赖 sing-box 的 V2Ray API（编译 tag `with_v2ray_api`，官方发行版没有，所以面板要求自编译核心，见 `make core`）。

1. `Builder` 在核心支持（`core.Features`，从 `sing-box version` 解析）且已分配统计端口（settings 键 `core.stats_port`）时，写入只监听本机的 `experimental.v2ray_api`，统计所有启用用户（sing-box 里的用户名就是用户的名称，统计与在线连接再按名称对回用户 id）；核心不支持就不写这一节，面板照常工作、只是没有流量。
2. `traffic.Collector` 每 10 秒经 `Source`（`core.StatsSource`，用手写的最小 gRPC 客户端调 `QueryStats`）读各用户的累计值，`diff` 换算成增量：核心重启（Epoch = 进程 PID 变了）后计数从零开始，当前值全算新增；同一次运行里相减，变小按重置处理。
3. 入账成功后基线才前进，`store.Traffic.Record` 在一个事务里累加 `traffic_totals` 与 `traffic_daily`；面板关闭时先补读一次，再停核心。
4. `GET /api/v1/traffic` 返回累计值，以及数据源现在是否可用（`unsupported` / `not_running`）。`GET /api/v1/traffic/history?range=7d|30d|90d|12m` 由 `traffic.Service.History` 从 `traffic_daily` 汇总出按天或按月的序列（总量与按用户，缺的日子补零）。

`core` 实现 `traffic.Source`，`store` 实现 `traffic.Store`，`traffic` 不认识 sing-box，`core` 不认识入账规则。

## 关键流程：在线连接

1. 核心带 `with_clash_api`（`Features.ClashAPI`），并且 settings 里有 `core.clash_api_port` 与 `core.clash_api_secret` 时，`Builder` 写入 `experimental.clash_api`。端口与密钥由 app 首次启动时选定，只监听 127.0.0.1。
2. Clash API 的连接不带用户，所以 Supervisor 把核心的每一行输出交给 `core.ConnUsers`（`OnLine`）。它用日志 id 把"来源"那一行与"用户"那一行配起来，记下"入站 tag + 来源地址 → 用户"，用两代有界表存。
3. `core.ConnSource`（实现 `conns.Source`）调 `GET /connections`，按入站 tag 与来源地址查出用户，`DELETE /connections/{id}` 断开单条连接。`conns.Service` 负责排序、"不存在就 404"与按用户断开，不认识 sing-box。

## 关键流程：入站端口健康检查

`health.Service`（`Run` 每 30 秒一轮，结果缓存，API 只读缓存）经三个小依赖工作，`app/health.go` 接上：要检查的入站（启用的，Naive 要有生效的用户）来自 store，核心状态来自 `core.Manager`，本机网络 `health.Net`（`HostNet`，gopsutil 只在 `host.go`）。核心没运行、没装或刚启动（宽限 15 秒）时不检查。判定是纯函数 `decide`：核心进程的 socket 表里有这个端口即 ok；没有时才探测（TCP 拨号、UDP 试绑）——没人占是 `not_listening`，被占且读得到核心的 socket 表是 `occupied_by_other`，读不出是 `unknown`（不算失败）。`tracker` 数连续失败，够 3 次发一次告警、好了发一次恢复，经 `OnChange` 交给 `app/notify.go` 的 `inboundAlert` 变成通知事件；health 不认识 notify。

## 关键流程：体检

`POST /api/v1/diagnostics`（只认会话）→ `diag.Service.Run`。`diag` 只做判定，经三个接口取数据：`Source`（面板设置、启用的入站、证书记录、健康检查的缓存，`app.diagSource`）、`Net`（解析、本机地址、TLS 握手，`diag.HostNet`）、`Prober`（经节点访问外网，`app.diagProber`）。对象之间并发（上限 4），单项超时只影响自己，整次最长 45 秒，到期还没查完的项是 `timed_out` 而不是失败。面板要停下时进行中的体检随之取消（`app.untilStopped`），否则 `Shutdown` 会等到超时。

连通测试：`subscription.ProbeConfig` 用订阅同一套出站生成只含一个节点的客户端配置（去掉端口跳跃范围，本机发出的包不经转发规则），`core.Manager.Fetch` 写进 0600 临时目录后执行 `sing-box tools fetch`，用完即删。

后端只返回原因码、参数与跳转目标，文字在前端 `locales/*/diag.ts`。跳转目标是一份固定清单：`diag.LinkTargets` 与 `web/src/utils/panelLinks.ts` 的 `PANEL_TARGETS`（测试盯着两边与文案一致）。

## 关键流程：AI 对话

`POST /api/v1/agent/chat`（只认会话）带着页面上的对话（只有用户与助手的话），`agent.Service.Chat` 不存对话：

```
系统提示词（要求 + diag 原因码文案 + 使用指南）+ 历史
  └─▶ Chat Completions ──要调工具──▶ 工具（经 agent.Panel 读现状）──▶ view 类型 / 打码 ──▶ 结果追加进消息，再请求
                       ──直接回答──▶ 结束          至多 8 轮，第 9 次请求带 tool_choice=none
```

发给模型的内容只从 `agent` 出去，两道限制：工具结果按 `tools.go` 里的 view 类型逐字段抄（领域类型以后加的字段默认出不去）；日志与错误原文经 `redact.go` 打码（凭据样式的串、用户名、非管理员自己的域名与地址）。新增工具或字段要过这两道，`TestToolsLeakNoSecrets` 盯着。模型对面板没有任何写操作可用，唯一能写的是自己的记忆。

系统提示词里的原因码含义直接取前端的 `locales/zh-CN/diag.ts`（`web.DiagCopy`），使用指南取 `docs/guide.md`（`docs.Guide`），都不另抄一份。

响应是事件流（`start`/`step`/`result`/`answer`/`error`），第一个事件之前的错误仍是普通的 HTTP 错误；模型思考时每 20 秒发心跳。面板要停下时进行中的对话随之取消（`app.agentUntilStopped`）。前端只把 `panel:<目标>` 解析成链接（`utils/answer.ts`），不用 `v-html`。

记忆（`agent/memory.go`，缺省关）是 `settings` 表里的一份纯文本，一行一条。开着时它整份进系统提示词（注明是可能过时的参考、不是指令），工具清单多一个 `remember`。写入有三处：这个工具、设置页的整体替换、`Service.Run` 的定时整理（内容有变化且距上次一天以上才请求模型；整理前的版本留一份）；都过 `checkMemory`（单条与总长上限、拒收凭据样式的串），读改写在同一把锁里；设置页保存带上改之前的全文，对不上返回 409，整理期间内容被改过就丢弃结果。

## 关键流程：配额与到期

`user.Evaluate` / `user.PeriodStart` 是纯函数，规则（到期、超额、重置日与月末）都在它们里面。`user.Service.Enforce` 每 15 秒按当前时间与 `traffic_totals` 判定：先用只读查询看有没有要改的，有才进事务重算，在同一个事务里清零跨过重置日的周期、写 `users.suspended`，暂停状态有变化时 `Apply` 一次（核心只重启一次）。创建与编辑用户走同一段判定，所以调高配额、续期当场恢复。暂停与管理员的 `enabled` 开关是两个状态，配置里只有两者都放行的用户。

## 关键流程：登录人机验证

两个密钥（settings 表的 `login.turnstile.site_key` 与加密后的 `login.turnstile.secret`）都配了才开启，缺省关闭、登录行为不变。开启（保存密钥）有两个前提，由 `app.turnstilePrerequisites` 判断、经 `Config.Missing` 注入（turnstile 不认识面板 HTTPS 与设置）：面板此刻在用证书提供 HTTPS（`panelhttps.Status` 是 `on`），且设置了面板基础域名、它是域名而不是 IP（Turnstile 的 Widget 绑定域名，IP 用不了）；缺哪个保存就 409 `turnstile_prerequisites`，`GET /account/turnstile` 的 `missing` 列出缺的。前提只在保存时检查，已开启的之后关掉 TLS 或改域名不会锁死登录页，也随时能关。登录页在登录之前取 `GET /auth/options`（不鉴权，只有公开的站点密钥）决定是否渲染 Turnstile 组件；`POST /auth/login` 外面包一层 `requireHuman`，开启时要求请求头 `X-Turnstile-Token` 并向 Cloudflare 校验，没过就 403 `challenge_failed`，连不上 502 `challenge_unavailable`。这道关卡在登录限速之前：机器人既猜不了密码，也耗不掉管理员自己的限速额度。令牌只能用一次，所以带两步验证码的第二次提交也要换新令牌（前端每次提交后 reset 组件）。保存密钥时先拿它向 Cloudflare 试一次（假令牌的答复分得清"秘密密钥不对"），站点密钥是否配对无从验证，写错了登录页进不去时用 `cantabox reset-admin` 关掉它（同时会打印一行说明）。

登录的密码哈希（argon2，每个约 19 MiB 内存）同时最多 4 个，超出的排队至多 3 秒、排不上返回 429：按 IP 的限速挡不住大量不同来源，没有这道总量上限，小内存的服务器会被登录请求撑爆。

## 关键流程：分享链接与设置

`share.Build` 是纯函数：入站 + 节点地址 + 用户在该入站下的凭据 → 链接，每种协议一条记录（`linkers`）。`share.Service` 只负责选用户、读入站与绑定（`share.Source`，由 `app` 用 store 实现）和决定节点地址（`share.Hosts`，由 `settings.Service.NodeHost` 实现）。`share` 不认识 sing-box 配置，也不认识设置的存储。

分享链接是整个 API 里唯一吐出用户凭据的出口，所以 `POST /share-links` 只认登录会话。登录之后不再有二次验证（见 CLAUDE.md“登录之后不再有二次验证”一条）；`settings.Service.Update` 仍先做不运行程序的文件检查，再运行核心二进制校验。

## 关键流程：订阅

客户端定时拉取 `/sub/<令牌>`（`httpapi` 的路由，不走面板鉴权）。它有意放在面板路径之外：订阅地址会发给每个用户，不能顺带泄露面板入口；无效令牌与面板之外任何路径一样是默认的 404。`subscription.Service.Render` 按令牌找到用户（停用即 404），用 `share.Nodes` 取他在启用入站下的节点（`share.Node` 是与客户端格式无关的节点模型，分享链接与订阅共用），先用 `Renderer.Unsupported` 滤掉这种格式表示不了的节点（记一次日志，不让整份订阅失败），再交给一个 `Renderer`（每种客户端格式一个实现，都在 `subscription` 里，`renderers` 表登记）渲染成字节与内容类型；渲染器的输入是与格式无关的 `Profile`：节点，加上这个订阅能用的规则集地址、分流表与管理员的自定义规则（两种带分流的格式都照 `Profile.Table` 渲染，它由 `rules.Service.Table` 给出：`sub_rules` 里启用的行，兜底恒在最后；管理员没改过时就是默认表 `rules.Table`，输出与改动前逐字节一致；兜底走直连或拒绝时，sing-box 写成最后一条没有条件的规则；代理组只有 `proxy` 与 `auto` 两个；设置里 Clash 语法的自定义规则存在 settings 的 `subscription.custom_rules`，由 `rules.ParseCustom` 解析成与分流表同样的行，排在表前面，渲染器表示不了的类型略过）。渲染之后，有节点时再与这种格式的订阅模板（settings 的 `subscription.template.<格式>`，sing-box 是 JSON、Clash 是 YAML）合并（`subscription.applyTemplate`：对象递归合并、列表模板在前接起来、其余以模板为准）；v2ray 没有模板。节点地址只在用户真有节点时才取。`subscription` 经 `Store`（`app` 用 store 实现）读数据、经 `Settings`（`settings.Service`）取节点地址与面板对外地址（`settings.Service.PublicURL`：基础域名加这次启动的面板端口，面板在用证书时是 https，默认端口省略），不认识 sing-box 服务端配置。订阅地址等于凭据，与分享链接一起只经 `POST /share-links` 给出。

浏览器打开订阅地址时给的是详情页（`httpapi.serveSubscriptionPage`）：没有 `?format=` 参数且 `Accept` 含 `text/html`（浏览器导航的固定行为，订阅客户端都不发）才给，响应带 `Vary: Accept`。页面是前端的第二个入口 `web/sub.html`（`web/src/sub/`，与面板共用组件、文案与 `assets/` 里的共享块），送出时在 `<head>` 后注入 `<base href="/sub/<令牌>/">` 与 `<script type="application/json" id="sub-data">`（`subscription.Service.Info`：用户名、状态、本周期用量，口径与 `Subscription-Userinfo` 共用 `subscription.info`；`encoding/json` 的转义让用户名跳不出脚本元素）。相对的资源路径因此落在 `/sub/<令牌>/assets/<文件>`（同样只凭令牌，`handleSubscriptionAsset`），不引用面板路径下的那份。没构建前端（没有 `sub.html`）时照旧给订阅。

规则集由面板缓存、经 `/sub/<令牌>/rules/<文件>` 提供给客户端，而不是让客户端直连上游：上游（GitHub）在大陆常被墙，客户端却要在连上代理之前下载它。分流表引用的是 Loyalsoldier/clash-rules 的规则集（目录 `rules.Catalog` 共 13 个，上游只有 yaml 文本；默认表用其中 11 个，`gfw`、`tld-not-cn` 管理员可以自己加）：`rules.Updater` 只下载分流表里启用的规则集（`rules.Service.RuleSets`，改了表经 `Changed()` 立即检查一次，所以新加的马上下载、关掉的不再更新），每天本地 3 点（缓存缺失时立即）下载 yaml，原样给 Clash，转成 sing-box 的源格式 JSON 后交给核心 `sing-box rule-set compile`（`core.Manager.Compile`）编成 srs；服务端路由规则引用的 geosite（同一批域名集）与 geoip（Loyalsoldier/geoip 的 srs）一并保鲜。失败只记日志、保留旧文件；yaml 已更新而编译失败时，下一小时用缓存的 yaml 重试，不重复下载。渲染时只有文件已缓存才引用某个规则集，下载地址以面板对外地址（见上）为前缀，没设置时用客户端拉订阅所用的源（`scheme://Host`，协议按 `r.TLS`/`X-Forwarded-Proto` 判断）；没缓存的省略对应的规则（Clash 表末尾的 `GEOIP` 用 mihomo 内置数据，国内流量仍直连），所以规则集的任何故障都不会让订阅失败。

未验证：Clash 订阅没有用 mihomo 实测过（`mihomo -t`）；sing-box 订阅已用 1.14.10 的 `sing-box check` 通过，规则集用 `rule-set decompile` 确认能还原。

## 关键流程：服务器状态

`sysinfo.Sampler` 在后台每 2 秒经 `Source`（`HostSource`，gopsutil）读一次原始读数（累计 CPU 时间、内存、数据目录所在磁盘、各物理网卡累计字节、开机时长），由相邻两次读数算出 CPU 占用与网络速率（纯函数 `compute`，网络按物理网卡逐块相减再求和），缓存最新快照；`GET /api/v1/system` 只读缓存，请求不触发采样。某一类指标读不出来只影响它自己（响应里的 `unavailable` 列出它们）；五类全部读不出来时快照返回 `ErrUnavailable`（503 `metrics_unavailable`），不给旧数字；原因只在采样器的日志里记一次；第一轮采样完成前返回 503 `not_ready`。sing-box 的状态与版本由 `GET /core` 提供，不在这里。

## 关键流程：备份与恢复

备份是 tar.gz：清单、数据库快照（`store.DB.Snapshot`，`VACUUM INTO`）、`secret.key`、`certs/`，可选用口令整体加密（`backup/crypt.go`）。`backup` 只认识文件系统与两个小接口：`Database`（快照，`*store.DB` 实现）与 `Preparer`（检查并改写暂存的库，`app.prepareRestore` 组合 `store.OpenRestore` 与 `DB.PrepareRestore`）。

导入不在运行中的进程里替换数据：运行中的进程持有打开的数据库、certmagic 的缓存、读进内存的主密钥与各个监听器，逐个热替换很难一致。所以：

1. 校验并解包到 `<数据目录>/backup-work/staging-*`，`Preparer` 检查它确实是面板的库（`quick_check` 加 `settings` 表）、清掉会话、把证书记录里的绝对路径改到本机的证书目录。
2. 把当前数据另存成 `backups/pre-restore-<时间>.tar.gz`。
3. 暂存目录原子改名成 `backup-work/pending`（"待恢复"的标记），调用 `Restart`：`app.Run` 走与 SIGTERM 相同的优雅关闭并返回 `app.ErrRestart`，`main` 用 `syscall.Exec` 重新执行自己（PID 不变；失败则非零退出，交给 Docker/systemd 的重启策略）。
4. 新进程在打开数据库之前调用 `backup.ApplyPending`：先把现有的库（含 -wal/-shm）、`secret.key`、`certs/`、`core/config.json*` 挪进 `old.partial` 再改名成 `old`，然后把 `pending` 里的逐个改名到位，最后删掉工作目录。每一步都可以重做，中途崩溃后再启动从断点继续。之后的一切（建表、配置生成、证书托管、面板端口与基础域名）都从恢复后的库开始。

任何一步失败都只影响工作目录，当前数据不变。命令行 `cantabox restore` 走 1–3（不重启），面板下次启动时换上。

定时备份（`backup.Scheduler`）复用同一个导出：到点（每 N 小时，从上一次备份起算；状态存库，所以重启不会重复，错过的在启动 1 分钟后补跑）把归档写进工作目录里一个已 unlink 的临时文件，再交给一个 `backup.Target`（本地目录、WebDAV、S3，注册表里每种一个文件）上传，成功后按保留份数删掉目标上更旧的**定时备份**（只认 `cantabox-backup-<UTC>Z.tar.gz[.enc]` 这个命名）。无人值守时没有人输入口令，所以口令与目标凭据加密存在计划里；它们决定备份去哪、谁能打开。失败写进状态、经 `faillog` 记日志，并交给 `OnFailure`（通知模块的接入点）。它读的是在线快照，与导入互不干扰：导入后的重启会中断进行中的那一次，这一次不记录，重启后按计划补跑。

## 关键流程：面板自更新

只在安装脚本的 systemd 部署下做（`selfupdate.DetectDeploy`：unit 里的 `PANEL_DEPLOY=systemd` 加 systemd 给的 `INVOCATION_ID`）；Docker 的版本就是镜像，只给出宿主机上的命令。服务用户写不了 `/usr/local/bin`（`ProtectSystem=strict`），所以新二进制放在数据目录 `selfupdate/cantabox`，`/usr/local/bin/cantabox` 当启动器：`main` 在打开数据库之前调 `selfupdate.Launch`，发现它就 `syscall.Exec` 过去（带 `PANEL_LAUNCHED=1`，不再转）。

1. 检查：复用 core 的 GitHub 客户端，取设置里仓库的最高正式版，本机架构的包与 sha256 摘要都要有。
2. 更新（在后台）：下载、核对摘要、只解出 `cantabox`、运行它的 `version` 确认能用且版本对。
3. 换上：数据库快照 → 原有的 `selfupdate/cantabox` 硬链接成 `cantabox.bak` → 原子写 `pending.json`（带本进程号）→ 新文件改名到位 → 与备份恢复同一条 `Restart`（优雅关闭后 exec 自己，进程号不变）。
4. 新进程的 `Launch` 读 `pending.json`：进程号是自己，就是这次更新的那次启动，起 2 分钟的看门狗，起来 10 秒后确认（删 pending 是提交点，再删快照与 `.bak`、写成功结果）；进程号不同，说明新版本退出过、被 systemd 重新拉起，就回滚：库换回快照（新版本可能已经改过库结构）、二进制换回 `.bak` 或删掉、写 `rolled_back` 结果，最后删 pending。每一步都可以重做。自更新进行中、或新二进制已换上而面板还没重启时，`selfupdate.Service.Busy` 为真，备份导入据此拒绝（`backup.ErrBusy`）；反过来备份已就绪、等着重启时更新被拒（`ErrBackupPending`）。两者都会换掉数据又重启，交错起来回滚时 `panel.db` 与 `secret.key` 会错配。

结果写在 `selfupdate/result.json`，页面重启后据此显示成功或回滚。重跑安装脚本会删掉 `selfupdate/`。

## 关键流程：通知

通知模块（`notify.Service`）只认识事件与通道，事件源各自给一个很小的回调，由 `app/notify.go` 接上，模块之间互不认识：

- Supervisor 的 `OnExit`（核心意外退出、重启次数用尽）与启动时核心没能起来；
- 证书服务的 `Alert`（签发或续签失败、失败之后的恢复，只在原因变化时）；
- 配额判定的 `OnSuspend`（自动暂停与恢复，事务提交之后）；
- 备份调度的 `OnFailure`；
- 通知模块自己定期检查的两类：资源占用（每 10 秒读服务器状态的缓存）与到期（每小时读证书与用户的到期时间）。

```
事件源回调 ──Emit（入队，立即返回；满了丢最旧）──▶ 队列 ──Run 的协程──▶ 开关 ─▶ 冷却（按 Key）─▶ 通道.Send ─▶ 记冷却与状态
资源检查 ──持续 60 秒越过阈值 / 回落到滞回线以下──▶ Emit
到期检查 ──越过更小的提醒阈值（记录存库）──────────▶ Emit
```

`Emit` 从不阻塞，所以回调可以在 Supervisor、证书事件、配额判定的协程里同步调用，通道卡住（Telegram 连不上、429）也拖不住它们。去重按事件的 Key：同一件事（同一张证书、同一个用户、同一类资源）在冷却时间内只发一次，只有发送成功才记冷却；恢复通知只在之前告警过时才发，并清掉冷却。发送失败的告警（恢复通知除外）按 30 秒×次数退避重试，最多失败 5 次就放弃并计入丢弃数：到期提醒与资源越线都是一次性的，丢了不会再来。冷却在内存里，到期提醒记录在库里（重启不重复提醒）。

通道是注册表（每种一个文件，字段定义驱动前端表单），现在只有 Telegram。凭据与 DNS 凭据、备份目标一样经主密钥加密、只写不读；改通道或凭据只认登录会话，因为它决定告警送往哪里。面板关闭时 `Run` 在核心停止、其他后台循环结束之后才退出，至多再花 3 秒把队列发完。

## 关键流程：Telegram Bot

Bot（`tgbot.Service`）与通知共用一个机器人：Token 由 `app` 从通知通道取（`notify.Service.Credential`），HTTP 由 `internal/telegram` 做，tgbot 自己不存 Token、不拼请求。它用长轮询而不是 webhook，所以不需要任何对外的入口：

```
Run ──设置开着且白名单非空、Token 可用──▶ getUpdates(offset=-1, timeout=0)  丢掉积压，只记住最后一条
    ──▶ getUpdates(offset, 25 秒) ──每轮后重读设置（关了 / Token 换了 → 结束这次会话）
          └─ 每条更新 ─▶ screen：私聊、chat=from、在白名单、不是转发/编辑 ─否→ 静默（白名单外的私聊只记限频的 Debug）
                          └─是→ 限频 ─▶ 命令 ─▶ 只读查询（Users.List / System.Snapshot / Core.Status）
                                             └ /disable、/enable ─▶ 发确认码（30 秒，一次性）─▶ /confirm ─▶ Users.SetEnabled
                                                                                                 （同一事务改库并 Apply）
失败：5xx / 网络 ─▶ 指数退避（≤60 秒）；401/404 ─▶ 停止轮询（rejected），等 Token 换了或设置重新保存
```

tgbot 经使用方定义的小接口取数据（`Users` 由 `user.Service` 实现，`System` 由 `sysinfo.Sampler` 实现，`Core` 由 `app` 把 `core.Status` 换成 `tgbot.CoreStatus`，因为 tgbot 引用 core 会成环），只看得到名称、状态、用量、配额与到期，回复里不可能出现凭据。启停用户与网页走同一条 `SetEnabled`，所以面板关闭时 Bot 在核心停止之前退出。白名单里的人能启停用户，所以只认登录会话、白名单上限 5 个。

## 关键流程：日志

两个来源各一个 `logbuf.Ring`（`app` 里建，有界、只在内存），`logbuf` 不认识 store 与 core，接线在 `app`：

```
slog ──logbuf.Handler（tee：截断、按键名脱敏）──▶ 面板 Ring ──▶ stderr Handler      （共用一个 slog.LevelVar）
sing-box stdout/stderr ──Supervisor 逐行：Clean、parseLogLine 取级别去前缀──▶ 核心 Ring

Ring.Add（不阻塞：分配序号，非阻塞地唤醒订阅者）
   └─ SSE handler：Subscribe ─▶ 起点（Last-Event-ID 续传 / 回放最近 tail 行）─▶ 醒来就 After(seq) 取、按显示级别过滤、写并 Flush
                    落后超过容量 ─▶ event: missed；空闲 20 秒 ─▶ ": ping"；写期限 30 秒 ─▶ 丢掉不读的客户端
```

写日志的一方从不等读的一方：唤醒通道容量 1、多次写合并，读的一方按序号自己取，所以慢客户端只会丢行（`missed`），不会拖住 slog 或核心输出的读取（核心的管道读不动会卡住 sing-box）。被显示级别过滤掉的行也发出它的 id，客户端的 Last-Event-ID 因此总是最新的，重连从那之后接着发。

"产生什么级别"是两个设置：面板的写进 `LevelVar`，立即生效；核心的由 `Builder` 写进配置的 `log.level`，改动在同一个事务里 `Apply`（重启核心），与入站、用户的写入同一套锁序与回滚。"显示什么级别"只是流的参数。面板关闭时先关缓冲区（流随之结束）再 `Shutdown` HTTP 服务。

## 关键流程：面板端口上的 HTTPS

面板只有一个监听端口，明文 HTTP 与 HTTPS 共用它，不再有单独的 HTTPS 端口、开关与手选证书（`panelhttps`）：

```
net.Listen ─(PANEL_PROXY_PROTOCOL 时 proxyproto 先剥头)─▶ sniffListener ──每条连接一个协程：Peek 第一个字节──┬─ 0x16 ─▶ tls.Server 握完手 ─▶ *tls.Conn（Request.TLS 非空）
                                                                                                         └─ 其他 ─▶ 明文 bufConn
                                      ▼ 同一个 http.Server、同一个 handler（面板路径隔离与 /sub 的例外在两种连接上完全一致）
Handler：Request.TLS == nil 且没有 X-Forwarded-Proto 且 Host == 基础域名 且找得到证书 ─▶ 307 到 https://<原 Host><原 URI>
```

握手时 `GetCertificate` 现读设置里的基础域名，SNI 不是它（别的域名、IP、不带 SNI）就直接拒绝握手、不出示证书（否则浏览器只弹证书不匹配的警告，点继续就进了面板），是它才让 `Store.CertFor` 在证书表里找已签发且覆盖它的证书（精确域名优先于泛域名；`cert.Cert.Covers`），文件由 `keyPair` 缓存并在每次握手时 stat 一下，所以改域名、签发、续签、手工换文件都立即生效，不用重启。没有证书时握手失败而明文照常可用：首次登录、申请证书这条路不会被锁住，证书过期或配错也一样。重定向用 307（浏览器不缓存，证书没了之后不会被带去一个打不开的地址），只对用基础域名访问的明文请求，用 IP 访问不受影响；前置代理已终止 TLS 的（带 `X-Forwarded-Proto`）不重定向，免得循环。`Status`（off / no_cert / on / error）经设置的响应给前端。面板端口改动保存后重启生效，其余都是实时的。

## API 约定

- 路径：`/<面板路径>/api/v1/...`（缺省 `/cantabox/`，可在设置里改），JSON。订阅端点 `/sub/<令牌>`（及其规则集文件 `/sub/<令牌>/rules/<文件>`、详情页资源 `/sub/<令牌>/assets/<文件>`）是唯一在面板路径之外的路由，不属于 API。
- 鉴权：会话 Cookie，或 `Authorization: Bearer <API Token>`。
- 错误：统一 `{ "error": { "code": "...", "message": "..." } }`，service 返回带类型的错误，由 `httpapi` 统一映射状态码。
- 文档：手写的 OpenAPI 3.0 在 `internal/httpapi/openapi.yaml`（go:embed 内嵌，`GET /api/v1/openapi.yaml` 提供，会话与令牌都可读；放在包目录里是因为 embed 只能取包下的文件，不在 docs/ 再放一份）。`server.routes` 由路由注册封装 `routeMux` 记录，`openapi_test.go` 据此核对文档与路由双向一致，并核对每个操作的"只认会话"标注与真实行为、错误码清单与源码一致。新增端点必须同步更新这份文档。

## 前端结构

```
web/src/
  api/          与后端交互的类型和函数
  composables/  跨组件的状态与逻辑（useAuth、useServerStatus、useCommandPalette、useSidebarOpen、useThemeMode ...）；定时取数的页面用 usePolling
  components/   通用与页面级组件：StatStrip（列表页顶部的统计带，可点击的单选筛选）、PanelDialog（总览里以弹窗打开日志、备份、核心版本、面板更新的外框）、
                CommandPalette（Ctrl/⌘ K）、RowActions 与 EnableSwitch（行内启停、编辑、删除）、DataTable（宽屏多列表格的外框）、TagTable（出站与 DNS 服务器共用的表格）、RuleList（可拖放排序的规则列表）、
                表单件 FormField、FormDialog、NumberInput、PasswordInput、OptionalSelect、SwitchField，提示 Notice 与卡片 SectionCard、PageHeader，各类对话框与设置卡片
    ui/         shadcn-vue CLI 生成的官方组件（不手改，个别文件头带「改动」说明的是例外）
  layouts/      外壳：AppLayout（官方 Sidebar 加顶栏，窄屏侧栏是抽屉）、AppSidebar（可收成图标栏）、AppNav 与 SidebarSearch；
                nav.ts 是菜单、命令面板与顶栏页名共用的导航清单（分「运行 / 代理 / 系统」三段，新增菜单项与命令面板的动作只改这里），
                useActiveNav 给出当前页对应的菜单项（侧栏高亮与顶栏页名共用）；内容区顶部铺登录页同一张节点网络（NetworkBackdrop 的 calm 模式）；RoutingLayout 是「路由」页（路由规则与 DNS）的标题与页内标签
  utils/        纯逻辑（草稿往返、摘要、列表的筛选与统计、引用说明、错误文案、菜单高亮、命令面板的匹配 ...），配 vitest 单元测试
  sub/          订阅详情页（第二个入口 web/sub.html）：独立的小应用，不装路由、不请求 API，数据由后端注入页面（data.ts 读取）
  views/        页面，一个路由一个文件：HomeView（总览）、InboundsView、UsersView、ConnectionsView、OutboundsView、RouteRulesView、DnsView、CertsView、SettingsView（五个标签：通用、安全与账号、通知、订阅规则管理、订阅模板）、LoginView
  styles/       globals.css：Tailwind 入口与配色令牌（偏紫的 zinc 灰阶，primary 是登录页 aurora 的蓝；CSS 变量，亮色在 :root、暗色在 .dark；组件风格 shadcn Luma 写在 components/ui 的类名里，不在这里）
  lib/          utils.ts（cn，类名合并）
  locales/      界面文案：zh-CN（基准）与 en，按功能分文件；en/backend.ts 是后端目录文字的英文译文
  i18n.ts       vue-i18n 实例、t()、语言选择与切换
  router/
```

菜单（侧栏）分「运行 / 代理 / 系统」三组，出站与路由各占一项，以及可展开的「面板设置」；日志、备份与恢复、核心版本、面板更新不是菜单项，在总览顶部的操作栏里以弹窗打开。列表页（用户、入站、出站、DNS）统一为"统计带（可选）→ 工具栏 → 表格卡"，宽屏是带表头的多列 `DataTable`，手机宽度是名称加说明、操作换到下面的单列。弹窗与命令面板的动作用路由 query 寻址（总览的 `?open=`、用户与入站页的 `?new=1`、设置页的 `?tab=`），页面处理后自己去掉参数，页面不需要认识命令面板。

页面只通过 `api/` 和 composable 取数据；样式只用 Tailwind 工具类和官方令牌（`bg-background`、`text-muted-foreground`……），不写硬编码颜色和间距，状态色只经 `utils/tone.ts`；界面文案一律经 `t()` 取自 `locales/`，源码里不写中文（`locales/hardcoded.test.ts` 盯着）。

## 界面原则

- **暗色为主**：默认暗色主题，亮色可切换，两套都只用官方令牌（`.dark` 下自动切换）保证对比度。
- **配置要简单**：表单分"基础"和"高级"两个选项卡。基础页只放必须由用户决定的字段，其余都有合理默认值；复杂项（传输细节、多路复用、padding、调试选项等）一律放进"高级"。
- **能自动就自动**：密钥、端口、凭据、证书绑定尽量自动生成或自动选择，用户只在需要时才修改。

## 端口策略

面板默认监听 `0.0.0.0:9527`（端口是设置页里的「面板端口」，缺省 9527），直接访问即可用，不依赖前置代理。sing-box 的协议入站由 Docker host 网络直接对外暴露。入站不使用 80/443：

- Hysteria2 的端口跳跃：入站的 `options.port_range`（如 `20000-30000,40000-40100`）写进分享链接与订阅，由 `portfwd` 在宿主机上用 nft（`nat prerouting` 的 `redirect`）转发到入站端口。转发由数据库推出，在入站每次写入时（`app.inboundTx`，先于 sing-box 的 Apply，nft 原子失败则整个写入回滚）与面板启动时整表重建；只有启用的入站有规则。转发只重定向 UDP，所以范围不能盖住其他 UDP 入站（Hysteria2、TUIC）的端口，也不能与其他入站的范围重叠（`inbound.checkHopRanges`），否则会截走它们的流量；面板自己的端口都是 TCP，可以被盖住。需要 nft 命令与 `CAP_NET_ADMIN`（compose 的 `cap_add`、systemd 单元的 `AmbientCapabilities`）；没用到端口跳跃时不调用 nft。
- 入站默认分配随机高端口（面板端口缺省 9527），创建时检测冲突。
- 入站的监听端口就是对外端口，不做端口映射。
- 面板容器用 host 网络（入站端口由用户动态创建，无法预先映射）。面板监听地址缺省是所有地址、端口取设置里的面板端口（改后重启生效，`settings.Update` 保存前用 `app.checkPanelPort` 检查它不与入站、证书验证、核心接口的端口冲突且此刻能监听）；环境变量 `PANEL_LISTEN`（或 `-listen`）显式指定时原样用，端口随它，设置里的面板端口就被锁住（`port_locked`），只想本机可达就设成 `127.0.0.1:9527`。
- 设置里有三项地址：`面板基础域名`（用户访问面板用的域名，订阅链接的前缀由它加面板端口推出，面板 HTTPS 的证书按它找）、`面板端口`，和 `节点地址`（分享链接与订阅里的节点地址，默认是服务器域名）。单个入站可以填自己的节点地址（套 CDN、换域名伪装时与别的入站不同），优先于全局的；留空沿用全局。
- 面板若放在前置代理之后，看到的来源 IP 是转发者，需要真实 IP 的功能（登录限速）依赖可选的 PROXY protocol（默认关，只能用环境变量 `PANEL_PROXY_PROTOCOL` 或 `-proxy-protocol` 开，不是设置项：开错了进不了面板，改环境变量重启即可恢复）。PROXY 头在监听器最底层先剥掉，之后才嗅探明文/TLS，所以两种连接都要求带头。
- HTTP-01 验证缺省由面板在挑战期间临时监听 80 端口（certmagic 的 AltHTTPPort 可改，改的时候 `cert.Config.CheckHTTPPort` 拒绝与面板、核心接口、入站重合的端口）；默认推荐 DNS-01，不依赖 80。

## 部署与 sing-box 二进制

- Docker Compose 为推荐方式，使用 host 网络和单一数据卷。
- sing-box 二进制存放在数据卷的版本目录里（`<数据目录>/core/versions/<版本>+<哈希>/`，当前与上一个版本记在 settings），镜像与安装包只内置一个初始版本，放在 `<数据目录>/core/sing-box`（不存在才放）；面板启动时把它复制进版本目录纳管，原文件不动。核心的升级与回滚只操作数据卷，与镜像版本解耦；`core` 里仍保留「`core.binary_path` 键非空就不做版本管理」的内部逻辑（核心的测试靠它指向假的 sing-box），但设置页与 API 已不提供这个入口，升级脚本 `2.sql` 会清掉库里的旧值。
- 切换版本先用新核心 `check` 当前配置，再在一个事务里改版本记录并重启核心（锁顺序同配置 Apply），健康检查失败则整个回滚、用上一次运行的二进制拉起；保留最近 3 个版本。
- 内置与升级的核心必须带 `with_v2ray_api` 编译 tag（流量统计依赖它），官方发行版不带，需要自己编译；面板用 `sing-box version` 的 `Tags:` 行检测，没有时流量不可用并在界面提示。升级时不带它的核心默认只安装不切换，要管理员显式接受；主路径是上传自编译的核心，发行版来源（GitHub 仓库与资产名模板）也可改成自己发布的仓库。
- WireGuard 出站（Warp）要核心带 `with_wireguard`（用户态网络栈 `with_gvisor`，不建网卡、不需要 root），内置的自编译核心已带上；官方发行版本来就带（源码 `release/DEFAULT_BUILD_TAGS`）。核心不带时含 WireGuard 出站的写入被 `check` 拒绝（422 `config_rejected`，原话是没有编译 WireGuard），面板不另做能力探测。
- Tor 出站：1.14 的核心（1.14.7、1.14.10 都核对过）总是编译了 `tor` 出站（`include/registry.go` 无条件注册；文档里的 `with_embedded_tor` 已没有对应代码），内嵌 tor 没有了，由核心拉起 PATH 里的外部 `tor`，所以不需要编译 tag，但镜像（`apk add tor`）与安装脚本（`ensure_tor`，尽力而为）要装它。`sing-box check` 不检查 tor 是否存在，缺 tor 时是核心启动失败、被 `Manager.Apply` 的健康检查回滚。`data_directory` 固定写相对路径 `tor`（按核心工作目录即 `<数据目录>/core/tor`），不写则每次启动都重新引导 Tor 网络。
