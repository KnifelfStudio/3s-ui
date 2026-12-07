# 订阅规则管理：设计

## 意图

订阅（Clash Meta、sing-box）下发的分流规则现在写死在 `rules.Table()`，管理员只能在它前面追加一段 Clash 语法的文本规则。
要在设置里新增一个标签页「订阅规则管理」，让管理员不改代码、不写文本，就能决定：

- 内置分流表里哪些规则启用（`reject` 也可以关）；
- 每条规则命中后的去向：直连、代理、拒绝；
- 规则的先后顺序；
- 从 Loyalsoldier 规则集目录里增加表里没有的规则集（如 `gfw`、`tld-not-cn`）。

自定义规则（Clash 语法文本）继续作为最优先的规则，永远排在下发规则的最前面，不参与排序；它的编辑入口从「订阅模板」标签挪到本页。

## 目标

- 默认表不改时，两种订阅的输出与现在逐字节一致（有测试盯着）。
- 关掉的规则集不再下载、不再写进订阅；新增的规则集由 `rules.Updater` 及时下载。
- 兜底（`MATCH`）不能关、不能删、不能挪动，只能改去向。
- 一键恢复默认表。

## 非目标

- 不做按用户的规则；不支持自填 URL 的规则集（目录就是 Loyalsoldier 的 13 个）。
- 托管列表里不增删 `DOMAIN`、`GEOIP` 行（想要这类规则用自定义规则）；内置的这几行只能启停、改去向、排序、删除。
- 不改 sing-box 服务端的路由规则；v2ray 订阅不带分流，不受影响。

## 反目标

- 管理员误操作不能让订阅整体失效：没有兜底行就等于没法下发规则，所以兜底行从接口层面就删不掉。
- 规则集不可用（没下载到）不能让订阅失败，保持现有的"省略那一行"行为。

## 约束

- 改表结构必须同时改 `schema.sql` 并加 `upgrade/3.sql`，`TestUpgradeMatchesSchema` 盯着两边一致。
- 新增 API 端点同步 `openapi.yaml`；写端点用 `requireSession`；界面文案中英两份，后端目录文字补 `en/backend.ts`。
- 只影响之后拉取的订阅，不碰 sing-box 核心，因此不需要 `Manager.Apply`。
- 分层：HTTP 层只转换协议，逻辑在 `rules` 的 service，数据在 store，接口在使用方定义。

## 方案

| | 做法 | 取舍 |
|---|---|---|
| A | settings 里一个 JSON 键存整张有序列表，键缺失用默认表 | 不改表结构；但列表整体读写，单行操作粗 |
| **B（选定）** | 新表 `sub_rules`，仿 `route_rules`，逐行增删改与重排 | 单行 API 细；要改表结构、升级脚本、灌默认数据 |
| C | 在写死的表上叠一层覆盖（顺序、关闭、去向），保留文本框 | 最省；自定义规则不能交错、新增规则集难做，达不到范围 |

选 B。自定义规则始终在前，所以它不进这张表，存储沿用 settings 的 `subscription.custom_rules`，没有旧数据迁移问题。

## 设计

### 数据

`sub_rules`：`id`、`position`（重排时整体改写）、`type`、`value`、`target`（proxy/direct/reject，无 CHECK，规则在 `rules` 里校验）、`enabled`；`(type, value)` 唯一。没有 `created_at`：没有任何地方读它。
`type` 取 `RULE-SET`（`value` 是规则集名）、`DOMAIN`、`GEOIP`、`MATCH`（`value` 为空），与现有 `rules.Entry` 一致，`Entry` 加一个 `Enabled` 字段。

默认行由 `schema.sql` 与 `3.sql` 里的 `INSERT` 灌入，内容等于 `rules.Table()`（顺序、去向一致）；一个测试断言新库与升级后的库的这几行都等于 `Table()`，`Table()` 仍是"恢复默认"的来源。库里恰有一行 `MATCH`，且位置最后，由 service 保证。

### 模块

