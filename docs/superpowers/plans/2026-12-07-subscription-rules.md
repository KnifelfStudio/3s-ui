# 订阅规则管理 Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 设置里新增「订阅规则管理」标签：管理员可启停、改去向、排序、增删订阅分流表里的规则（含 Loyalsoldier 规则集目录），自定义规则始终排在最前。

**Architecture:** 新表 `sub_rules` 存分流表（默认行由 SQL 灌入，等于 `rules.Table()`）；`rules.Service` 负责校验与增删改，并给渲染器与 `rules.Updater` 提供"启用的规则"；订阅渲染器改读 `Profile.Table`；`httpapi` 新增 `/subscription-rules` 端点；前端在设置页加第五个标签。

**Tech Stack:** Go（SQLite、net/http）、Vue 3 + TypeScript + shadcn-vue、vitest。

**Spec:** `docs/superpowers/specs/2026-12-07-subscription-rules-design.md`

## Global Constraints

- 改表结构同时改 `internal/store/schema.sql` 并加 `internal/store/upgrade/3.sql`；`TestUpgradeMatchesSchema` 必须通过。
- 新增端点同步 `internal/httpapi/openapi.yaml`（含错误码）；写端点用 `requireSession`，读端点用 `requireAuth`；请求体经 `decodeJSON`（拒绝未知字段）。
- 默认表不改时，Clash 与 sing-box 订阅输出与改动前逐字节一致。
- `MATCH`：恰有一行、永远最后、不能关、不能删、不能拖，只能改去向。
- 订阅与出站一律校验证书，不写 `insecure`/`skip-cert-verify`（本功能不碰，勿引入）。
- 界面文案一律 `t()`，中英两份都加；源码里不写中文（`web/src/locales/hardcoded.test.ts`）；颜色只用 Tailwind 令牌与 `utils/tone.ts`；`components/ui/` 不手改。
- Go：`gofmt`/`go vet` 通过，错误加 `%w` 上下文，`context` 贯穿；核心逻辑配表驱动单元测试；注释写"为什么"。
- 每个任务结束 `make test` 的相关部分必须绿；提交信息用中文、`feat:`/`fix:` 前缀，按项目惯例。

## Review Focus

1. 库里没有 `MATCH` 行（手工改库）或它不在最后：订阅照常渲染，兜底按代理、写在最后（Task 1 `Table` 测试）。
2. 只剩 `MATCH` 一行（其余全关或全删）：Clash 订阅没有 `rule-providers` 键、sing-box 订阅没有 `rule_set` 定义，且两者都合法（Task 3 渲染测试）。
3. 重排请求带过时的 ids（多了、少了、重复）：409，不改库；ids 里 `MATCH` 不在最后：服务端把它放回最后（Task 1）。
4. 添加已在列表里或目录里没有的规则集：400，不新增行（Task 1）。
5. 启用但尚未下载的规则集：照旧省略对应规则，订阅不失败（Task 3）。
6. 恢复默认后：行回到 `rules.Table()`，`Changed()` 有信号让 `Updater` 立即检查（Task 1）。

---

## 文件结构

| 文件 | 职责 |
|---|---|
| `internal/rules/catalog.go`（新） | 目录：13 个 Loyalsoldier 规则集的有序清单（名、行为、默认去向）；取代 `loyalsoldier.go` 里的 `loyalsoldierBehaviors` 映射 |
| `internal/rules/row.go`（新） | `Row`（托管行）、`Patch`、`RowStore`、`TxRunner`、错误 |
| `internal/rules/service.go`（新） | `Service`：校验、增删改、重排、恢复默认、`Table`、`RuleSets`、`Changed` |
| `internal/rules/table.go` | `Table()` 保持为默认表；新增 `SetsOf` |
| `internal/store/sub_rules.go`（新） | `SubRules`：`rules.RowStore` 的 SQLite 实现 |
| `internal/store/schema.sql`、`upgrade/3.sql` | 建表并灌默认行 |
| `internal/rules/ruleset.go` | `UpdaterConfig` 加 `Table`、`TableChanged` |
| `internal/subscription/{service,render,clash,singbox}.go` | `Config.Table`，`Profile.Table`，渲染器用它 |
| `internal/httpapi/subscription_rule_handlers.go`（新）、`httpapi.go`、`errors.go`、`openapi.yaml` | 端点 |
| `internal/app/` | 装配 |
| `web/src/api/subscriptionRules.ts`、`utils/subscriptionRules.ts`、`composables/useSubscriptionRules.ts`、`components/SubscriptionRulesPanel.vue` 等 | 前端 |

