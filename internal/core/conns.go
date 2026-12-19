package core

// 在线连接（6.2）。sing-box 1.14.4 里能列出连接的只有 Clash API（V2Ray API 只有计数器）：GET /connections 给出每条连接的
// id、入站（"vless/in-1"）、来源 IP 与端口、目标、出站链、开始时间与字节数，DELETE /connections/{id} 关掉它（源码
// experimental/clashapi/connections.go，实测断开后客户端那一侧的连接随之结束，其余连接不受影响）。
// 它**没有用户**：连接对象的 JSON 里不输出 metadata.User。用户只出现在核心的日志里，ConnUsers 从那里按"入站 + 来源地址"对出来。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/conns"
	"github.com/KnifelfStudio/cantabox/internal/store"
)

// Clash API 的本机端口与密钥（settings 键）。由面板在首次启动时选定并保存（见 app 的 ensureClashAPI），之后不变，
// 生成的配置才是稳定的；缺失时配置里不写 clash_api。接口能断开连接、切换分组，所以只监听本机并要密钥：
// 本机的其他进程拿不到数据目录里的库，也就调不了它。
const (
	SettingClashAPIPort   = "core.clash_api_port"
	SettingClashAPISecret = "core.clash_api_secret"
)

// clashAPI 是配置里的 experimental.clash_api。不写 external_ui：面板不提供 Clash 的网页面板。
type clashAPI struct {
	ExternalController string `json:"external_controller"`
	Secret             string `json:"secret"`
}

// clashAPISettings 读端口与密钥；任一缺失或不合格时 ok 为 false。通过 q 读取，同一事务里刚写的值马上可见。
func clashAPISettings(ctx context.Context, q store.Querier) (api clashAPI, ok bool, err error) {
	kv := store.NewSettings(q)
	port, err := kv.Get(ctx, SettingClashAPIPort)
	if errors.Is(err, store.ErrNotFound) {
		return clashAPI{}, false, nil
	}
	if err != nil {
		return clashAPI{}, false, fmt.Errorf("read %s: %w", SettingClashAPIPort, err)
	}
	secret, err := kv.Get(ctx, SettingClashAPISecret)
	if errors.Is(err, store.ErrNotFound) {
		return clashAPI{}, false, nil
	}
	if err != nil {
		return clashAPI{}, false, fmt.Errorf("read %s: %w", SettingClashAPISecret, err)
	}
	p, err := strconv.Atoi(port)
	if err != nil || p <= 0 || p >= 65536 || secret == "" {
		return clashAPI{}, false, nil
	}
	return clashAPI{ExternalController: statsAddr(p), Secret: secret}, true, nil
}

// ConnSource 把核心的 Clash API 接成 conns.Source。
type ConnSource struct {
	m      *Manager
	users  *ConnUsers
	client *http.Client
}

var _ conns.Source = (*ConnSource)(nil)

// clashTimeout 是一次请求的上限：本机接口，连接再多也只是一份 JSON。
const clashTimeout = 5 * time.Second

// maxClashBody 是连接列表响应的上限：一条连接约 500 字节，够几万条。
const maxClashBody = 32 << 20

// NewConnSource 的 users 必须同时接在核心 Supervisor 的 OnLine 上，否则所有连接都认不出用户。
func NewConnSource(m *Manager, users *ConnUsers) *ConnSource {
	// 自己的 Transport：不走环境变量里的代理（本机地址本来也不走，写明更稳），也不与别处共用连接池。
	return &ConnSource{m: m, users: users, client: &http.Client{Timeout: clashTimeout, Transport: &http.Transport{}}}
}

type clashTarget struct {
	api clashAPI
	pid int
}

// target 判断此刻能不能调，能的话给出地址、密钥和当前核心进程。与 StatsSource.target 同一套判断。
func (s *ConnSource) target(ctx context.Context) (clashTarget, error) {
	st := s.m.Status(ctx)
	if st.State == StateNotInstalled || st.Version == "" {
		return clashTarget{}, conns.ErrNotRunning
	}
	if !st.Features.ClashAPI {
		return clashTarget{}, conns.ErrUnsupported
	}
	api, ok, err := clashAPISettings(ctx, s.m.opts.DB)
	if err != nil {
		return clashTarget{}, err
	}
	if !ok {
		return clashTarget{}, conns.ErrUnsupported
	}
	if st.State != StateRunning {
		return clashTarget{}, conns.ErrNotRunning
	}
	return clashTarget{api: api, pid: st.PID}, nil
}

