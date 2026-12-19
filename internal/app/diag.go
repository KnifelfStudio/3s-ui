package app

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/KnifelfStudio/cantabox/internal/cert"
	"github.com/KnifelfStudio/cantabox/internal/core"
	"github.com/KnifelfStudio/cantabox/internal/diag"
	"github.com/KnifelfStudio/cantabox/internal/health"
	"github.com/KnifelfStudio/cantabox/internal/httpapi"
	"github.com/KnifelfStudio/cantabox/internal/inbound"
	"github.com/KnifelfStudio/cantabox/internal/panelhttps"
	"github.com/KnifelfStudio/cantabox/internal/settings"
	"github.com/KnifelfStudio/cantabox/internal/share"
	"github.com/KnifelfStudio/cantabox/internal/store"
	"github.com/KnifelfStudio/cantabox/internal/subscription"
	"github.com/KnifelfStudio/cantabox/internal/user"
)

// probeURL 是连通测试经节点访问的地址。
const probeURL = "https://www.gstatic.com/generate_204"

// newDiag 组装体检：数据来自库与各服务的现状，连通测试用订阅的出站和当前的核心。
func newDiag(db *store.DB, mgr *core.Manager, hs *health.Service, https *panelhttps.Service, st *settings.Service, certs *cert.Service) (*diag.Service, error) {
	svc, err := diag.New(diag.Config{
		Source: diagSource{db: db, core: mgr, health: hs, https: https, settings: st, certs: certs},
		Net:    diag.HostNet{},
		Prober: diagProber{db: db, core: mgr, url: probeURL},
	})
	if err != nil {
		return nil, fmt.Errorf("diagnostics: %w", err)
	}
	return svc, nil
}

// untilStopped 让进行中的体检随面板一起结束：体检最长 45 秒，而 Shutdown 只等几秒，等超时了重启会变成报错退出。
type untilStopped struct {
	stop context.Context // 面板要停下时取消
	diag httpapi.DiagService
}

func (u untilStopped) Run(ctx context.Context, requestHost string) (diag.Report, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(u.stop, cancel)()
	return u.diag.Run(ctx, requestHost)
}

// diagSource 实现 diag.Source。
type diagSource struct {
	db       *store.DB
	core     *core.Manager
	health   *health.Service
	https    *panelhttps.Service
	settings *settings.Service
	certs    *cert.Service
}

func (s diagSource) Load(ctx context.Context, requestHost string) (diag.Input, error) {
	var out diag.Input
	v, err := s.settings.Get(ctx)
	if err != nil {
		return out, err
	}
	https, err := s.https.Status(ctx)
	if err != nil {
		return out, err
	}
	out.Panel = diag.Panel{Domain: v.Domain, Port: s.settings.Runtime().ActivePort, HTTPS: string(https.State), HTTPSError: https.Error}
	if out.Certs, err = s.certs.List(ctx); err != nil {
		return out, err
	}
	all, err := store.NewInbounds(s.db).List(ctx)
	if err != nil {
		return out, err
	}
	// 健康检查要看的就是核心此刻应当监听的入站，启用却不在其中的是闲置的。
	targets, err := healthTargets(s.db)(ctx)
	if err != nil {
		return out, err
	}
	served := map[int64]bool{}
	for _, t := range targets {
		served[t.ID] = true
	}
	listening := map[int64]health.State{}
	for _, r := range s.health.Report().Results {
		listening[r.ID] = r.State
	}
	// 核心在不在运行问它本人：健康检查的缓存最多落后半分钟，刚启停时会说反。
	state := healthCore(s.core)(ctx).State
	coreDown := state == health.CoreStopped || state == health.CoreNotInstalled
	for _, in := range all {
		if !in.Enabled {
			continue
		}
		host := in.NodeAddress
		if host == "" {
			// 取不到节点地址时 NodeHost 返回空串加 ErrNodeAddressRequired：这本身就是一条体检结果。
			host, err = s.settings.NodeHost(ctx, requestHost)
			if err != nil && !errors.Is(err, settings.ErrNodeAddressRequired) {
				return out, err
			}
		}
		listen := string(listening[in.ID])
		if coreDown {
			listen = diag.ListenCoreDown
		}
		out.Inbounds = append(out.Inbounds, diag.Target{
			In: in, Host: host, SNI: share.Node{Inbound: in, Host: host}.ServerName(),
			Listen: listen, Idle: !served[in.ID],
		})
	}
	return out, nil
}

// diagProber 实现 diag.Prober：拿入站上任一生效用户的身份，像客户端那样连一次。
type diagProber struct {
	db   *store.DB
	core *core.Manager
	url  string
}

func (p diagProber) Probe(ctx context.Context, in inbound.Inbound, host string) error {
	if in.Protocol == inbound.Naive { // 面板的核心不带 with_naive_outbound
		return diag.ErrUnsupported
	}
	bindings, err := store.NewUsers(p.db).ActiveBindings(ctx)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(bindings, func(b user.Binding) bool { return b.InboundID == in.ID })
	if i < 0 {
		return diag.ErrNoUser
	}
	node := share.Nodes(bindings[i].UserID, []inbound.Inbound{in}, bindings[i:i+1])[0]
	node.Host = host
	config, err := subscription.ProbeConfig(node)
	if err != nil {
		return err
	}
	err = p.core.Fetch(ctx, config, subscription.ProbeTag, p.url)
	if errors.Is(err, core.ErrNotInstalled) {
		return diag.ErrNoCore
	}
	return err
}