---

### Task 1: `rules` 包：目录、托管行与 Service

**Files:**
- Create: `internal/rules/catalog.go`、`internal/rules/row.go`、`internal/rules/service.go`
- Modify: `internal/rules/loyalsoldier.go`（去掉 `loyalsoldierBehaviors` 映射，`LoyalsoldierBehavior`、`IsDomainSet` 改查 `catalog`）、`internal/rules/table.go`（加 `SetsOf`，`TableSets` 改为 `SetsOf(Table())`）
- Test: `internal/rules/catalog_test.go`、`internal/rules/service_test.go`（内存假 `RowStore`）

**Interfaces:**
- Produces（后续任务依赖，名字与签名不可改）：

```go
// catalog.go
type CatalogItem struct {
	Name     string `json:"name"`
	Behavior string `json:"behavior"` // domain | ipcidr | classical
	Target   Target `json:"target"`   // 添加时的默认去向
}
func Catalog() []CatalogItem // 有序，每次一份新的；13 项，顺序：applications private reject icloud apple google proxy direct gfw tld-not-cn lancidr cncidr telegramcidr

// row.go
type Row struct {
	ID      int64  `json:"id"`
	Type    string `json:"type"`  // RULE-SET | DOMAIN | GEOIP | MATCH
	Value   string `json:"value"` // MATCH 为空
	Target  Target `json:"target"`
	Enabled bool   `json:"enabled"`
}
func (r Row) Entry() Entry // Enabled 不进 Entry；NoResolve 恒 false（与 Table() 一致）
type Patch struct{ Target *Target; Enabled *bool } // json: target / enabled，空指针表示不改
type RowStore interface {
	List(ctx context.Context) ([]Row, error) // 按 position, id
	Get(ctx context.Context, id int64) (Row, error) // 没有时 ErrRowNotFound
	Create(ctx context.Context, r Row) (Row, error) // 写在最后，返回带 ID 的行
	Update(ctx context.Context, r Row) error // 改 Target、Enabled；没有时 ErrRowNotFound
	Delete(ctx context.Context, id int64) error // 没有时 ErrRowNotFound
	Reorder(ctx context.Context, ids []int64) error // 依次排 1、2、3…；要在事务里
	Replace(ctx context.Context, rows []Row) error // 清空后按顺序写入；要在事务里
}
type TxRunner interface {
	InTx(ctx context.Context, fn func(RowStore) error) error
}
var (
	ErrRowNotFound = errors.New("subscription rule not found")
	ErrProtected   = errors.New("the fallback rule cannot be disabled, deleted or moved") // 409
	ErrStale       = errors.New("the rule list changed, reload and retry")                // 409
)
type InputError struct{ Msg string } // 400；Error() 返回 Msg

// service.go
type ServiceConfig struct{ Store RowStore; Tx TxRunner } // 都必填
func NewService(cfg ServiceConfig) (*Service, error)
func (s *Service) List(ctx context.Context) ([]Row, error)
func (s *Service) Add(ctx context.Context, set string) (Row, error)
func (s *Service) Update(ctx context.Context, id int64, p Patch) (Row, error)
func (s *Service) Delete(ctx context.Context, id int64) error
func (s *Service) Reorder(ctx context.Context, ids []int64) ([]Row, error)
func (s *Service) Reset(ctx context.Context) ([]Row, error)
func (s *Service) Table(ctx context.Context) ([]Entry, error)   // 启用的行，MATCH 恒在最后；缺 MATCH 时补 {MATCH, Proxy}
func (s *Service) RuleSets(ctx context.Context) ([]Set, error) // 启用的 RULE-SET 行，按出现顺序不重复
func (s *Service) Changed() <-chan struct{}                     // 写入成功后合并成一个信号，不阻塞写入

// table.go
func SetsOf(entries []Entry) []Set // RULE-SET 的 Loyalsoldier 规则集，按第一次出现的顺序，不重复
```

- [ ] **Step 1: 写目录测试** `catalog_test.go`：`TestCatalogMatchesDefaultTable`（表驱动：`Table()` 里每个 `RULE-SET` 的名字都在 `Catalog()` 里，且 `Target` 相等）、`TestCatalogCoversKnownSets`（名字集合恰为上面的 13 个；`gfw`、`tld-not-cn` 的 `Target` 是 `Proxy`）、`TestCatalogIsACopy`（改返回值不影响下一次调用）。

