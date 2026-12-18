package inbound

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net"
	"os"
	"slices"
	"strings"
	"time"
)

// Store 是 Service 需要的持久化能力，由 store.Inbounds 实现。
type Store interface {
	List(ctx context.Context) ([]Inbound, error) // 按创建顺序，含已停用的
	Get(ctx context.Context, id int64) (Inbound, error)
	Create(ctx context.Context, in Inbound) (Inbound, error)
	Update(ctx context.Context, in Inbound) error
	Delete(ctx context.Context, id int64) error
	// Cert 返回入站可以引用的面板证书 id；不存在时 ok 为 false。
	Cert(ctx context.Context, id int64) (c PanelCert, ok bool, err error)
	// RulesUsing 返回条件里引用入站 id 的路由规则（5.2，给人看的描述）；没有就是空。
	RulesUsing(ctx context.Context, id int64) ([]string, error)
}

// TxRunner 在一个数据库事务里运行 fn：st 绑定这个事务，apply 把事务里的数据库状态应用到 sing-box。
// fn 返回错误时事务回滚，所以应用失败不会留下半截数据——数据库与运行中的配置保持一致。
// 它由 app 实现（那里才同时认识数据库和 core），Service 不必知道 core 的存在。
type TxRunner interface {
	InTx(ctx context.Context, fn func(st Store, apply func(context.Context) error) error) error
}

// Config 是 Service 的依赖。
type Config struct {
	Store    Store    // 事务之外的只读查询
	Tx       TxRunner // 所有写操作都在它提供的事务里
	Reserved []int    // 面板自己占用的端口，入站不能用
	// PendingPorts 返回面板重启后才会占用的端口（设置里已保存、还没生效的面板端口），每次写入前现查；nil 表示没有。
	// Reserved 只是启动时的快照：只认它的话，改了面板端口、重启之前新建的入站能占住新端口，重启后面板就起不来。
	PendingPorts func(ctx context.Context) ([]int, error)

	// 以下两项只为测试而存在，零值取生产默认。
	PortRange [2]int             // 自动分配端口的范围（含两端）
	PortFree  func(int) bool     // 端口当前能否在本机监听
	CheckFile func(string) error // 文件能否作为证书/私钥读取；返回的错误会原样（带路径）给用户看
	Now       func() time.Time   // 创建时间
}

// 自动分配的端口范围：高端口，且在 Linux 默认的临时端口段（32768–60999）之下，
// 避免与本机出站连接随机占用的端口撞上；也远离 80/443。
const (
	autoPortLow  = 10000
	autoPortHigh = 32767
	// 随机挑到被占用的端口时重试的次数。范围有两万多个端口，这个上限只是防止在极端环境里死循环。
	autoPortTries = 50
)

// Service 是入站的增删改查。每次写操作都在同一个事务里"改库并应用到 sing-box"：
// sing-box 拒绝新配置（或启动失败）时，写入随事务一起回滚并把原因返回给调用方。
type Service struct {
	cfg Config
}

