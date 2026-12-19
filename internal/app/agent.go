package app

import (
	"context"
	"fmt"
	"log/slog"
	"net/netip"
	"slices"

	"github.com/KnifelfStudio/cantabox/docs"
	"github.com/KnifelfStudio/cantabox/internal/agent"
	"github.com/KnifelfStudio/cantabox/internal/cert"
	"github.com/KnifelfStudio/cantabox/internal/core"
	"github.com/KnifelfStudio/cantabox/internal/diag"
	"github.com/KnifelfStudio/cantabox/internal/httpapi"
	"github.com/KnifelfStudio/cantabox/internal/inbound"
	"github.com/KnifelfStudio/cantabox/internal/logbuf"
	"github.com/KnifelfStudio/cantabox/internal/route"
	"github.com/KnifelfStudio/cantabox/internal/secret"
	"github.com/KnifelfStudio/cantabox/internal/settings"
	"github.com/KnifelfStudio/cantabox/internal/store"
	"github.com/KnifelfStudio/cantabox/internal/sysinfo"
	"github.com/KnifelfStudio/cantabox/web"
)

// newAgent 组装诊断助手：设置存在 settings 表，系统提示词带使用指南与体检原因码的文案。
func newAgent(db *store.DB, box *secret.Box, panel agentPanel, log *slog.Logger) (*agent.Service, error) {
	svc, err := agent.New(agent.Config{Store: store.NewSettings(db), Secrets: box, Panel: panel, Log: log, Guide: docs.Guide, DiagCopy: web.DiagCopy})
	if err != nil {
		return nil, fmt.Errorf("agent: %w", err)
	}
	return svc, nil
}

// agentUntilStopped 让进行中的对话随面板一起结束（理由同 untilStopped：对话最长几分钟）。
type agentUntilStopped struct {
	httpapi.AgentService
	stop context.Context // 面板要停下时取消
}

func (a agentUntilStopped) Chat(ctx context.Context, requestHost string, history []agent.Message, emit func(agent.Event) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(a.stop, cancel)()
	return a.AgentService.Chat(ctx, requestHost, history, emit)
}

// agentPanel 实现 agent.Panel：只有读取。哪些字段能给模型由 agent 决定。
type agentPanel struct {
	db                  *store.DB
	core                *core.Manager
	diag                *diag.Service
	outbounds           *route.Service
	routeRules          *route.RuleService
	dns                 *route.DNSService
	certs               *cert.Service
	settings            *settings.Service
	system              *sysinfo.Sampler
	panelLogs, coreLogs *logbuf.Ring
	localAddrs          func(context.Context) ([]netip.Addr, bool)
}

func (p agentPanel) Diagnose(ctx context.Context, requestHost string) (diag.Report, error) {
	return p.diag.Run(ctx, requestHost)
}

func (p agentPanel) Status(ctx context.Context) (agent.ServerStatus, error) {
	st := p.core.Status(ctx)
	out := agent.ServerStatus{Core: agent.CoreStatus{
		State: string(st.State), Version: st.Version, LastError: st.LastError, Uptime: st.Uptime, Restarts: st.Restarts,
	}}
	// 还没采到样或全部读不出时就不给资源数字。
	if snap, err := p.system.Snapshot(); err == nil {
		out.System = &snap
	}
	var err error
	out.Certs, err = p.certs.List(ctx)
	return out, err
}

func (p agentPanel) Inbounds(ctx context.Context) ([]inbound.Inbound, error) {
	return store.NewInbounds(p.db).List(ctx)
}

func (p agentPanel) Routing(ctx context.Context) (agent.Routing, error) {
	var out agent.Routing
	var err error
	if out.Outbounds, err = p.outbounds.List(ctx); err != nil {
		return out, err
	}
	if out.Rules, err = p.routeRules.List(ctx); err != nil {
		return out, err
	}
	final, err := p.routeRules.Settings(ctx)
	if err != nil {
		return out, err
	}
	out.Final = final.Final
	if out.DNSServers, err = p.dns.Servers(ctx); err != nil {
		return out, err
	}
	if out.DNSRules, err = p.dns.Rules(ctx); err != nil {
		return out, err
	}
	dns, err := p.dns.Settings(ctx)
	if err != nil {
		return out, err
	}
	out.DNS = dns.DNSSettings
	return out, nil
}

func (p agentPanel) Logs(source string, n int, min logbuf.Level) []logbuf.Entry {
	ring := map[string]*logbuf.Ring{logSourcePanel: p.panelLogs, logSourceCore: p.coreLogs}[source]
	if ring == nil {
		return nil
	}
	entries, _ := ring.Tail(n, min)
	return entries
}

// Private 是打码要认得的东西：全部用户名（要换掉），管理员自己的域名与本机地址（不换）。
func (p agentPanel) Private(ctx context.Context) (agent.Private, error) {
	var out agent.Private
	var err error
	if out.Users, err = store.NewUsers(p.db).Names(ctx); err != nil {
		return out, err
	}
	v, err := p.settings.Get(ctx)
	if err != nil {
		return out, err
	}
	out.Hosts = []string{v.Domain, v.NodeAddress}
	ins, err := p.Inbounds(ctx)
	if err != nil {
		return out, err
	}
	for _, in := range ins {
		out.Hosts = append(out.Hosts, in.NodeAddress)
	}
	certs, err := p.certs.List(ctx)
	if err != nil {
		return out, err
	}
	for _, c := range certs {
		out.Hosts = append(append(out.Hosts, c.Domain), c.Names...)
	}
	out.Hosts = slices.DeleteFunc(out.Hosts, func(h string) bool { return h == "" })
	out.Local, _ = p.localAddrs(ctx)
	return out, nil
}