- [ ] **Step 2: 跑测试确认失败** `go test ./internal/rules -run Catalog` → 编译失败（`Catalog` 未定义）。

- [ ] **Step 3: 实现 `catalog.go`**，把 `loyalsoldier.go` 里映射的 13 项行为原样搬进有序切片（顺序见上）；`gfw`、`tld-not-cn` 的 `Target` 是 `Proxy`，其余 `Target` 取 `Table()` 里的去向（`lancidr`、`cncidr`、`private`、`icloud`、`apple`、`direct`、`applications` 直连；`reject` 拒绝；`google`、`proxy`、`telegramcidr` 代理）。`LoyalsoldierBehavior`、`IsDomainSet` 改为查这个切片；`loyalsoldier_test.go`、`ruleset_test.go` 里引用旧映射的地方随之改。

- [ ] **Step 4: 写 Service 测试** `service_test.go`（内存假 Store，默认行取自 `Table()` 转 `Row`，`TxRunner` 假实现直接调 fn；表驱动）。用例名与断言：
  - `TestAdd`：`gfw` → 新行 `{RULE-SET,gfw,Proxy,true}` 排在 `MATCH` 之前；再加 `gfw` → `*InputError`；加 `nope` → `*InputError`；加 `private`（已在表里）→ `*InputError`。
  - `TestUpdate`：改 `google` 的去向为 `direct`、`enabled=false` 生效；`MATCH` 改去向为 `reject` 成功，`Enabled=false` → `ErrProtected`；去向 `bogus` → `*InputError`；不存在的 id → `ErrRowNotFound`。
  - `TestDelete`：删 `reject` 行成功；删 `MATCH` → `ErrProtected`；不存在 → `ErrRowNotFound`。
  - `TestReorder`：把最后一个非 `MATCH` 行挪到第一；ids 里 `MATCH` 不在最后 → 结果里 `MATCH` 仍在最后；ids 少一个、多一个、重复一个 → `ErrStale` 且库不变。
  - `TestReset`：删改若干行后 `Reset`，`List` 等于 `Table()`（逐行 Type/Value/Target/Enabled）。
  - `TestTable`：禁用行不出现；`MATCH` 即使 `Enabled=false`（手工改库）仍出现且在最后；没有 `MATCH` 行时补出 `{Type:"MATCH", Target: Proxy}`；`MATCH` 在中间时被挪到最后。
  - `TestRuleSets`：只含启用的 `RULE-SET` 行；`gfw` 启用后出现、禁用后消失。
  - `TestChanged`：`Add`/`Update`/`Delete`/`Reorder`/`Reset` 成功后各收到一个信号；失败不发信号；连续两次写入只积压一个信号。

- [ ] **Step 5: 跑测试确认失败** `go test ./internal/rules` → 编译失败。

- [ ] **Step 6: 实现 `row.go`、`service.go`、`SetsOf`**。要点：写操作经 `Tx.InTx`，在事务里读全表再校验再写；`Add` 先 `Create`（落在最后）再 `Reorder` 把 `MATCH` 放回最后；`Reorder` 先比对 ids 与现有 id 集合相等（否则 `ErrStale`），再把 `MATCH` 的 id 挪到最后后写入；`Reset` 用 `Replace(Table() 转 Row)`；`Update` 对 `MATCH` 只允许改 `Target`；`Target` 只接受 `Proxy`、`Direct`、`Reject`。`Table` 的"补 MATCH、挪到最后"放在这里（只读，不写库）。

- [ ] **Step 7: 跑测试** `go test ./internal/rules && go vet ./internal/rules && gofmt -l internal/rules` → PASS，无输出。

- [ ] **Step 8: Commit** `feat: 订阅分流表的托管行、规则集目录与 rules.Service`

---

### Task 2: 存储：`sub_rules` 表、种子与 repository

**Files:**
- Create: `internal/store/sub_rules.go`、`internal/store/upgrade/3.sql`
- Modify: `internal/store/schema.sql`（在 `dns_rules` 附近加表与种子）
- Test: `internal/store/sub_rules_test.go`

**Interfaces:**
- Consumes: Task 1 的 `rules.Row`、`rules.RowStore`、`rules.ErrRowNotFound`。
- Produces: `func NewSubRules(q Querier) *SubRules`，`var _ rules.RowStore = (*SubRules)(nil)`。

表：