// do 发一个请求。连不上时若核心恰好在重启（改配置、崩溃），按"没在运行"处理，页面下一轮就好；否则原样报错。
func (s *ConnSource) do(ctx context.Context, method, path string) (*http.Response, error) {
	t, err := s.target(ctx)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://"+t.api.ExternalController+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+t.api.Secret)
	resp, err := s.client.Do(req)
	if err != nil {
		if after, terr := s.target(ctx); terr != nil || after.pid != t.pid {
			return nil, conns.ErrNotRunning
		}
		return nil, fmt.Errorf("clash api: %w", err)
	}
	if resp.StatusCode/100 != 2 {
		resp.Body.Close()
		return nil, fmt.Errorf("clash api: %s %s: %s", method, path, resp.Status)
	}
	return resp, nil
}

// Connections 实现 conns.Source。
func (s *ConnSource) Connections(ctx context.Context) ([]conns.Conn, error) {
	resp, err := s.do(ctx, http.MethodGet, "/connections")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var body struct {
		Connections []clashConn `json:"connections"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxClashBody)).Decode(&body); err != nil {
		return nil, fmt.Errorf("clash api: decode connections: %w", err)
	}
	// 改名会重启核心、断开所有连接，所以按此刻的名称对回用户就是对的。
	ids, err := userIDsByName(ctx, s.m.opts.DB)
	if err != nil {
		return nil, err
	}
	return toConns(body.Connections, func(tag string, src netip.AddrPort) int64 { return ids[s.users.lookup(tag, src)] }), nil
}

// connID 是 sing-box 给连接的 uuid。id 会拼进请求路径，只放行这种写法。
var connID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// Close 实现 conns.Source。
func (s *ConnSource) Close(ctx context.Context, id string) error {
	if !connID.MatchString(id) {
		return conns.ErrNotFound
	}
	resp, err := s.do(ctx, http.MethodDelete, "/connections/"+id)
	if err != nil {
		return err
	}
	return resp.Body.Close()
}

// clashConn 是 Clash API 连接列表里的一项（只取用得到的字段）。
type clashConn struct {
	ID       string `json:"id"`
	Metadata struct {
		Network         string `json:"network"`
		Type            string `json:"type"` // "<入站类型>/<入站 tag>"
		SourceIP        string `json:"sourceIP"`
		SourcePort      string `json:"sourcePort"`
		DestinationIP   string `json:"destinationIP"`
		DestinationPort string `json:"destinationPort"`
		Host            string `json:"host"` // 目标域名（嗅探到的或客户端给的）；目标是 IP 时为空
	} `json:"metadata"`
	Upload   int64     `json:"upload"`
	Download int64     `json:"download"`
	Start    time.Time `json:"start"`
	Chains   []string  `json:"chains"` // 出站链，第一个是最终拨号的出站（sing-box 把链倒过来了）
}

// toConns 把 Clash API 的连接换成 conns.Conn，用户由 user 按"入站 tag + 来源"查。
func toConns(list []clashConn, user func(tag string, src netip.AddrPort) int64) []conns.Conn {
	out := make([]conns.Conn, 0, len(list))
	for _, c := range list {
		md := c.Metadata
		_, tag, _ := strings.Cut(md.Type, "/")
		conn := conns.Conn{ID: c.ID, Network: md.Network, Up: c.Upload, Down: c.Download, Start: c.Start}
		conn.InboundID, _ = inboundIDFromTag(tag)
		if src, ok := parseSource(net.JoinHostPort(md.SourceIP, md.SourcePort)); ok {
			conn.Source = src
			conn.UserID = user(tag, src)
		}
		host := md.Host
		if host == "" {
			host = md.DestinationIP
		}
		conn.Destination = net.JoinHostPort(host, md.DestinationPort)
		if len(c.Chains) > 0 {
			conn.Outbound = c.Chains[0]
		}
		out = append(out, conn)
	}
	return out
}

// inboundIDFromTag 是 inboundTag 的逆。
func inboundIDFromTag(tag string) (int64, bool) {
	rest, ok := strings.CutPrefix(tag, "in-")
	if !ok {
		return 0, false
	}
	id, err := strconv.ParseInt(rest, 10, 64)
	return id, err == nil && id > 0
}

// parseSource 解析 "ip:port"，IPv4 映射的 IPv6 地址还原成 IPv4：日志与 Clash API 对同一个来源的写法可能不同。
func parseSource(s string) (netip.AddrPort, bool) {
	ap, err := netip.ParseAddrPort(s)
	if err != nil {
		return netip.AddrPort{}, false
	}
	return netip.AddrPortFrom(ap.Addr().Unmap(), ap.Port()), true
}

// connLine 匹配核心日志里入站认出一条连接的行（已去掉时间与级别前缀，见 parseLogLine），1.14.4 源码与实测：
//
//	[2238570576 0ms] inbound/vless[in-1]: inbound connection from 127.0.0.1:59068        ← 监听器（TCP）或 QUIC 入站的每个流
//	[2238570576 1ms] inbound/vless[in-1]: [user-1] inbound connection to 127.0.0.1:21099  ← 认证之后，同一个日志 id
//	[3829102 0ms] inbound/naive[in-7]: [user-2] inbound connection from 1.2.3.4:5000       ← Naive 一行里两样都有
//	[3829102 0ms] inbound/vless[in-1]: [user-1] inbound packet addr connection             ← VLESS 的 packetaddr，没有地址
//
// 分组：日志 id、入站 tag、用户名（可无）、from/to（可无）、地址。
var connLine = regexp.MustCompile(`^\[(\d+) [^\]]*\] inbound/[^\[\]: ]+\[([^\]]+)\]: (?:\[([^\]]+)\] )?inbound (?:packet (?:addr )?)?connection(?: (from|to) (\S+))?`)

// connUsersLimit 是 ConnUsers 每张表一代的条目数（见 genMap）。
const connUsersLimit = 4096

// ConnUsers 从核心日志里认出每条连接属于哪个用户：Clash API 给的连接只有来源地址，而入站认证出的用户名只写在日志里。
// 同一条连接的日志行带同一个 id，"from" 行给出来源、带用户名的行给出用户，于是有 id → 来源 → 用户。
// 一个来源地址（客户端的 IP 与端口）在一个入站上就是一条 TCP 连接或一条 QUIC 连接，上面多路复用的子连接、流都属于同一个用户，
// 所以按"入站 tag + 来源"记用户就够了。
//
// ponytail: 尽力而为。面板启动前、核心输出被截断时的连接认不出；两张表有界（两代各 connUsersLimit 条），
// 连接很多而长时间没人打开连接页时，早先建立的长连接会被挤掉、显示为认不出。要可靠就得核心在 Clash API 里输出用户（上游没有）。
type ConnUsers struct {
	mu    sync.Mutex
	srcOf genMap[string, string] // 日志 id → 入站 tag + 来源
	user  genMap[string, string] // 入站 tag + 来源 → sing-box 用户名
}

func NewConnUsers() *ConnUsers {
	return &ConnUsers{srcOf: newGenMap[string, string](connUsersLimit), user: newGenMap[string, string](connUsersLimit)}
}

func connKey(tag string, src netip.AddrPort) string { return tag + "|" + src.String() }

// Observe 读一行核心输出，接在 SupervisorConfig.OnLine 上。
func (u *ConnUsers) Observe(line string) {
	if !strings.Contains(line, "inbound connection") && !strings.Contains(line, "inbound packet") { // 绝大多数行不是，省掉正则
		return
	}
	m := connLine.FindStringSubmatch(line)
	if m == nil {
		return
	}
	logID, tag, name, dir, addr := m[1], m[2], m[3], m[4], m[5]
	u.mu.Lock()
	defer u.mu.Unlock()
	var key string
	if dir == "from" {
		src, ok := parseSource(addr)
		if !ok {
			return
		}
		key = connKey(tag, src)
		u.srcOf.put(logID, key)
	} else if k, ok := u.srcOf.get(logID); ok {
		key = k
	} else {
		return
	}
	if name != "" {
		u.user.put(key, name)
	}
}

// lookup 返回这个来源上认出的 sing-box 用户名，认不出为空串。
func (u *ConnUsers) lookup(tag string, src netip.AddrPort) string {
	u.mu.Lock()
	defer u.mu.Unlock()
	name, _ := u.user.get(connKey(tag, src))
	return name
}

// genMap 是有界的映射：当前一代写满就降为旧的一代、丢掉更旧的；读到旧一代里的键时提回当前一代，常被读的键因此留得住。
type genMap[K comparable, V any] struct {
	cur, old map[K]V
	limit    int
}

func newGenMap[K comparable, V any](limit int) genMap[K, V] {
	return genMap[K, V]{cur: map[K]V{}, old: map[K]V{}, limit: limit}
}

func (g *genMap[K, V]) put(k K, v V) {
	g.cur[k] = v
	if len(g.cur) >= g.limit {
		g.old, g.cur = g.cur, map[K]V{}
	}
}

func (g *genMap[K, V]) get(k K) (V, bool) {
	if v, ok := g.cur[k]; ok {
		return v, true
	}
	v, ok := g.old[k]
	if ok {
		g.put(k, v)
	}
	return v, ok
}