- `rules` 包加 `Service`（目录、校验、增删改、重排、恢复默认），经小接口 `Store` 读写；`Changed()` 通道在写入后通知，`Updater` 与路由规则的 `RoutesChanged` 同样的方式触发一次检查。
- `Updater` 要下载哪些规则集，由"启用的 `RULE-SET` 行"推出（取代 `TableSets()` 的写死），接口形状仿现有的 `Routes.RuleSets`。
- `subscription.Service` 经接口读启用的行（按 `position`），放进 `Profile`（新字段 `Table []rules.Entry`）；`clashTableRules`、`singBoxRouting` 改为用 `Profile` 里的表，而不是调 `rules.Table()`。自定义规则仍排在这张表之前。
- 库里缺 `MATCH`（只可能是手工改库）时，渲染按"兜底代理"处理，不让订阅失败。

### API（`requireSession` 的写端点；读端点 `requireAuth`）

- `GET /subscription-rules`：行列表，加规则集目录（名、行为、默认去向、是否已在列表里）。
- `POST /subscription-rules`：从目录增加一个规则集行（追加在 `MATCH` 之前，默认去向取目录默认值）。
- `PUT /subscription-rules/{id}`：改 `target`、`enabled`；`MATCH` 的 `enabled` 不接受 `false`。
- `PUT /subscription-rules/order`：重排；服务端把 `MATCH` 固定在最后。
- `DELETE /subscription-rules/{id}`：删一行；`MATCH` 409。
- `POST /subscription-rules/reset`：恢复默认表。
- 自定义规则的两个端点不变。

### 界面

设置页第五个标签「订阅规则管理」（`nav.rules`，菜单子项同步加）。

```
订阅规则管理
┌ 自定义规则 ──────────────────────────────┐
│ 优先于下面所有规则                         │
│ [ 文本框 ]                      [保存]     │
└──────────────────────────────────────────┘
┌ 分流规则 ────────── [添加规则集] [恢复默认]┐
│ ⠿ ☑ applications  进程名（桌面端）  [直连▾] 🗑 │
│ ⠿ ☑ reject        广告、追踪        [拒绝▾] 🗑 │
│ ⠿ ☑ google        …                 [代理▾] 🗑 │
│ …                                          │
│ 🔒 ☑ 兜底（未命中的流量）            [代理▾]   │
└──────────────────────────────────────────┘
```

行可拖动排序、开关启停、下拉改去向；宽屏用 `DataTable`，手机宽度是单列；复用 `RuleList`（若不够通用就抽出通用部分）、`RowActions`、`EnableSwitch`、`FormDialog`。`GEOIP` 行带一句提示：sing-box 订阅没有这类内置数据，会略过。「订阅模板」标签只剩两个模板卡片。

### 测试

- `rules.Service`：表驱动校验（`MATCH` 不能删、不能关、始终最后；重复的规则集；未知规则集；非法去向；重排）。
- 渲染：默认表逐字节与现在一致；关闭、改去向、排序、新增规则集（`gfw`）、自定义规则始终在最前。
- `Updater`：要下载的规则集随启用状态变化。
- 种子：新库与升级后的库的默认行等于 `rules.Table()`。
- `openapi_test` 与 `hardcoded.test.ts` 照常盯着；前端只给有逻辑的 composable 与工具函数写 vitest。

### 文档

同步更新 `docs/architecture.md`（数据模型、订阅流程、前端结构）与 `docs/guide.md`（新标签的用法）；`CLAUDE.md` 里"写死的分流表"相关表述若有，一并改。

## 留给实施者

- `RuleList` 复用还是抽出通用部分，由代码决定。
- 目录里每个规则集的说明文字、默认去向（除 `gfw`、`tld-not-cn` 外都取现表）。
- `PUT /subscription-rules/order` 的请求形状仿 `route-rules/order`。

## 我的决定（待你确认）

- 自定义规则的编辑入口迁到本页，「订阅模板」标签只留模板。
- 内置的 `DOMAIN`、`GEOIP` 行可以关、可以删，`MATCH` 不行；删掉的规则集回到目录里可再添加。
- 默认行用 SQL 灌入（`schema.sql` 与 `3.sql` 各一份），靠测试保证与 `Table()` 一致；不在 Go 启动时补种。