```sql
CREATE TABLE IF NOT EXISTS sub_rules (
    id       INTEGER PRIMARY KEY AUTOINCREMENT,
    position INTEGER NOT NULL,
    type     TEXT    NOT NULL,
    value    TEXT    NOT NULL,
    target   TEXT    NOT NULL,
    enabled  INTEGER NOT NULL CHECK (enabled IN (0, 1)),
    UNIQUE (type, value)
) STRICT;
```

`schema.sql` 与 `3.sql` 各带同样的 16 条种子 `INSERT`（`position` 1..16；内容就是现有 `rules.Table()`：`applications`(RULE-SET,direct)、`DOMAIN clash.razord.top`(direct)、`DOMAIN yacd.haishan.me`(direct)、`private`(direct)、`reject`(reject)、`icloud`(direct)、`apple`(direct)、`google`(proxy)、`proxy`(proxy)、`direct`(direct)、`lancidr`(direct)、`cncidr`(direct)、`telegramcidr`(proxy)、`GEOIP LAN`(direct)、`GEOIP CN`(direct)、`MATCH ''`(proxy)，`enabled` 全是 1）。`3.sql` 开头注释说明：新表与默认行；表注释写明"默认行与 `rules.Table()` 一致，`TestSubRulesSeedMatchesTable` 盯着"。

- [ ] **Step 1: 写测试** `sub_rules_test.go`：
  - `TestSubRulesSeedMatchesTable`：对两个库——`openTemp` 后 `Init`（新库），以及 `schemaV1SQL` 建库再 `Init`（升级）——`NewSubRules(db).List` 的 `Row.Entry()` 逐项等于 `rules.Table()`（Type、Value、Target、NoResolve），且都启用。
  - `TestSubRulesCRUD`：`Create`（落在最后、返回自增 ID）、`Update`（改 Target 与 Enabled）、`Delete`、`Reorder`、`Replace` 的往返；`Create` 重复 `(type,value)` 返回错误；`Get`/`Update`/`Delete` 不存在的 id 返回 `rules.ErrRowNotFound`（`errors.Is`）；`Reorder` 含不存在的 id 返回 `ErrRowNotFound`。

- [ ] **Step 2: 跑测试确认失败** `go test ./internal/store -run 'SubRules|UpgradeMatches'` → 失败（表不存在 / 编译失败）。

- [ ] **Step 3: 写 `schema.sql`、`3.sql`、`sub_rules.go`**。repository 写法照 `route_rules.go`/`rule_table.go`：`Create` 的 `position` 取 `COALESCE(MAX(position),0)+1`，`Reorder` 与 `Replace` 注释写明"要在事务里调用"，`Replace` 先 `DELETE FROM sub_rules` 再按顺序插入（`position` 从 1 起）。`expectOneRow` 复用。

- [ ] **Step 4: 跑测试** `go test ./internal/store` → PASS（含 `TestUpgradeMatchesSchema`、`TestMigrate`）。

- [ ] **Step 5: Commit** `feat: sub_rules 表与默认分流行（schema 与 3.sql）`

---

### Task 3: 订阅渲染与规则集更新器改读托管表

**Files:**
- Modify: `internal/rules/ruleset.go`（`UpdaterConfig`、`Update`、`Run`）、`internal/subscription/service.go`（`Config`、`Render`、`ruleSetLinks`）、`internal/subscription/render.go`（`Profile`）、`internal/subscription/clash.go`、`internal/subscription/singbox.go`
- Test: `internal/rules/ruleset_test.go`、`internal/subscription/{clash,singbox,service}_test.go`

**Interfaces:**
- Consumes: Task 1 的 `rules.Entry`、`rules.SetsOf`、`(*rules.Service).Table/RuleSets/Changed`。
- Produces:

```go
// rules.UpdaterConfig 新增（可空，空则用默认表引用的集合 TableSets()、没有信号）：
type TableSets interface{ RuleSets(ctx context.Context) ([]Set, error) } // *Service 实现
Table         TableSets
TableChanged  <-chan struct{} // *Service.Changed()；有信号时立即检查，Run 的 select 多一路

// subscription.Config 新增（可空，空则 rules.Table()）：
type Table interface{ Table(ctx context.Context) ([]rules.Entry, error) } // *rules.Service 实现
Table Table

// subscription.Profile 新增：
Table []rules.Entry // 渲染的分流表；Service 总会填好（没有节点时不用）

func clashTableRules(custom, table []rules.Entry, sets map[rules.Set]string) (lines []string, providers map[string]clashProvider)
func singBoxRouting(custom, table []rules.Entry, sets map[rules.Set]string) (route, dnsRules, ruleSets []any)
```