// NewService 校验依赖并补上默认值。
func NewService(cfg Config) (*Service, error) {
	if cfg.Store == nil || cfg.Tx == nil {
		return nil, errors.New("inbound: Store and Tx are required")
	}
	if cfg.PortRange == [2]int{} {
		cfg.PortRange = [2]int{autoPortLow, autoPortHigh}
	}
	if cfg.PortFree == nil {
		cfg.PortFree = portFree
	}
	if cfg.CheckFile == nil {
		cfg.CheckFile = readableFile
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Service{cfg: cfg}, nil
}

// List 返回所有入站。
func (s *Service) List(ctx context.Context) ([]Inbound, error) {
	return s.cfg.Store.List(ctx)
}

// Get 返回指定入站，不存在时返回 ErrNotFound。
func (s *Service) Get(ctx context.Context, id int64) (Inbound, error) {
	return s.cfg.Store.Get(ctx, id)
}

// Create 创建一个入站并让它立即生效。in.Port 为 0 表示自动挑一个空闲的高端口；
// ID、创建时间和启用状态由这里决定（新入站总是启用的），传入的值被忽略。
func (s *Service) Create(ctx context.Context, in Inbound) (Inbound, error) {
	reserved, err := s.reserved(ctx)
	if err != nil {
		return Inbound{}, err
	}
	var created Inbound
	err = s.cfg.Tx.InTx(ctx, func(st Store, apply func(context.Context) error) error {
		all, err := st.List(ctx)
		if err != nil {
			return fmt.Errorf("list inbounds: %w", err)
		}
		if in.Port == 0 {
			if in.Port, err = s.pickPort(all, reserved, in.ListensUDP()); err != nil {
				return err
			}
		}
		in.ID, in.Enabled, in.CreatedAt = 0, true, s.cfg.Now().UTC().Truncate(time.Second)
		if err := s.validate(ctx, st, &in); err != nil {
			return err
		}
		if err := checkConflicts(all, in, reserved); err != nil {
			return err
		}
		if created, err = st.Create(ctx, in); err != nil {
			return err
		}
		return apply(ctx)
	})
	if err != nil {
		return Inbound{}, err
	}
	return created, nil
}

// Update 用 in 替换入站的定义（名称、端口、TLS、传输、协议参数）。协议、创建时间和启用状态不随之改变：
// 前者不能改，启用与否走 SetEnabled，免得一个漏写 enabled 的请求悄悄把入站停掉。
// in 应当是读到的对象改过之后原样交回；Reality 的私钥为空会被当作"重新生成"。
// in.Port 为 0 表示保持原端口。
func (s *Service) Update(ctx context.Context, id int64, in Inbound) (Inbound, error) {
	reserved, err := s.reserved(ctx)
	if err != nil {
		return Inbound{}, err
	}
	var updated Inbound
	err = s.cfg.Tx.InTx(ctx, func(st Store, apply func(context.Context) error) error {
		old, err := st.Get(ctx, id)
		if err != nil {
			return err
		}
		in.ID, in.Protocol, in.Enabled, in.CreatedAt = old.ID, old.Protocol, old.Enabled, old.CreatedAt
		if in.Port == 0 {
			in.Port = old.Port
		}
		if err := s.validate(ctx, st, &in); err != nil {
			return err
		}
		all, err := st.List(ctx)
		if err != nil {
			return fmt.Errorf("list inbounds: %w", err)
		}
		if err := checkConflicts(all, in, reserved); err != nil {
			return err
		}
		if err := st.Update(ctx, in); err != nil {
			return err
		}
		updated = in
		return apply(ctx)
	})
	if err != nil {
		return Inbound{}, err
	}
	return updated, nil
}

// SetEnabled 启用或停用入站。停用的入站不进 sing-box 配置，但仍占着自己的端口。
func (s *Service) SetEnabled(ctx context.Context, id int64, enabled bool) (Inbound, error) {
	var updated Inbound
	err := s.cfg.Tx.InTx(ctx, func(st Store, apply func(context.Context) error) error {
		in, err := st.Get(ctx, id)
		if err != nil {
			return err
		}
		in.Enabled = enabled
		if err := st.Update(ctx, in); err != nil {
			return err
		}
		updated = in
		return apply(ctx)
	})
	if err != nil {
		return Inbound{}, err
	}
	return updated, nil
}

// Delete 删除入站并让配置生效。
// 被路由规则引用的入站删不掉（409，列出规则）：规则按入站 id 引用，入站删了规则就只剩一个永远不会命中的条件，
// 而规则的作者多半以为它还在起作用。停用不受限制，停用的入站上本来就没有流量。
func (s *Service) Delete(ctx context.Context, id int64) error {
	return s.cfg.Tx.InTx(ctx, func(st Store, apply func(context.Context) error) error {
		old, err := st.Get(ctx, id)
		if err != nil {
			return err
		}
		refs, err := st.RulesUsing(ctx, id)
		if err != nil {
			return fmt.Errorf("look up route rules: %w", err)
		}
		if len(refs) > 0 {
			return &ConflictError{Msg: fmt.Sprintf("inbound %q is used by %s; remove it from those rules first", old.Name, strings.Join(refs, ", "))}
		}
		if err := st.Delete(ctx, id); err != nil {
			return err
		}
		return apply(ctx)
	})
}

// validate 是 Normalize 加上需要查库、碰文件系统的检查，所以放在 Service 而不是纯函数的 Normalize 里。
// st 是写事务里的存储，读到的证书状态与这次写入一起排序。
//
// 证书和私钥文件必须现在就可读：没装核心时没有 sing-box check 兜底，写错的路径会安静地存进库里，
// 装好核心之后让每一次应用配置（包括不相干入站的增改）都失败，直到有人找到它。
// 面板证书只能绑定已签发的：没有文件的证书写进配置，sing-box 起不来，这次写入会随 Apply 一起回滚。
// 只在创建和编辑时检查；停用、删除不检查，文件丢了的入站必须还能被停用或删除。
func (s *Service) validate(ctx context.Context, st Store, in *Inbound) error {
	if err := Normalize(in); err != nil {
		return err
	}
	if in.TLS.Mode != TLSCert {
		return nil
	}
	certFile, keyFile := in.TLS.CertificatePath, in.TLS.KeyPath
	if in.TLS.CertID != 0 {
		c, ok, err := st.Cert(ctx, in.TLS.CertID)
		if err != nil {
			return fmt.Errorf("look up certificate: %w", err)
		}
		if !ok {
			return invalid(fmt.Sprintf("certificate %d does not exist", in.TLS.CertID))
		}
		if !c.Issued {
			return invalid(fmt.Sprintf("the certificate for %s has not been issued yet; bind it once it is issued", c.Domain))
		}
		certFile, keyFile = c.CertFile, c.KeyFile
	}
	if err := s.cfg.CheckFile(certFile); err != nil {
		return invalid(fmt.Sprintf("certificate file is not usable: %v", err))
	}
	if err := s.cfg.CheckFile(keyFile); err != nil {
		return invalid(fmt.Sprintf("key file is not usable: %v", err))
	}
	return nil
}

// readableFile 要求 path 是一个能打开读取的普通文件（sing-box 与面板同一用户，能读才算数）。
func readableFile(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", path)
	}
	return nil
}

