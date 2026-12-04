package route

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Store 是出站的持久化能力，由 store.Outbounds 实现。Rules 与 DNS 是同一个连接（事务）上的路由规则与 DNS 设置：
// 出站、规则、DNS 服务器互相引用，引用检查要在同一个事务里看各方。
type Store interface {
	List(ctx context.Context) ([]Outbound, error) // 按创建顺序
	Get(ctx context.Context, id int64) (Outbound, error)
	Create(ctx context.Context, o Outbound) (Outbound, error)
	Update(ctx context.Context, o Outbound) error
	Delete(ctx context.Context, id int64) error
	Rules() RuleStore
	DNS() DNSStore
}

// RuleStore 是路由规则与兜底出站的持久化，由 store.RouteRules 实现。
type RuleStore interface {
	List(ctx context.Context) ([]Rule, error) // 按规则顺序
	Get(ctx context.Context, id int64) (Rule, error)
	Create(ctx context.Context, r Rule) (Rule, error) // 排在最后
	Update(ctx context.Context, r Rule) error         // 名称、启停、条件、动作；顺序不变
	Delete(ctx context.Context, id int64) error
	// Reorder 按 ids 的顺序重排；ids 已由 RuleService 核对过与现有规则完全一致。
	Reorder(ctx context.Context, ids []int64) error
	Final(ctx context.Context) (string, error) // 没设置过是 BuiltinDirect
	SetFinal(ctx context.Context, tag string) error
	CustomRules(ctx context.Context) (string, error) // 自定义规则的文本，没设置过是空串
	SetCustomRules(ctx context.Context, text string) error
	InboundIDs(ctx context.Context) ([]int64, error) // 现有入站（含停用的），规则引用的入站必须在其中
	UserIDs(ctx context.Context) ([]int64, error)    // 现有用户（含停用、暂停的），规则引用的用户必须在其中（5.5）
}

// TxRunner 在一个数据库事务里运行 fn：st 绑定这个事务，apply 把事务里的数据库状态应用到 sing-box。
// fn 返回错误时事务回滚，所以 sing-box 拒绝新配置时不会留下半截数据。由 app 实现（同 inbound.TxRunner）。
type TxRunner interface {
	InTx(ctx context.Context, fn func(st Store, apply func(context.Context) error) error) error
}

// Config 是 Service 的依赖。
type Config struct {
	Store Store    // 事务之外的只读查询
	Tx    TxRunner // 所有写操作都在它提供的事务里
	Now   func() time.Time
	// Secrets 加密 WireGuard 私钥后再落库（与 DNS 凭据同一把主密钥）。出站的 Service 必须有它，路由规则与 DNS 用不到。
	Secrets Sealer
	// Warp 是一键注册 Warp 用的注册客户端；为 nil 时 RegisterWarp 不可用（手动导入照常）。
	Warp WarpRegistrar
}

// Service 是出站的增删改查。每次写操作都在同一个事务里"改库并应用到 sing-box"，失败整体回滚。
// 出站没有启停开关：它不监听端口，没人引用（分组、detour、路由规则与兜底）就不起作用；
// 要让流量不走它，改引用它的地方，而不是留一个"停用了却还被引用"的状态去解释。
type Service struct {
	cfg Config
}

// NewService 校验依赖并补上默认值。
func NewService(cfg Config) (*Service, error) {
	if cfg.Store == nil || cfg.Tx == nil || cfg.Secrets == nil {
		return nil, errors.New("route: Store, Tx and Secrets are required")
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Service{cfg: cfg}, nil
}

// List 返回所有出站（不含内置的 direct）。
func (s *Service) List(ctx context.Context) ([]Outbound, error) { return s.cfg.Store.List(ctx) }

// Get 返回指定出站，不存在时返回 ErrNotFound。
func (s *Service) Get(ctx context.Context, id int64) (Outbound, error) {
	return s.cfg.Store.Get(ctx, id)
}

// Create 创建一个出站并让它立即生效；ID 与创建时间由这里决定。
func (s *Service) Create(ctx context.Context, o Outbound) (Outbound, error) {
	var created Outbound
	err := s.cfg.Tx.InTx(ctx, func(st Store, apply func(context.Context) error) error {
		o.ID, o.CreatedAt = 0, s.cfg.Now().UTC().Truncate(time.Second)
		if err := Normalize(&o); err != nil {
			return err
		}
		all, err := st.List(ctx)
		if err != nil {
			return fmt.Errorf("list outbounds: %w", err)
		}
		if err := check(o, all); err != nil {
			return err
		}
		if err := s.sealKey(&o, nil); err != nil {
			return err
		}
		if created, err = st.Create(ctx, o); err != nil {
			return err
		}
		return apply(ctx)
	})
	if err != nil {
		return Outbound{}, err
	}
	return created, nil
}

// Update 用 o 整体替换出站的定义（tag、类型、参数），创建时间不变。被引用的出站不能改 tag：
// 引用按 tag 记录，改了就指向一个不存在的出站。WireGuard 的私钥留空即保持原值（它只写不读，表单交不回原值）。
func (s *Service) Update(ctx context.Context, id int64, o Outbound) (Outbound, error) {
	err := s.cfg.Tx.InTx(ctx, func(st Store, apply func(context.Context) error) error {
		old, err := st.Get(ctx, id)
		if err != nil {
			return err
		}
		o.ID, o.CreatedAt = old.ID, old.CreatedAt
		if err := Normalize(&o); err != nil {
			return err
		}
		all, err := st.List(ctx)
		if err != nil {
			return fmt.Errorf("list outbounds: %w", err)
		}
		others := slices.DeleteFunc(all, func(x Outbound) bool { return x.ID == id })
		if err := check(o, others); err != nil {
			return err
		}
		if o.Tag != old.Tag {
			if err := ensureUnused(ctx, st, old.Tag); err != nil {
				return err
			}
		}
		if emptyDirect(o) {
			refs, err := dnsDetourReferrers(ctx, st, o.Tag)
			if err != nil {
				return err
			}
			if len(refs) > 0 {
				return invalid(fmt.Sprintf("%s connects through this outbound; sing-box refuses an empty direct outbound as a detour, so keep an exit address or interface, or clear the detour there", strings.Join(refs, ", ")))
			}
		}
		if err := s.sealKey(&o, &old); err != nil {
			return err
		}
		if err := st.Update(ctx, o); err != nil {
			return err
		}
		return apply(ctx)
	})
	if err != nil {
		return Outbound{}, err
	}
	return o, nil
}

// Delete 删除出站并让配置生效；还被引用时返回 ConflictError（列出引用者）。
func (s *Service) Delete(ctx context.Context, id int64) error {
	return s.cfg.Tx.InTx(ctx, func(st Store, apply func(context.Context) error) error {
		old, err := st.Get(ctx, id)
		if err != nil {
			return err
		}
		if err := ensureUnused(ctx, st, old.Tag); err != nil {
			return err
		}
		if err := st.Delete(ctx, id); err != nil {
			return err
		}
		return apply(ctx)
	})
}

// check 是需要看其他出站的校验：tag 不重复（数据库的唯一约束只是兜底），引用存在且没有环。
func check(o Outbound, others []Outbound) error {
	for _, x := range others {
		if x.Tag == o.Tag {
			return &ConflictError{Msg: fmt.Sprintf("an outbound tagged %q already exists", o.Tag)}
		}
	}
	return checkRefs(o, others)
}