- [ ] **Step 1: 写测试**
  - `ruleset_test.go` `TestUpdaterDownloadsEnabledTableSets`：给 `UpdaterConfig.Table` 一个假实现返回 `[gfw]`，`Update` 后下载的只有 `gfw`（假 Fetcher 记录 URL），默认表里的其他集没有被请求；`TableChanged` 有信号时 `Run` 立即再检查一次（照现有 `RoutesChanged` 的测试写）。`Table` 为空时仍按 `TableSets()`（现有测试不改）。
  - `clash_test.go`/`singbox_test.go` 加表驱动用例（`Profile.Table` 由用例给）：①`Table: rules.Table()` + 无自定义 → 输出与改动前的黄金输出相同（现有测试把 `Profile` 里补上 `Table: rules.Table()` 即可，其余断言不动）；②表里去掉 `reject`、`private` 改去向 `reject`、加 `gfw`（并且 `RuleSets` 里有它的地址）→ Clash 的 `rules` 行与 `rule-providers`、sing-box 的 route 规则与 `rule_set` 定义都随之变化，顺序照表；③表里只有 `MATCH` → Clash 无 `rule-providers` 键、`rules` 只有 `MATCH,<去向>`，sing-box 无 `rule_set`，`route.final` 随 `MATCH` 去向；④自定义规则始终排在表前面（自定义一条 `DOMAIN-SUFFIX`，它是第一行）；⑤表里有规则集但 `RuleSets` 里没有地址 → 省略该行，不报错。
  - `service_test.go` `TestRenderUsesTable`：`Config.Table` 给假实现，渲染结果反映假表；`Config.Table` 为空时等于默认表；`Table` 返回错误时 `Render` 返回错误（订阅 500，而不是悄悄用默认表）。`TestRuleSetLinksFollowTable`：`ruleSetLinks` 只给表里启用的集合地址（用 `rules.SetsOf(table)`）。

- [ ] **Step 2: 跑测试确认失败** `go test ./internal/rules ./internal/subscription` → 编译失败。

- [ ] **Step 3: 实现**。`Update` 里 `sets := TableSets()` 改为：`Table` 非空则 `Table.RuleSets(ctx)`（出错记入 `errs`，继续处理路由规则的集合），否则 `TableSets()`；`Run` 的 `select` 加 `case <-u.cfg.TableChanged`（nil 通道永不就绪）。`Service.Render`：有节点且格式带分流时 `p.Table, err = s.table(ctx)`（`Config.Table` 空则 `rules.Table()`），`ruleSetLinks` 改为接收表，用 `rules.SetsOf(table)`。两个渲染函数把 `slices.Concat(custom, rules.Table())` 换成 `slices.Concat(custom, table)`。更新 `Profile` 注释（去掉"照 rules.Table 渲染"的旧说法）与 `Render` 的文档注释。

- [ ] **Step 4: 跑测试** `go test ./internal/rules ./internal/subscription && go vet ./...` → PASS。

- [ ] **Step 5: Commit** `feat: 订阅渲染与规则集更新器按托管表工作`

---

### Task 4: HTTP 端点、错误映射、OpenAPI 与装配

**Files:**
- Create: `internal/httpapi/subscription_rule_handlers.go`、`internal/httpapi/subscription_rule_test.go`
- Modify: `internal/httpapi/httpapi.go`（Config 字段、`New` 的必填检查、路由）、`internal/httpapi/errors.go`、`internal/httpapi/openapi.yaml`、`internal/app/`（装配，新增 `subscription_rules.go`）、`internal/httpapi` 测试里构造 `Config` 的辅助函数
- Test: 同上，另有 `openapi_test.go` 既有校验

**Interfaces:**
- Consumes: Task 1 的 `*rules.Service`、Task 2 的 `store.NewSubRules`、Task 3 的 `UpdaterConfig.Table/TableChanged`、`subscription.Config.Table`。
- Produces（端点，均在 `/api/v1`）：

| 方法与路径 | 鉴权 | 请求体 | 响应 |
|---|---|---|---|
| `GET /subscription-rules` | requireAuth | — | 200 `{"rules": Row[], "catalog": CatalogItem[]}` |
| `POST /subscription-rules` | requireSession | `{"set": "<规则集名>"}` | 201 `Row` |
| `PUT /subscription-rules/order` | requireSession | `{"ids": number[]}`（同 `reorderRequest`） | 200 `{"rules","catalog"}` |
| `PUT /subscription-rules/{id}` | requireSession | `{"target"?: string, "enabled"?: bool}` | 200 `Row` |
| `DELETE /subscription-rules/{id}` | requireSession | — | 204 |
| `POST /subscription-rules/reset` | requireSession | 无 | 200 `{"rules","catalog"}` |

