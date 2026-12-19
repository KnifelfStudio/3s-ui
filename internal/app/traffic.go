package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net"
	"strconv"

	"github.com/KnifelfStudio/cantabox/internal/core"
	"github.com/KnifelfStudio/cantabox/internal/store"
	"github.com/KnifelfStudio/cantabox/internal/traffic"
)

// 自动选的端口（统计端口、Clash API 端口）与入站的自动分配取同一段：高于常用服务，低于 Linux 的临时端口段（32768 起），
// 不会被本机出站连接随机占走。
const (
	randomPortLow   = 10000
	randomPortHigh  = 32767
	randomPortTries = 50
)

// ensureStatsPort 确定核心 V2Ray API 监听的本机端口并存进 settings，之后一直沿用：
// 端口变了生成的配置就变了，核心要白白重启一次。reserved 是不能用的端口（面板自己的几个端口）。
// 面板启动时核心还没起来，已存的端口此刻应当是空闲的；被别的程序占了（或和 reserved、已有入站撞上）就重新选。
//
// ponytail: 只在启动时检查。运行期间端口被别的程序占走，核心起不来，每次 Apply 都会 core_start_failed（错误里有端口），
// 重启面板即可重新选一个。想不重启就恢复，要让 Manager 在这类启动失败时回调这里换端口，目前不值得。
func ensureStatsPort(ctx context.Context, db *store.DB, reserved ...int) (int, error) {
	p, err := ensurePort(ctx, db, core.SettingStatsPort, freeOn("127.0.0.1"), reserved...)
	if err != nil {
		return 0, fmt.Errorf("stats port: %w", err)
	}
	return p, nil
}

// ensurePort 返回 settings 里 key 存的端口；没存过、或它已不可用（free 说被占了、与 reserved 或已有入站撞上）时，
// 随机选一个可用的并存下。
func ensurePort(ctx context.Context, db *store.DB, key string, free func(int) bool, reserved ...int) (int, error) {
	taken := map[int]bool{}
	for _, p := range reserved {
		taken[p] = true
	}
	inbounds, err := store.NewInbounds(db).List(ctx)
	if err != nil {
		return 0, err
	}
	for _, in := range inbounds {
		taken[in.Port] = true
	}
	usable := func(p int) bool { return p > 0 && !taken[p] && free(p) }

	settings := store.NewSettings(db)
	if p, err := storedPort(ctx, settings, key); err != nil {
		return 0, err
	} else if usable(p) {
		return p, nil
	}
	for range randomPortTries {
		p := randomPortLow + rand.IntN(randomPortHigh-randomPortLow+1)
		if !usable(p) {
			continue
		}
		if err := settings.Set(ctx, key, strconv.Itoa(p)); err != nil {
			return 0, err
		}
		return p, nil
	}
	return 0, errors.New("no free port found")
}

// storedPort 是 settings 里 key 存的端口；没有或不是数字时为 0（随后会重新选一个并覆盖）。
func storedPort(ctx context.Context, settings *store.Settings, key string) (int, error) {
	v, err := settings.Get(ctx, key)
	if errors.Is(err, store.ErrNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	p, _ := strconv.Atoi(v)
	return p, nil
}

// freeOn 报告 host 上的端口此刻能不能监听。
func freeOn(host string) func(int) bool {
	return func(port int) bool {
		ln, err := net.Listen("tcp", net.JoinHostPort(host, strconv.Itoa(port)))
		if err != nil {
			return false
		}
		_ = ln.Close()
		return true
	}
}

// newTraffic 组装流量采集：数据来自核心的 V2Ray API，累计进数据库；API 用同一份数据源与存储。
func newTraffic(db *store.DB, mgr *core.Manager, log *slog.Logger) (*traffic.Collector, *traffic.Service, error) {
	src, st := core.NewStatsSource(mgr), store.NewTraffic(db)
	collector, err := traffic.NewCollector(traffic.CollectorConfig{Source: src, Store: st, Log: log})
	if err != nil {
		return nil, nil, fmt.Errorf("traffic collector: %w", err)
	}
	return collector, traffic.NewService(src, st), nil
}
