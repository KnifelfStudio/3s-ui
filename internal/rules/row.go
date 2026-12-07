package rules

import (
	"context"
	"errors"
)

// Row 是订阅分流表里一条可管理的规则（库表 sub_rules 的一行）。表里的行自上而下第一条命中的生效。
// 自定义规则（ParseCustom）不在表里：它们永远排在表的最前面。
type Row struct {
	ID      int64  `json:"id"`
	Type    string `json:"type"`  // RULE-SET | DOMAIN | GEOIP | MATCH
	Value   string `json:"value"` // RULE-SET 是规则集名，MATCH 为空
	Target  Target `json:"target"`
	Enabled bool   `json:"enabled"`
}

// Entry 是这一行渲染时用的 Entry；Enabled 不进 Entry（渲染器只看启用的行）。
// NoResolve 恒为 false，与 Table() 一致。
func (r Row) Entry() Entry { return Entry{Type: r.Type, Value: r.Value, Target: r.Target} }

// Patch 是对一行的修改，空指针表示不改。
type Patch struct {
	Target  *Target `json:"target"`
	Enabled *bool   `json:"enabled"`
}

// RowStore 是分流表的存储，由 store 实现；接口在使用方定义。
type RowStore interface {
	List(ctx context.Context) ([]Row, error)        // 按 position 再按 id
	Get(ctx context.Context, id int64) (Row, error) // 没有时 ErrRowNotFound
	Create(ctx context.Context, r Row) (Row, error) // 写在最后，返回带 ID 的行
	Update(ctx context.Context, r Row) error        // 只改 Target 与 Enabled；没有时 ErrRowNotFound
	Delete(ctx context.Context, id int64) error     // 没有时 ErrRowNotFound
	Reorder(ctx context.Context, ids []int64) error // 依次排成 1、2、3…；要在事务里调用
	Replace(ctx context.Context, rows []Row) error  // 清空后按顺序写入；要在事务里调用
}

// TxRunner 在一个事务里运行 fn，fn 拿到的 RowStore 属于这个事务；fn 返回错误则回滚。
// 校验要读全表再写，放进事务才不会被并发的另一次修改打乱。
type TxRunner interface {
	InTx(ctx context.Context, fn func(RowStore) error) error
}

var (
	ErrRowNotFound = errors.New("subscription rule not found")
	// ErrProtected：兜底（MATCH）没有它订阅就没有"其余流量怎么走"，所以不能关、不能删、不能挪。httpapi 映射成 409。
	ErrProtected = errors.New("the fallback rule cannot be disabled, deleted or moved")
	// ErrStale：重排请求里的 id 与现在的行对不上（别处改过了）。httpapi 映射成 409。
	ErrStale = errors.New("the rule list changed, reload and retry")
)

// InputError 表示请求的内容不合法，Msg 可以直接给用户看。httpapi 映射成 400。
type InputError struct{ Msg string }

func (e *InputError) Error() string { return e.Msg }