错误：`*rules.InputError`→400 `bad_request` 一类（照 `errors.go` 里其他 `InputError` 的映射），`rules.ErrRowNotFound`→404 `subscription_rule_not_found`，`rules.ErrProtected`→409 `subscription_rule_protected`，`rules.ErrStale`→409 `subscription_rules_stale`。

```go
// httpapi
type SubscriptionRuleService interface { // *rules.Service 实现
	List(ctx context.Context) ([]rules.Row, error)
	Add(ctx context.Context, set string) (rules.Row, error)
	Update(ctx context.Context, id int64, p rules.Patch) (rules.Row, error)
	Delete(ctx context.Context, id int64) error
	Reorder(ctx context.Context, ids []int64) ([]rules.Row, error)
	Reset(ctx context.Context) ([]rules.Row, error)
}
// Config 新增字段 SubRules SubscriptionRuleService（必填）。目录用 rules.Catalog()，不进接口。
```

app 里 `subRuleTx{db *store.DB}` 实现 `rules.TxRunner`：`InTx` 用 `db.WithTx` 在事务里 `fn(store.NewSubRules(q))`；`Service` 的 `Store` 用 `store.NewSubRules(db)`。把同一个 `*rules.Service` 传给 `rules.UpdaterConfig{Table, TableChanged: svc.Changed()}`、`subscription.Config{Table}`、`httpapi.Config{SubRules}`。

- [ ] **Step 1: 写测试** `subscription_rule_test.go`（照 `route_rule_test.go` 的写法，用真实的 `rules.Service` 配内存 Store 或真实 SQLite 的测试库）：
  - `TestListSubscriptionRules`：200，`rules` 有 16 行、末行 `MATCH`，`catalog` 有 13 项；
  - `TestAddSubscriptionRule`：201，加 `gfw` 后 `GET` 里它在 `MATCH` 前；重复加→400；未知集→400；
  - `TestUpdateSubscriptionRule`：改去向与启停 200；`MATCH` 的 `enabled:false`→409 `subscription_rule_protected`；未知字段→400；不存在→404；
  - `TestReorderSubscriptionRules`：成功返回新顺序；过时 ids→409 `subscription_rules_stale`；
  - `TestDeleteSubscriptionRule`：204；`MATCH`→409；不存在→404；
  - `TestResetSubscriptionRules`：改过之后 reset 回到 16 行默认；
  - `TestSubscriptionRulesNeedSession`：写端点用 API Token→403，读端点用 Token→200；默认凭据未改→403 `credentials_change_required`（照现有测试的断言方式）。

- [ ] **Step 2: 跑测试确认失败** `go test ./internal/httpapi` → 编译失败。

- [ ] **Step 3: 实现** handler 文件（改库的 handler 照路由规则的写法用 `context.WithoutCancel`；列表为空编码成 `[]`）、`httpapi.go` 路由注册与 `New` 必填检查、`errors.go` 映射、`openapi.yaml`（六个操作、两个 schema、三个错误码，"只认会话"标注与真实行为一致）、`app` 装配；更新 httpapi 测试辅助里构造 `Config` 的地方。

- [ ] **Step 4: 跑测试** `go test ./... && go vet ./... && gofmt -l .` → PASS，`gofmt` 无输出（`openapi_test.go` 会核对路由与文档、错误码清单）。

- [ ] **Step 5: Commit** `feat: 订阅规则管理的 API 与装配`

---

### Task 5: 前端数据层：api、工具函数、composable

**Files:**
- Create: `web/src/api/subscriptionRules.ts`、`web/src/utils/subscriptionRules.ts`、`web/src/utils/subscriptionRules.test.ts`、`web/src/composables/useSubscriptionRules.ts`
- Modify: `web/src/utils/settingsTabs.ts`（`SETTINGS_TABS` 加 `'rules'`，放在 `'notify'` 与 `'template'` 之间）、`web/src/utils/settingsTabs.test.ts`、`web/src/layouts/nav.ts`（`settingsIcons` 加 `rules`，图标用 `@lucide/vue` 的 `ListFilter`）

**Interfaces:**
- Produces:

