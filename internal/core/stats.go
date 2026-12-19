package core

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"

	"github.com/KnifelfStudio/cantabox/internal/store"
	"github.com/KnifelfStudio/cantabox/internal/traffic"
)

// SettingStatsPort 是核心 V2Ray API 监听的本机端口（settings 键）。由面板在首次启动时选定并保存
// （见 app 的 ensureStatsPort），之后不再变化，这样生成的配置才是稳定的；缺失时配置里不写统计一节。
const SettingStatsPort = "core.stats_port"

// statsHost 只监听本机：这个接口没有认证。
const statsHost = "127.0.0.1"

func statsAddr(port int) string { return net.JoinHostPort(statsHost, strconv.Itoa(port)) }

// statsPort 读取统计端口；未设置或不是有效端口时 ok 为 false。通过 q 读取，同一事务里刚写的值马上可见。
func statsPort(ctx context.Context, q store.Querier) (port int, ok bool, err error) {
	v, err := store.NewSettings(q).Get(ctx, SettingStatsPort)
	if errors.Is(err, store.ErrNotFound) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("read %s: %w", SettingStatsPort, err)
	}
	port, err = strconv.Atoi(v)
	return port, err == nil && port > 0 && port < 65536, nil
}

// StatsSource 把核心的 V2Ray API 接成 traffic.Source。
type StatsSource struct {
	m      *Manager
	client *statsClient
}

var _ traffic.Source = (*StatsSource)(nil)

func NewStatsSource(m *Manager) *StatsSource {
	return &StatsSource{m: m, client: newStatsClient(statsTimeout)}
}

// Ready 实现 traffic.Source。
func (s *StatsSource) Ready(ctx context.Context) error {
	_, err := s.target(ctx)
	return err
}

type statsTarget struct {
	addr string
	pid  int
}

// target 判断此刻能不能读，能的话给出地址和当前核心进程。
func (s *StatsSource) target(ctx context.Context) (statsTarget, error) {
	st := s.m.Status(ctx)
	// 没装核心、或这次没能读出版本（Version 为空）时，Features 是零值但并不说明核心不支持：
	// 只能等核心装好或下次探测成功，不能叫用户去换核心。
	if st.State == StateNotInstalled || st.Version == "" {
		return statsTarget{}, traffic.ErrNotRunning
	}
	if !st.Features.V2RayAPI {
		return statsTarget{}, traffic.ErrUnsupported
	}
	port, ok, err := statsPort(ctx, s.m.opts.DB)
	if err != nil {
		return statsTarget{}, err
	}
	if !ok {
		return statsTarget{}, traffic.ErrUnsupported
	}
	if st.State != StateRunning {
		return statsTarget{}, traffic.ErrNotRunning
	}
	return statsTarget{addr: statsAddr(port), pid: st.PID}, nil
}

// Snapshot 实现 traffic.Source。Epoch 取核心进程的 PID：核心每次重启（改配置、崩溃重启）都是新进程，计数从零开始。
func (s *StatsSource) Snapshot(ctx context.Context) (traffic.Snapshot, error) {
	t, err := s.target(ctx)
	if err != nil {
		return traffic.Snapshot{}, err
	}
	// 名称在查计数之前、确认了核心进程之后读：改名的事务先重启核心再提交，所以只要查完计数时还是同一个进程，
	// 读到的名称就是这个进程的配置里的。
	ids, err := userIDsByName(ctx, s.m.opts.DB)
	if err != nil {
		return traffic.Snapshot{}, err
	}
	counters, err := s.client.QueryStats(ctx, t.addr)
	if err != nil {
		return traffic.Snapshot{}, err
	}
	// 查询期间核心若被重启，读到的可能是新旧进程的混合，整个丢弃，下一轮再读。
	if after, err := s.target(ctx); err != nil || after.pid != t.pid {
		return traffic.Snapshot{}, traffic.ErrNotRunning
	}
	return traffic.Snapshot{Epoch: int64(t.pid), Samples: samplesFromCounters(counters, ids)}, nil
}

// userIDsByName 返回 sing-box 用户名（即用户的名称，唯一）→ 用户 id：统计与连接按用户名回报，要对回用户。
func userIDsByName(ctx context.Context, q store.Querier) (map[string]int64, error) {
	names, err := store.NewUsers(q).Names(ctx)
	if err != nil {
		return nil, err
	}
	ids := make(map[string]int64, len(names))
	for id, name := range names {
		ids[name] = id
	}
	return ids, nil
}

// samplesFromCounters 把 "user>>>alice>>>traffic>>>uplink" 这样的计数器按用户合并，ids 是用户名 → 用户 id。
// 不属于面板用户的计数器（名称对不上）被忽略。
func samplesFromCounters(counters map[string]int64, ids map[string]int64) []traffic.Sample {
	byUser := map[int64]*traffic.Sample{}
	for name, value := range counters {
		parts := strings.Split(name, ">>>")
		if len(parts) != 4 || parts[0] != "user" || parts[2] != "traffic" {
			continue
		}
		id, ok := ids[parts[1]]
		if !ok {
			continue
		}
		s := byUser[id]
		if s == nil {
			s = &traffic.Sample{UserID: id}
			byUser[id] = s
		}
		switch parts[3] {
		case "uplink":
			s.Up = value
		case "downlink":
			s.Down = value
		}
	}
	out := make([]traffic.Sample, 0, len(byUser))
	for _, s := range byUser {
		out = append(out, *s)
	}
	return out
}
