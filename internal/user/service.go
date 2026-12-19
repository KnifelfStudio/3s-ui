package user

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/KnifelfStudio/cantabox/internal/inbound"
)

// Store 是 Service 需要的持久化能力，由 store.Users 实现。
type Store interface {
	List(ctx context.Context) ([]User, error) // 按 id，InboundIDs 已填
	Get(ctx context.Context, id int64) (User, error)
	Create(ctx context.Context, u User) (User, error) // 只写用户本身，不写绑定
	Update(ctx context.Context, u User) error         // 覆盖名称、启用、配额、到期、重置日；不动绑定与暂停状态
	SetSuspended(ctx context.Context, id int64, reason Suspension) error
	Delete(ctx context.Context, id int64) error // 绑定随之级联删除
	Bind(ctx context.Context, userID, inboundID int64, c Credential) error
	Unbind(ctx context.Context, userID, inboundID int64) error
	Bindings(ctx context.Context) ([]Binding, error) // 全部用户的绑定（含停用、被暂停的），写入前核对凭据有没有重复
	// RulesUsing 返回条件里引用用户 id 的路由规则（5.5，给人看的描述，含停用的规则）；没有就是空。
	RulesUsing(ctx context.Context, id int64) ([]string, error)
}

// InboundSource 让 Service 知道有哪些入站、各是什么协议（凭据的形状由协议决定），由 store.Inbounds 实现。
type InboundSource interface {
	List(ctx context.Context) ([]inbound.Inbound, error)
}

// Tx 是一个事务里的所有仓库。
type Tx struct {
	Users    Store
	Inbounds InboundSource
	Usage    UsageStore
}

// TxRunner 在一个数据库事务里运行 fn：tx 绑定这个事务，apply 把事务里的数据库状态应用到 sing-box。
// fn 返回错误时事务回滚。与 inbound.TxRunner 同理，由 app 实现。
type TxRunner interface {
	InTx(ctx context.Context, fn func(tx Tx, apply func(context.Context) error) error) error
}

// Config 是 Service 的依赖。
type Config struct {
	Store Store      // 事务之外的只读查询
	Usage UsageStore // 同上，读流量累计
	Tx    TxRunner   // 所有写操作都在它提供的事务里
	Now   func() time.Time
	// Loc 是重置日"当天 0 点"所在的时区，默认本地时区（Docker 里由 TZ 决定）。
	Loc *time.Location
	// OnSuspend 在 Enforce 提交了暂停状态的变化（超额、到期、恢复）之后调用，供告警；创建与编辑用户时的变化是管理员自己做的，不报。
	// 在 Enforce 的协程里同步调用，必须立即返回。可选。
	OnSuspend func([]SuspensionChange)
}

const maxNameRunes = 64

// Service 是用户的增删改查。与入站一样，每次写操作都在同一个事务里"改库并应用到 sing-box"：
// 用户的启停与绑定会改变配置里的用户列表。
type Service struct {
	cfg Config
}

