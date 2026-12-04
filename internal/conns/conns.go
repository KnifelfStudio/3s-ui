// Package conns 是在线连接（6.2）：列出经入站进来、此刻还开着的连接，按需断开某一条或某个用户的全部。
// 连接从哪里来（向 sing-box 要列表、认出是哪个用户）由 core 实现，这里只有可用性与断开的规则。
package conns

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"time"
)

// Conn 是一条经面板入站进来、此刻还开着的连接。
type Conn struct {
	ID        string // 核心给的标识（uuid），断开时用
	Network   string // tcp / udp
	InboundID int64  // 0：不是面板的入站（不会出现）
	// UserID 为 0 表示没认出是哪个用户：核心的连接列表里没有用户，core 从核心日志里对出来（见 core.ConnUsers），对不上的就是 0。
	UserID      int64
	Source      netip.AddrPort // 客户端的地址
	Destination string         // 要访问的域名或 IP 加端口
	Outbound    string         // 最终经由的出站（tag）
	Start       time.Time
	Up, Down    int64 // 这条连接至今的字节数
}

// 此刻列不出连接的原因，Source 返回它们。
var (
	// ErrUnsupported：核心没有编译 Clash API（with_clash_api），要换核心。
	ErrUnsupported = errors.New("conns: the core has no Clash API")
	// ErrNotRunning：核心没在运行，等它起来就好。
	ErrNotRunning = errors.New("conns: the core is not running")
	// ErrNotFound：要断开的连接已经不在了（自己结束了，或刚被断开）。
	ErrNotFound = errors.New("conns: no such connection")
)

// Source 是连接的来源，由 core 实现（只有它认识 sing-box）。
type Source interface {
	// Connections 返回此刻全部的连接，或上面前两个错误之一。
	Connections(ctx context.Context) ([]Conn, error)
	// Close 断开一条连接；id 不存在时也不报错（核心的接口就是这样）。
	Close(ctx context.Context, id string) error
}

// Reason 说明为什么此刻没有连接列表。
const (
	ReasonUnsupported = "unsupported"
	ReasonNotRunning  = "not_running"
)

// Report 是连接列表的当前状态。Available 为 false 时 Conns 为空，Reason 说明原因（上面的常量）。
type Report struct {
	Available bool
	Reason    string
	Now       time.Time // 列出时的时刻：前端拿它与 Start 相减算已持续多久，不受浏览器时钟偏差影响
	Conns     []Conn    // 按开始时间从早到晚
}

// Service 提供给 API。
type Service struct {
	src Source
	Now func() time.Time // 缺省 time.Now，测试里换掉
}

func NewService(src Source) *Service { return &Service{src: src, Now: time.Now} }

func (s *Service) List(ctx context.Context) (Report, error) {
	list, err := s.src.Connections(ctx)
	r := Report{Now: s.Now(), Conns: []Conn{}} // 编码成 []，不是 null
	switch {
	case err == nil:
		r.Available = true
		r.Conns = append(r.Conns, list...)
		slices.SortStableFunc(r.Conns, func(a, b Conn) int { return a.Start.Compare(b.Start) })
	case errors.Is(err, ErrUnsupported):
		r.Reason = ReasonUnsupported
	case errors.Is(err, ErrNotRunning):
		r.Reason = ReasonNotRunning
	default:
		return Report{}, fmt.Errorf("list connections: %w", err)
	}
	return r, nil
}

// Close 断开一条连接。核心对不存在的 id 也回答成功，这里先查一遍，好让页面知道它其实早已断开（ErrNotFound）。
func (s *Service) Close(ctx context.Context, id string) error {
	list, err := s.src.Connections(ctx)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(list, func(c Conn) bool { return c.ID == id }) {
		return ErrNotFound
	}
	return s.src.Close(ctx, id)
}

// CloseUser 断开认出是这个用户的全部连接，返回断开了几条。认不出用户的连接不在其中。
// 断开不等于踢下线：客户端通常马上重连，要挡住他得停用这个用户（那会重启核心，所有连接本来就会断）。
func (s *Service) CloseUser(ctx context.Context, userID int64) (int, error) {
	if userID <= 0 { // 0 是"没认出"，不是一个用户：不能借它断开所有认不出的连接
		return 0, nil
	}
	list, err := s.src.Connections(ctx)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, c := range list {
		if c.UserID != userID {
			continue
		}
		if err := s.src.Close(ctx, c.ID); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}
