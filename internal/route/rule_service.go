package route

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/knifelf/3s-ui/internal/rules"
)

// RuleService 是路由规则与兜底出站的管理。与出站一样，每次写操作都在同一个事务里"改库并应用到 sing-box"，失败整体回滚；
// 规则引用的出站与入站在同一个事务里检查（sing-box check 不查：实测 1.14.4 规则指向不存在的出站或入站都能通过 check，
// 前者到连接时才失败，兜底出站不存在则核心起不来），所以也必须由面板拦住。
type RuleService struct {
	cfg     Config
	changed chan struct{}
}

// NewRuleService 与 NewService 共用 Config。
func NewRuleService(cfg Config) (*RuleService, error) {
	if cfg.Store == nil || cfg.Tx == nil {
		return nil, errors.New("route: Store and Tx are required")
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &RuleService{cfg: cfg, changed: make(chan struct{}, 1)}, nil
}

// Changed 在规则改动之后收到信号（合并成一个，不阻塞写入）：规则集更新任务据此马上下载新引用的规则集。
func (s *RuleService) Changed() <-chan struct{} { return s.changed }

func (s *RuleService) notify() {
	select {
	case s.changed <- struct{}{}:
	default:
	}
}

// List 按顺序返回全部规则。
func (s *RuleService) List(ctx context.Context) ([]Rule, error) { return s.cfg.Store.Rules().List(ctx) }

// Get 返回一条规则，不存在时返回 ErrRuleNotFound。
func (s *RuleService) Get(ctx context.Context, id int64) (Rule, error) {
	return s.cfg.Store.Rules().Get(ctx, id)
}

// RuleSets 是自定义规则、全部路由规则与 DNS 规则（5.3；含停用的：启用之后不必再等下载）引用的规则集，rules.Updater 据此让它们的 srs 保持新鲜。
// DNS 规则也在这里：sing-box 里两种规则引用的都是 route.rule_set 里同一批 local 规则集，Updater 只需要看一个来源。
func (s *RuleService) RuleSets(ctx context.Context) ([]rules.Set, error) {
	all, err := s.List(ctx)
	if err != nil {
		return nil, err
	}
	dns, err := s.cfg.Store.DNS().Rules(ctx)
	if err != nil {
		return nil, err
	}
	custom, err := customRules(ctx, s.cfg.Store.Rules())
	if err != nil {
		return nil, err
	}
	return append(allSets(append(custom, all...)), dnsRuleSets(dns)...), nil
}

func allSets(all []Rule) []rules.Set {
	var out []rules.Set
	for _, r := range all {
		out = appendSets(out, r.Sets())
	}
	return out
}

// appendSets 把 sets 里还没有的加到 out 后面。
func appendSets(out, sets []rules.Set) []rules.Set {
	for _, set := range sets {
		if !slices.Contains(out, set) {
			out = append(out, set)
		}
	}
	return out
}

// write 在事务里运行 fn 并应用配置，成功后通知规则集更新任务。
func (s *RuleService) write(ctx context.Context, fn func(st Store) error) error {
	err := s.cfg.Tx.InTx(ctx, func(st Store, apply func(context.Context) error) error {
		if err := fn(st); err != nil {
			return err
		}
		return apply(ctx)
	})
	if err == nil {
		s.notify()
	}
	return err
}

// Create 新建规则（启用、排在最后）并让它立即生效；ID 与创建时间由这里决定。
func (s *RuleService) Create(ctx context.Context, r Rule) (Rule, error) {
	err := s.write(ctx, func(st Store) error {
		r.ID, r.Enabled, r.CreatedAt = 0, true, s.cfg.Now().UTC().Truncate(time.Second)
		if err := NormalizeRule(&r); err != nil {
			return err
		}
		all, err := st.Rules().List(ctx)
		if err != nil {
			return err
		}
		if len(all) >= maxRules {
			return invalid(fmt.Sprintf("there can be at most %d route rules", maxRules))
		}
		if err := checkRuleRefs(ctx, st, r, all); err != nil {
			return err
		}
		r, err = st.Rules().Create(ctx, r)
		return err
	})
	if err != nil {
		return Rule{}, err
	}
	return r, nil
}

// Update 整体替换规则的名称、条件与动作；启停状态、顺序与创建时间不变（同入站的 PUT）。
func (s *RuleService) Update(ctx context.Context, id int64, r Rule) (Rule, error) {
	err := s.write(ctx, func(st Store) error {
		old, err := st.Rules().Get(ctx, id)
		if err != nil {
			return err
		}
		r.ID, r.Enabled, r.CreatedAt = old.ID, old.Enabled, old.CreatedAt
		if err := NormalizeRule(&r); err != nil {
			return err
		}
		all, err := st.Rules().List(ctx)
		if err != nil {
			return err
		}
		if err := checkRuleRefs(ctx, st, r, all); err != nil {
			return err
		}
		return st.Rules().Update(ctx, r)
	})
	if err != nil {
		return Rule{}, err
	}
	return r, nil
}

// SetEnabled 启用或停用规则。停用的规则不进配置，但它对出站与入站的引用照样被保护（启用时不能指向不存在的东西）。
func (s *RuleService) SetEnabled(ctx context.Context, id int64, enabled bool) (Rule, error) {
	var r Rule
	err := s.write(ctx, func(st Store) error {
		var err error
		if r, err = st.Rules().Get(ctx, id); err != nil {
			return err
		}
		r.Enabled = enabled
		return st.Rules().Update(ctx, r)
	})
	if err != nil {
		return Rule{}, err
	}
	return r, nil
}

// Delete 删除规则并让配置生效。
func (s *RuleService) Delete(ctx context.Context, id int64) error {
	return s.write(ctx, func(st Store) error { return st.Rules().Delete(ctx, id) })
}

// Reorder 按 ids 的顺序重排全部规则。ids 必须恰好是现有规则的 id（顺序任意、不重复、不多不少）：
// 页面拿着的列表过时了（别处刚加了或删了一条）时拒绝，而不是悄悄把没列出的规则挪到某个位置。
func (s *RuleService) Reorder(ctx context.Context, ids []int64) ([]Rule, error) {
	var out []Rule
	err := s.write(ctx, func(st Store) error {
		all, err := st.Rules().List(ctx)
		if err != nil {
			return err
		}
		if err := samePermutation(ids, ruleIDs(all)); err != nil {
			return err
		}
		if err := st.Rules().Reorder(ctx, ids); err != nil {
			return err
		}
		out, err = st.Rules().List(ctx)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func ruleIDs(all []Rule) []int64 {
	ids := make([]int64, 0, len(all))
	for _, r := range all {
		ids = append(ids, r.ID)
	}
	return ids
}

// samePermutation 检查 ids 是 have（现有规则的 id）的一个排列，路由规则与 DNS 规则的重排共用。
// 重复是请求写错了（400），集合不同是列表过时了（409）。
func samePermutation(ids, have []int64) error {
	seen := make(map[int64]bool, len(ids))
	for _, id := range ids {
		if seen[id] {
			return invalid(fmt.Sprintf("rule %d is listed twice", id))
		}
		seen[id] = true
	}
	if len(ids) != len(have) || slices.ContainsFunc(have, func(id int64) bool { return !seen[id] }) {
		return &ConflictError{Msg: "the rule list has changed since it was loaded; reload and try again"}
	}
	return nil
}

// Settings 是路由的全局设置：兜底出站，以及可以选作兜底的出站（内置的 direct 在前）。
type Settings struct {
	Final     string   `json:"final"`
	Outbounds []string `json:"outbounds"` // 只读：PUT 时忽略
}

// Settings 返回当前设置。
func (s *RuleService) Settings(ctx context.Context) (Settings, error) {
	return settingsOf(ctx, s.cfg.Store)
}

func settingsOf(ctx context.Context, st Store) (Settings, error) {
	final, err := st.Rules().Final(ctx)
	if err != nil {
		return Settings{}, err
	}
	all, err := st.List(ctx)
	if err != nil {
		return Settings{}, fmt.Errorf("list outbounds: %w", err)
	}
	tags := []string{BuiltinDirect}
	for _, o := range all {
		tags = append(tags, o.Tag)
	}
	return Settings{Final: final, Outbounds: tags}, nil
}

// UpdateSettings 整体替换设置（现在只有兜底出站）。兜底出站必须存在：sing-box 找不到它就起不来。
func (s *RuleService) UpdateSettings(ctx context.Context, v Settings) (Settings, error) {
	var out Settings
	err := s.write(ctx, func(st Store) error {
		if v.Final == "" {
			v.Final = BuiltinDirect
		}
		if !validTag(v.Final) {
			return invalid("final must be an outbound tag")
		}
		if err := outboundExists(ctx, st, v.Final); err != nil {
			return err
		}
		if err := st.Rules().SetFinal(ctx, v.Final); err != nil {
			return err
		}
		var err error
		out, err = settingsOf(ctx, st)
		return err
	})
	return out, err
}

// checkRuleRefs 是需要查库的校验：动作的出站存在、条件里的入站与用户存在，全部规则引用的规则集不超过上限。
// all 是事务里的全部规则（编辑时含 r 的旧版本，按 id 换掉）。
func checkRuleRefs(ctx context.Context, st Store, r Rule, all []Rule) error {
	if r.Action == ActionRoute {
		if err := outboundExists(ctx, st, r.Outbound); err != nil {
			return err
		}
	}
	if err := idsExist(ctx, "inbound", r.Match.Inbound, st.Rules().InboundIDs); err != nil {
		return err
	}
	if err := idsExist(ctx, "user", r.Match.Users, st.Rules().UserIDs); err != nil {
		return err
	}
	others := slices.DeleteFunc(slices.Clone(all), func(x Rule) bool { return x.ID == r.ID })
	if n := len(allSets(append(others, r))); n > maxAllRuleSets {
		return invalid(fmt.Sprintf("route rules use at most %d different rule sets in all, this would make %d", maxAllRuleSets, n))
	}
	return nil
}

// idsExist 检查条件里引用的入站或用户都存在；没有引用时不查库。
func idsExist(ctx context.Context, what string, want []int64, have func(context.Context) ([]int64, error)) error {
	if len(want) == 0 {
		return nil
	}
	ids, err := have(ctx)
	if err != nil {
		return err
	}
	for _, id := range want {
		if !slices.Contains(ids, id) {
			return invalid(fmt.Sprintf("%s %d does not exist", what, id))
		}
	}
	return nil
}

func outboundExists(ctx context.Context, st Store, tag string) error {
	if tag == BuiltinDirect {
		return nil
	}
	all, err := st.List(ctx)
	if err != nil {
		return fmt.Errorf("list outbounds: %w", err)
	}
	if !slices.ContainsFunc(all, func(o Outbound) bool { return o.Tag == tag }) {
		return invalid(fmt.Sprintf("outbound %q does not exist", tag))
	}
	return nil
}
