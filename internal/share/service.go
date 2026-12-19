package share

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"

	"github.com/KnifelfStudio/cantabox/internal/inbound"
	"github.com/KnifelfStudio/cantabox/internal/user"
)

// Source 是生成链接要读的数据。Bindings 含停用与被暂停用户的绑定：管理员要能把凭据发给暂时不可用的用户。
type Source interface {
	Users(ctx context.Context) ([]user.User, error)
	Inbounds(ctx context.Context) ([]inbound.Inbound, error)
	Bindings(ctx context.Context) ([]user.Binding, error)
}

// Hosts 决定入站没有自己的节点地址时链接里写哪个（requestHost 是这次请求访问面板用的主机，设置里没填时的最后退路）。
type Hosts interface {
	NodeHost(ctx context.Context, requestHost string) (string, error)
}

// Config 是 Service 的依赖。
type Config struct {
	Source Source
	Hosts  Hosts
}

// Service 为用户生成各入站下的分享链接。
type Service struct{ cfg Config }

func NewService(cfg Config) (*Service, error) {
	if cfg.Source == nil || cfg.Hosts == nil {
		return nil, errors.New("share: Source and Hosts are required")
	}
	return &Service{cfg: cfg}, nil
}

// Request 选择要哪些用户的链接。
type Request struct {
	UserIDs     []int64 // 空表示所有用户
	RequestHost string
}

// Link 是用户在一个入站下的分享链接。
type Link struct {
	InboundID   int64
	InboundName string
	Protocol    inbound.Protocol
	Enabled     bool // 入站是否启用：停用的入站链接连不上，界面据此提示
	URL         string
}

// UserLinks 是一个用户的全部链接，按入站 id 排序。没有绑定任何入站的用户 Links 为空。
type UserLinks struct {
	UserID int64
	Name   string
	Links  []Link
}

// Links 返回所选用户（按 id 升序）的分享链接。指定的用户不存在时返回 user.ErrNotFound。
func (s *Service) Links(ctx context.Context, req Request) ([]UserLinks, error) {
	users, err := s.cfg.Source.Users(ctx)
	if err != nil {
		return nil, err
	}
	inbounds, err := s.cfg.Source.Inbounds(ctx)
	if err != nil {
		return nil, err
	}
	bindings, err := s.cfg.Source.Bindings(ctx)
	if err != nil {
		return nil, err
	}

	selected := users
	if len(req.UserIDs) > 0 {
		selected = nil
		for _, id := range req.UserIDs {
			i := slices.IndexFunc(users, func(u user.User) bool { return u.ID == id })
			if i < 0 {
				return nil, user.ErrNotFound
			}
			selected = append(selected, users[i])
		}
		slices.SortFunc(selected, func(a, b user.User) int { return int(a.ID - b.ID) })
		selected = slices.CompactFunc(selected, func(a, b user.User) bool { return a.ID == b.ID })
	}

	// 全局地址只在确有节点没有自己的地址时才取，多个用户共用一次。
	host := sync.OnceValues(func() (string, error) { return s.cfg.Hosts.NodeHost(ctx, req.RequestHost) })
	out := make([]UserLinks, 0, len(selected))
	for _, u := range selected {
		ul := UserLinks{UserID: u.ID, Name: u.Name, Links: []Link{}}
		nodes := Nodes(u.ID, inbounds, bindings)
		if err := FillHost(nodes, host); err != nil {
			return nil, err
		}
		for _, n := range nodes {
			in := n.Inbound
			link, err := Build(n)
			if err != nil {
				return nil, fmt.Errorf("link for user %q on inbound %q: %w", u.Name, in.Name, err)
			}
			ul.Links = append(ul.Links, Link{InboundID: in.ID, InboundName: in.Name, Protocol: in.Protocol, Enabled: in.Enabled, URL: link})
		}
		out = append(out, ul)
	}
	return out, nil
}

// Nodes 返回用户 userID 在他绑定的各入站下的节点，顺序同 bindings（store 给出的是按入站 id）。
// 停用的入站也在其中（Inbound.Enabled 为 false），取舍由调用方决定：分享链接标出来，订阅跳过。
// 分享链接与订阅共用它，"节点 = 入站 + 节点地址 + 用户在该入站下的身份"这条规则只写在这里。
// 节点地址取入站自己的，没有的留空，由 FillHost 补上全局地址。
func Nodes(userID int64, inbounds []inbound.Inbound, bindings []user.Binding) []Node {
	byID := make(map[int64]inbound.Inbound, len(inbounds))
	for _, in := range inbounds {
		byID[in.ID] = in
	}
	var out []Node
	for _, b := range bindings {
		if b.UserID != userID {
			continue
		}
		in, ok := byID[b.InboundID]
		if !ok {
			continue // 绑定随入站级联删除，读取之间被删掉才会出现
		}
		out = append(out, Node{Inbound: in, Host: in.NodeAddress, Account: Account{Name: b.UserName, Credential: b.Credential}})
	}
	return out
}

// FillHost 给没有自己节点地址的节点补上全局地址。get 取全局地址，只在确有节点没有地址时才调用（至多一次）：
// 入站都填了自己的地址时，设置里没填节点地址也不该让链接或订阅失败。get 出错时原样返回，节点不变。
func FillHost(nodes []Node, get func() (string, error)) error {
	var (
		host  string
		asked bool
	)
	for i := range nodes {
		if nodes[i].Host != "" {
			continue
		}
		if !asked {
			h, err := get()
			if err != nil {
				return err
			}
			host, asked = h, true
		}
		nodes[i].Host = host
	}
	return nil
}