// reserved 是入站不能用的端口：启动时的 Reserved 加上重启后才生效的 PendingPorts。
// 在写事务之外读：PendingPorts 走事务外的连接，不该在持有写锁（见 store.Open）时去读；面板端口改动很少，这点先后差可以接受。
func (s *Service) reserved(ctx context.Context) ([]int, error) {
	if s.cfg.PendingPorts == nil {
		return s.cfg.Reserved, nil
	}
	pending, err := s.cfg.PendingPorts(ctx)
	if err != nil {
		return nil, fmt.Errorf("pending panel ports: %w", err)
	}
	return append(slices.Clip(s.cfg.Reserved), pending...), nil
}

// checkConflicts 检查 in 的名称和端口是否与其他入站或面板自己（reserved）冲突。
// 这里的检查在写事务内进行（事务一开始就拿写锁，见 store.Open），数据库里的唯一约束只是兜底。
func checkConflicts(all []Inbound, in Inbound, reserved []int) error {
	for _, other := range all {
		if other.ID == in.ID {
			continue
		}
		if other.Name == in.Name {
			return &ConflictError{Msg: fmt.Sprintf("an inbound named %q already exists", in.Name)}
		}
		if other.Port == in.Port {
			return &ConflictError{Msg: fmt.Sprintf("port %d is already used by inbound %q", in.Port, other.Name)}
		}
	}
	if slices.Contains(reserved, in.Port) {
		return &ConflictError{Msg: fmt.Sprintf("port %d is used by the panel itself", in.Port)}
	}
	return checkHopRanges(all, in)
}

// checkHopRanges 保证端口跳跃的转发不会截走别人的端口。转发只重定向 UDP，所以只有监听 UDP 的入站（Hysteria2、TUIC、Naive 的 QUIC）
// 会被盖住：in 的范围不能盖住它们的端口，别人的范围也不能盖住 in 的端口（in 是 UDP 时）；
// 范围之间不能重叠（nft 的同一条链里先匹配者生效，另一个悄悄失效）。
// 面板自己的端口（面板、统计接口、Clash API、证书验证）都是 TCP，不受影响，所以范围可以盖住它们。
// in 自己的端口落在自己的范围里没问题（转发到它自己）。
func checkHopRanges(all []Inbound, in Inbound) error {
	mine := in.Options.PortRanges()
	for _, other := range all {
		if other.ID == in.ID {
			continue
		}
		if in.ListensUDP() && containsPort(other.Options.PortRanges(), in.Port) {
			return &ConflictError{Msg: fmt.Sprintf("port %d is inside the port hopping range of inbound %q", in.Port, other.Name)}
		}
		if other.ListensUDP() && containsPort(mine, other.Port) {
			return &ConflictError{Msg: fmt.Sprintf("port hopping range covers UDP port %d of inbound %q", other.Port, other.Name)}
		}
		for _, a := range mine {
			for _, b := range other.Options.PortRanges() {
				if a[0] <= b[1] && b[0] <= a[1] {
					return &ConflictError{Msg: fmt.Sprintf("port hopping range overlaps the one of inbound %q", other.Name)}
				}
			}
		}
	}
	return nil
}

func containsPort(ranges [][2]int, p int) bool {
	return slices.ContainsFunc(ranges, func(r [2]int) bool { return r[0] <= p && p <= r[1] })
}

// pickPort 随机挑一个既不在已有入站里、也不是面板端口、且本机当前空闲的端口。
// udp 为真（新入站监听 UDP）时还要避开已有入站的端口跳跃范围，否则它一定被 checkHopRanges 以 409 拒绝。
func (s *Service) pickPort(all []Inbound, reserved []int, udp bool) (int, error) {
	lo, hi := s.cfg.PortRange[0], s.cfg.PortRange[1]
	for range autoPortTries {
		p := lo + rand.IntN(hi-lo+1)
		if slices.Contains(reserved, p) || slices.ContainsFunc(all, func(in Inbound) bool {
			return in.Port == p || (udp && containsPort(in.Options.PortRanges(), p))
		}) {
			continue
		}
		if s.cfg.PortFree(p) {
			return p, nil
		}
	}
	return 0, fmt.Errorf("no free port found in %d-%d after %d tries", lo, hi, autoPortTries)
}

// portFree 试着在 TCP 和 UDP 上各监听一次：入站协议两种都有（Hysteria2、TUIC 是 UDP），
// 任何一种被占用都不能选。
func portFree(port int) bool {
	addr := fmt.Sprintf(":%d", port)
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return false
	}
	_ = l.Close()
	pc, err := net.ListenPacket("udp", addr)
	if err != nil {
		return false
	}
	_ = pc.Close()
	return true
}