```ts
// api/subscriptionRules.ts
export type RuleTarget = 'proxy' | 'direct' | 'reject'
export type RuleType = 'RULE-SET' | 'DOMAIN' | 'GEOIP' | 'MATCH'
export interface SubscriptionRule { id: number; type: RuleType; value: string; target: RuleTarget; enabled: boolean }
export interface CatalogItem { name: string; behavior: 'domain' | 'ipcidr' | 'classical'; target: RuleTarget }
export interface SubscriptionRules { rules: SubscriptionRule[]; catalog: CatalogItem[] }
export const listSubscriptionRules: () => Promise<SubscriptionRules>              // GET subscription-rules
export const addSubscriptionRule: (set: string) => Promise<SubscriptionRule>      // POST
export const updateSubscriptionRule: (id: number, patch: { target?: RuleTarget; enabled?: boolean }) => Promise<SubscriptionRule> // PUT
export const deleteSubscriptionRule: (id: number) => Promise<void>
export const reorderSubscriptionRules: (ids: number[]) => Promise<SubscriptionRules> // PUT subscription-rules/order
export const resetSubscriptionRules: () => Promise<SubscriptionRules>             // POST subscription-rules/reset

// utils/subscriptionRules.ts
export function movableRules(rules: readonly SubscriptionRule[]): SubscriptionRule[] // 去掉 MATCH
export function reorderedIds(rules: readonly SubscriptionRule[], from: number, to: number): number[] // from/to 是 movableRules 里的下标；结果 MATCH 的 id 在最后；越界时原顺序
export function addableSets(catalog: readonly CatalogItem[], rules: readonly SubscriptionRule[]): CatalogItem[] // 目录里还不在列表里的
export function ruleLabelKey(r: SubscriptionRule): { key: string; params: Record<string, string> } // 展示名的 i18n 键与参数

// composables/useSubscriptionRules.ts
export function useSubscriptionRules(): { rules: Ref<SubscriptionRule[]>; catalog: Ref<CatalogItem[]>; loaded: Ref<boolean>; loadError: Ref<string>;
  load(): Promise<void>; add(set: string): Promise<void>; setTarget(id: number, t: RuleTarget): Promise<void>; setEnabled(id: number, on: boolean): Promise<void>;
  remove(id: number): Promise<void>; move(from: number, to: number): Promise<void>; reset(): Promise<void> }
```

- [ ] **Step 1: 写测试** `subscriptionRules.test.ts`（表驱动）：`reorderedIds`（把第 3 个挪到第 1 个；挪到末尾，结果里 `MATCH` 仍最后；`from === to` 与越界返回原顺序）、`addableSets`（已在列表里的不出现，目录顺序保持）、`movableRules`（不含 `MATCH`）、`ruleLabelKey`（RULE-SET 用规则集名、DOMAIN 用域名、GEOIP 用地区、MATCH 用兜底键）。`settingsTabs.test.ts` 补 `rules` 标签的解析与路由用例。

- [ ] **Step 2: 跑测试确认失败** `cd web && npx vitest run src/utils` → 失败。

- [ ] **Step 3: 实现**。composable 的 `move` 照 `useRouteRules` 里 `moveOrdered` 的做法：先本地乐观重排、请求失败时 `load()` 回滚并抛出；其余改动以服务端返回的行为准。

- [ ] **Step 4: 跑测试与类型检查** `cd web && npx vitest run && npx vue-tsc --noEmit`（或 `make test` 里的前端部分）→ PASS。

- [ ] **Step 5: Commit** `feat: 订阅规则管理的前端数据层`

---

### Task 6: 前端界面：新标签页、自定义规则迁入、文案

**Files:**
- Create: `web/src/components/SubscriptionRulesPanel.vue`（标签内容：自定义规则卡片 + 分流规则卡片）、`web/src/components/AddRuleSetDialog.vue`、`web/src/locales/zh-CN/subscriptionRules.ts`、`web/src/locales/en/subscriptionRules.ts`
- Modify: `web/src/views/SettingsView.vue`（加 `rules` 的 `TabsContent`，同样 force-mount 与 `visited`）、`web/src/views/SettingsView.test.ts`（替身里加 `SubscriptionRulesPanel`）、`web/src/components/SubscriptionCustomPanel.vue`（去掉自定义规则卡片）、`web/src/components/RuleList.vue`（见下）、`web/src/locales/{zh-CN,en}/index.ts` 与 `common.ts`（`nav.rules`：「订阅规则管理」/ "Subscription rules"）、`subscriptionCustom` 文案里不再用的规则卡片键（删除或迁到新文件）