func NewService(cfg Config) (*Service, error) {
	if cfg.Store == nil || cfg.Usage == nil || cfg.Tx == nil {
		return nil, errors.New("user: Store, Usage and Tx are required")
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Loc == nil {
		cfg.Loc = time.Local
	}
	return &Service{cfg: cfg}, nil
}

// List 返回所有用户，Used 与 State 已按当前时间与流量算好。
func (s *Service) List(ctx context.Context) ([]User, error) {
	users, err := s.cfg.Store.List(ctx)
	if err != nil {
		return nil, err
	}
	periods, err := s.cfg.Usage.Periods(ctx)
	if err != nil {
		return nil, err
	}
	now := s.cfg.Now()
	for i := range users {
		v := Evaluate(users[i], periods[users[i].ID], now, s.cfg.Loc)
		users[i].Used, users[i].State = v.Used, v.State
	}
	return users, nil
}

func (s *Service) Get(ctx context.Context, id int64) (User, error) {
	return s.view(ctx, s.cfg.Store, s.cfg.Usage, id)
}

// view 读出用户并带上 Used 与 State。写操作在事务里调用它来取返回值：提交之后再读一次，
// 用户可能已被并发删除，写入明明生效了调用方却会拿到"不存在"。
func (s *Service) view(ctx context.Context, users Store, usage UsageStore, id int64) (User, error) {
	u, err := users.Get(ctx, id)
	if err != nil {
		return User{}, err
	}
	periods, err := usage.Periods(ctx)
	if err != nil {
		return User{}, err
	}
	v := Evaluate(u, periods[id], s.cfg.Now(), s.cfg.Loc)
	u.Used, u.State = v.Used, v.State
	return u, nil
}

// Create 创建用户，为 in.InboundIDs 里的每个入站定下一份凭据（手填的，或随机生成），并让它们立即生效。新用户总是启用的。
func (s *Service) Create(ctx context.Context, in Input) (User, error) {
	if err := normalize(&in); err != nil {
		return User{}, err
	}
	token, err := NewSubToken()
	if err != nil {
		return User{}, err
	}
	var result User
	err = s.cfg.Tx.InTx(ctx, func(tx Tx, apply func(context.Context) error) error {
		if err := s.checkName(ctx, tx.Users, in.Name, 0); err != nil {
			return err
		}
		known, err := knownInbounds(ctx, tx.Inbounds, in.InboundIDs)
		if err != nil {
			return err
		}
		creds, err := s.credentialsFor(ctx, tx.Users, in, known, 0)
		if err != nil {
			return err
		}
		created, err := tx.Users.Create(ctx, User{
			Name: in.Name, Enabled: true, QuotaBytes: in.QuotaBytes, ExpiresAt: in.ExpiresAt, ResetDay: in.ResetDay,
			SubToken: token, CreatedAt: s.cfg.Now().UTC().Truncate(time.Second),
		})
		if err != nil {
			return err
		}
		for _, id := range in.InboundIDs {
			if err := tx.Users.Bind(ctx, created.ID, id, creds[id]); err != nil {
				return err
			}
		}
		return s.finish(ctx, tx, apply, created.ID, &result)
	})
	if err != nil {
		return User{}, err
	}
	return result, nil
}

// Update 用 in 替换用户的设置与绑定。新绑定的入站生成新凭据，保持绑定的入站凭据不变（客户端不用更新），
// 不再绑定的入站删除凭据；in.Credentials 里手填了的已绑定入站替换凭据（接口不回显凭据，所以没填就是不变）。
// 启用状态与订阅令牌不随之改变：启停走 SetEnabled。
func (s *Service) Update(ctx context.Context, id int64, in Input) (User, error) {
	if err := normalize(&in); err != nil {
		return User{}, err
	}
	var result User
	err := s.cfg.Tx.InTx(ctx, func(tx Tx, apply func(context.Context) error) error {
		old, err := tx.Users.Get(ctx, id)
		if err != nil {
			return err
		}
		if err := s.checkName(ctx, tx.Users, in.Name, id); err != nil {
			return err
		}
		known, err := knownInbounds(ctx, tx.Inbounds, in.InboundIDs)
		if err != nil {
			return err
		}
		creds, err := s.credentialsFor(ctx, tx.Users, in, known, id)
		if err != nil {
			return err
		}
		changed := old
		changed.Name, changed.QuotaBytes, changed.ExpiresAt, changed.ResetDay = in.Name, in.QuotaBytes, in.ExpiresAt, in.ResetDay
		if err := tx.Users.Update(ctx, changed); err != nil {
			return err
		}
		for _, inboundID := range old.InboundIDs {
			if !slices.Contains(in.InboundIDs, inboundID) {
				if err := tx.Users.Unbind(ctx, id, inboundID); err != nil {
					return err
				}
			}
		}
		for _, inboundID := range in.InboundIDs {
			c, ok := creds[inboundID]
			if !ok { // 已绑定且没有手填：保持
				continue
			}
			if slices.Contains(old.InboundIDs, inboundID) { // 替换：Bind 不覆盖已有的凭据，先解除
				if err := tx.Users.Unbind(ctx, id, inboundID); err != nil {
					return err
				}
			}
			if err := tx.Users.Bind(ctx, id, inboundID, c); err != nil {
				return err
			}
		}
		return s.finish(ctx, tx, apply, id, &result)
	})
	if err != nil {
		return User{}, err
	}
	return result, nil
}

// finish 是改了配额、到期或绑定的写操作的收尾：先读出要返回的用户，再在同一个事务里重新判定暂停状态，最后 Apply。
// 返回值在 Apply 之前读：Apply 成功之后不应再有会让事务回滚的步骤（见 core.Manager.Apply 的说明）。
// 用量与状态由 Evaluate 算出、不依赖暂停状态，所以先读不会读到过时的值。
// 无论暂停状态有没有变都 Apply：绑定可能变了，配置没变时 Apply 不会重启核心。
func (s *Service) finish(ctx context.Context, tx Tx, apply func(context.Context) error, id int64, out *User) error {
	u, err := s.view(ctx, tx.Users, tx.Usage, id)
	if err != nil {
		return err
	}
	if _, err := s.settle(ctx, tx, s.cfg.Now()); err != nil {
		return err
	}
	if err := apply(ctx); err != nil {
		return err
	}
	*out = u
	return nil
}

// SetEnabled 启用或停用用户。停用的用户不进 sing-box 配置，但保留绑定和凭据，再启用时原样恢复。
func (s *Service) SetEnabled(ctx context.Context, id int64, enabled bool) (User, error) {
	var result User
	err := s.cfg.Tx.InTx(ctx, func(tx Tx, apply func(context.Context) error) error {
		u, err := tx.Users.Get(ctx, id)
		if err != nil {
			return err
		}
		u.Enabled = enabled
		if err := tx.Users.Update(ctx, u); err != nil {
			return err
		}
		if result, err = s.view(ctx, tx.Users, tx.Usage, id); err != nil {
			return err
		}
		return apply(ctx)
	})
	if err != nil {
		return User{}, err
	}
	return result, nil
}

// Delete 删除用户（连同他的所有凭据）并让配置生效。
//
// 被路由规则（含停用的）引用的用户删不掉（409，列出规则），而不是把他从规则里悄悄去掉：用户条件与其他条件之间是"且"，
// 去掉最后一个用户会让"这个用户的某些流量走某出站"变成"所有人的这些流量走某出站"，悄悄改变别人的去向；
// 规则留着一个不存在的用户也不对，作者多半以为它还在起作用。与入站被规则引用时一致。停用、暂停不受限制。
func (s *Service) Delete(ctx context.Context, id int64) error {
	return s.cfg.Tx.InTx(ctx, func(tx Tx, apply func(context.Context) error) error {
		old, err := tx.Users.Get(ctx, id)
		if err != nil {
			return err
		}
		refs, err := tx.Users.RulesUsing(ctx, id)
		if err != nil {
			return fmt.Errorf("look up route rules: %w", err)
		}
		if len(refs) > 0 {
			return &ConflictError{Msg: fmt.Sprintf("user %q is used by %s; remove the user from those rules first", old.Name, strings.Join(refs, ", "))}
		}
		if err := tx.Users.Delete(ctx, id); err != nil {
			return err
		}
		return apply(ctx)
	})
}

// normalize 校验 in 并整理成规范形式（名称去首尾空白，入站 id 去重排序）。
func normalize(in *Input) error {
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || utf8.RuneCountInString(in.Name) > maxNameRunes {
		return invalid(fmt.Sprintf("name must be 1-%d characters", maxNameRunes))
	}
	// 名称原样写进 sing-box 配置当用户名，流量统计（计数器 "user>>>名称>>>traffic>>>uplink"）与
	// 在线连接（日志里的 "[名称] inbound connection"）再按它对回用户，所以这两处的分隔符不能出现在名称里。
	// ":" 也不行：Naive 是 HTTP Basic 认证，"用户名:密码" 里的第一个冒号是分隔符，含冒号的用户名永远认证失败。
	if strings.Contains(in.Name, ">>>") || strings.ContainsAny(in.Name, "]:") || strings.ContainsFunc(in.Name, unicode.IsControl) {
		return invalid("name must not contain \">>>\", \"]\", \":\" or control characters")
	}
	if in.QuotaBytes < 0 {
		return invalid("quota must not be negative")
	}
	if in.ResetDay < 0 || in.ResetDay > 31 {
		return invalid("reset day must be between 0 (never) and 31")
	}
	if in.ExpiresAt != nil {
		t := in.ExpiresAt.UTC().Truncate(time.Second) // 库里存 Unix 秒，这里先取整，返回给调用方的值才与再读出来的一致
		in.ExpiresAt = &t
	}
	// 没有入站时也要是空切片而不是 nil，序列化成 [] 而不是 null。
	in.InboundIDs = append([]int64{}, slices.Compact(slices.Sorted(slices.Values(in.InboundIDs)))...)
	// 错误信息里不带手填的值。
	if in.DefaultPassword != "" && !passwordRe.MatchString(in.DefaultPassword) {
		return invalid("default " + passwordRule)
	}
	creds := make([]CredentialInput, 0, len(in.Credentials))
	for _, c := range in.Credentials {
		if c.UUID == "" && c.Password == "" {
			continue
		}
		if !slices.Contains(in.InboundIDs, c.InboundID) {
			return invalid(fmt.Sprintf("credentials given for inbound %d, which is not among the selected inbounds", c.InboundID))
		}
		if slices.ContainsFunc(creds, func(o CredentialInput) bool { return o.InboundID == c.InboundID }) {
			return invalid(fmt.Sprintf("inbound %d has more than one credentials entry", c.InboundID))
		}
		if c.UUID != "" {
			u, ok := normalizeUUID(c.UUID)
			if !ok {
				return invalid("uuid must look like xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx")
			}
			c.UUID = u
		}
		if c.Password != "" && !passwordRe.MatchString(c.Password) {
			return invalid(passwordRule)
		}
		creds = append(creds, c)
	}
	in.Credentials = creds
	return nil
}

// checkName 检查名称是否与其他用户重复（exceptID 是正在编辑的用户自己，创建时为 0）。
// 检查在写事务内进行，数据库里的唯一约束只是兜底。
func (s *Service) checkName(ctx context.Context, st Store, name string, exceptID int64) error {
	all, err := st.List(ctx)
	if err != nil {
		return fmt.Errorf("list users: %w", err)
	}
	for _, u := range all {
		if u.ID != exceptID && u.Name == name {
			return &ConflictError{Msg: fmt.Sprintf("a user named %q already exists", name)}
		}
	}
	return nil
}

// knownInbounds 确认 ids 都是存在的入站，返回全部入站（凭据的形状由协议决定，错误信息要用名称）。
func knownInbounds(ctx context.Context, src InboundSource, ids []int64) (map[int64]inbound.Inbound, error) {
	all, err := src.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("list inbounds: %w", err)
	}
	known := make(map[int64]inbound.Inbound, len(all))
	for _, in := range all {
		known[in.ID] = in
	}
	for _, id := range ids {
		if _, ok := known[id]; !ok {
			return nil, invalid(fmt.Sprintf("inbound %d does not exist", id))
		}
	}
	return known, nil
}

