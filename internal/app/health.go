package app

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/KnifelfStudio/cantabox/internal/core"
	"github.com/KnifelfStudio/cantabox/internal/health"
	"github.com/KnifelfStudio/cantabox/internal/store"
)

// newHealth 组装入站端口的健康检查（6.3）：要检查的入站来自库，核心状态来自 Manager，告警经 onChange 交给通知。
func newHealth(db *store.DB, mgr *core.Manager, onChange func(health.Change), log *slog.Logger) (*health.Service, error) {
	svc, err := health.New(health.Config{
		Targets:  healthTargets(db),
		Core:     healthCore(mgr),
		Net:      health.HostNet{},
		OnChange: onChange,
		Log:      log,
	})
	if err != nil {
		return nil, fmt.Errorf("health check: %w", err)
	}
	return svc, nil
}

// healthTargets 列出此刻应当在监听的入站：启用的；Naive、Snell 还要至少有一个生效的用户，否则 sing-box 不会初始化它
// （见 core.buildInbounds，入站页同样标着"没有用户时不生效"），那不是故障。
// 证书不可用而被核心略去的入站照常列出：它确实没在监听，检查结果里的说明会指向日志。
func healthTargets(db *store.DB) func(context.Context) ([]health.Target, error) {
	return func(ctx context.Context) ([]health.Target, error) {
		all, err := store.NewInbounds(db).List(ctx)
		if err != nil {
			return nil, err
		}
		var withUsers map[int64]bool
		out := make([]health.Target, 0, len(all))
		for _, in := range all {
			if !in.Enabled {
				continue
			}
			if core.NeedsUsers(in.Protocol) {
				if withUsers == nil {
					bindings, err := store.NewUsers(db).ActiveBindings(ctx)
					if err != nil {
						return nil, err
					}
					withUsers = make(map[int64]bool, len(bindings))
					for _, b := range bindings {
						withUsers[b.InboundID] = true
					}
				}
				if !withUsers[in.ID] {
					continue
				}
			}
			out = append(out, health.Target{ID: in.ID, Name: in.Name, Protocol: string(in.Protocol), Port: in.Port, Network: in.Network(), Host: in.Listener.Address})
		}
		return out, nil
	}
}

// healthCore 把核心状态换成健康检查关心的那几项（health 不依赖 core）。
func healthCore(mgr *core.Manager) func(context.Context) health.CoreInfo {
	return func(ctx context.Context) health.CoreInfo {
		st := mgr.Status(ctx)
		info := health.CoreInfo{PID: st.PID, Uptime: st.Uptime}
		switch st.State {
		case core.StateNotInstalled:
			info.State = health.CoreNotInstalled
		case core.StateStarting:
			info.State = health.CoreStarting
		case core.StateRunning:
			info.State = health.CoreRunning
		default:
			info.State = health.CoreStopped
		}
		return info
	}
}