**Interfaces:**
- Consumes: Task 5 的全部导出。
- Produces: 设置页标签 `?tab=rules`。

页面（见设计文档的草图）：

1. 「自定义规则」卡片：原 `SavedTextCard`（`getCustomRules`/`setCustomRules`，占位文本不变），标题下一行说明"优先于下面所有规则"。
2. 「分流规则」卡片：标题栏右侧「添加规则集」（打开 `AddRuleSetDialog`，只列 `addableSets`，每项显示名、说明、默认去向）与「恢复默认」（先确认）；列表是可拖动排序的行，每行：拖动柄、启用开关、名称与说明、去向下拉（直连/代理/拒绝）、删除；`MATCH` 行固定在末尾，无柄无删除、开关禁用并锁定为开，只有去向下拉；`GEOIP` 行带一句"sing-box 订阅没有这类内置数据，会略过"。手机宽度（`useIsMobile`）沿用 `RuleList` 的做法：只留开关，其余收进 ⋮ 菜单（含上移、下移）。每次改动期间 `busy` 禁用列表，失败用 `Notice`/toast 显示 `errorText(e)`。

`RuleList.vue` 的改法：为每行加可选的 `#extra` 作用域插槽（放去向下拉），并让编辑按钮在没有 `edit` 监听时不渲染；若这样改仍不够，把拖放逻辑抽成 `useRowDrag` composable 两边共用。无论哪种，路由规则页与 DNS 页的行为与现有测试（`RuleList.test.ts`）保持不变。

文案：规则集目录的说明按规则集名放在 `subscriptionRules.sets.<name>`（13 项，中英各一份），行名称与 `GEOIP`/`DOMAIN`/`MATCH` 的展示、去向的三个选项、按钮、确认框、空与错误提示都在这两个文件里；`web/src/locales/hardcoded.test.ts` 与 `locales.test.ts`（中英键一致）必须通过。

- [ ] **Step 1: 写测试** `SettingsView.test.ts` 加用例：`?tab=rules` 显示新标签内容；切走再切回不重新挂载（沿用既有 `mounts` 计数写法）。

- [ ] **Step 2: 跑测试确认失败** `cd web && npx vitest run src/views` → 失败。

- [ ] **Step 3: 实现**页面、对话框、`RuleList` 改动、`SettingsView` 标签、文案；`SubscriptionCustomPanel` 只剩两个模板卡片。

- [ ] **Step 4: 跑全部前端检查** `cd web && npx vitest run && npx vue-tsc --noEmit` → PASS（含 `hardcoded.test.ts`、`locales.test.ts`、`RuleList.test.ts`）。

- [ ] **Step 5: 起服务肉眼验证** 按 `CLAUDE.md` 的 `make dev` 流程启动，打开 `?tab=rules`：关掉 `reject`、把 `google` 改成直连、添加 `gfw`、拖动排序、`MATCH` 改去向；拉一次订阅（`/sub/<令牌>?format=clash`，令牌取自用户页分享链接）确认规则行与 `rule-providers` 随之变化；切暗色/亮色、手机宽度各看一眼。（无法起浏览器时如实说明未验证。）

- [ ] **Step 6: Commit** `feat: 设置页新增订阅规则管理标签`

---

### Task 7: 文档与收尾

**Files:**
- Modify: `docs/architecture.md`（目录结构里 `rules/` 一行、数据模型表加 `sub_rules`、"关键流程：订阅"里分流表的描述、前端结构里 `SettingsView`"五个标签"改为六个并列出标签）、`docs/guide.md`（新标签的用法：启停、去向、排序、添加规则集、恢复默认；自定义规则的位置变了）、`CLAUDE.md`（"必守规则"里若有"写死的分流表"的措辞则改为托管表；"没用到某功能时生成的 `config.json` 逐字节不变"与此无关，不动）、`docs/superpowers/specs/2026-12-07-subscription-rules-design.md`（数据一节去掉 `created_at`，因为没有任何读取它的地方）

- [ ] **Step 1: 改文档**，内容与代码一致：表名、端点、`MATCH` 的约束、默认行与 `Table()` 的一致性测试、`Updater` 按启用行下载。

- [ ] **Step 2: 全量检查** `make test` → 全部通过（gofmt、`go vet`、`go test`、前端类型检查、vitest）。

- [ ] **Step 3: Commit** `docs: 订阅规则管理的架构与使用说明`