// credentialsFor 定下这次要写入的凭据（入站 id → 凭据），写入之前就把能查的都查完。新绑定的随机生成，默认密码盖掉随机出来的密码，
// 手填的再盖掉一层；已绑定的入站只有手填了才在原凭据上改（没有手填的不在结果里，保持原样）。
// 与其他用户在同一入站里撞上同样的 UUID（或以密码认人的协议的密码）时返回 409：服务端分不清他们，流量统计与按用户分流都会串。
// userID 是正在编辑的用户，创建时为 0。
func (s *Service) credentialsFor(ctx context.Context, st Store, in Input, known map[int64]inbound.Inbound, userID int64) (map[int64]Credential, error) {
	all, err := st.Bindings(ctx)
	if err != nil {
		return nil, err
	}
	current := map[int64]Credential{}
	var others []Binding
	for _, b := range all {
		if b.UserID == userID {
			current[b.InboundID] = b.Credential
		} else {
			others = append(others, b)
		}
	}
	typed := make(map[int64]CredentialInput, len(in.Credentials))
	for _, c := range in.Credentials {
		typed[c.InboundID] = c
	}
	out := map[int64]Credential{}
	for _, id := range in.InboundIDs {
		inb := known[id]
		c, bound := current[id]
		t, replaced := typed[id]
		if bound && !replaced {
			continue
		}
		if !bound {
			if c, err = NewCredential(inb.Protocol); err != nil {
				return nil, err
			}
			if c.Password != "" && in.DefaultPassword != "" {
				c.Password = in.DefaultPassword
			}
		}
		kind := credentialKinds[inb.Protocol]
		if t.UUID != "" {
			if !kind.uuid {
				return nil, invalid(fmt.Sprintf("inbound %q (%s) has no uuid", inb.Name, inb.Protocol))
			}
			c.UUID = t.UUID
		}
		if t.Password != "" {
			if !kind.password {
				return nil, invalid(fmt.Sprintf("inbound %q (%s) has no password", inb.Name, inb.Protocol))
			}
			c.Password = t.Password
		}
		for _, o := range others {
			if o.InboundID != id {
				continue
			}
			if kind.uuid && c.UUID == o.UUID {
				return nil, &ConflictError{Msg: fmt.Sprintf("inbound %q: another user already has this UUID", inb.Name)}
			}
			if kind.byPassword && c.Password == o.Password {
				return nil, &ConflictError{Msg: fmt.Sprintf("inbound %q: another user already has this password", inb.Name)}
			}
		}
		out[id] = c
	}
	return out, nil
}
