package app

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/KnifelfStudio/cantabox/internal/core"
	"github.com/KnifelfStudio/cantabox/internal/faillog"
	"github.com/KnifelfStudio/cantabox/internal/route"
	"github.com/KnifelfStudio/cantabox/internal/store"
	"github.com/KnifelfStudio/cantabox/internal/warp"
)

// outboundTx 与 inboundTx 同理：出站的增删改在同一个事务里改库并应用配置，sing-box 拒绝则整体回滚。
type outboundTx struct {
	db   *store.DB
	core *core.Manager
}

func (t outboundTx) InTx(ctx context.Context, fn func(route.Store, func(context.Context) error) error) error {
	return t.db.WithTx(ctx, func(q store.Querier) error {
		return fn(store.NewOutbounds(q), applyTo(t.core, q))
	})
}

// newRouteServices 返回出站、路由规则与 DNS 三个 service：它们共用同一个事务（规则与 DNS 服务器引用出站，引用检查要看各方）。
// secrets 加密 WireGuard 私钥；warpAPI 非空时一键注册 Warp 请求它（本机联调的假服务，config 只放行回环地址），否则请求官方接口。
func newRouteServices(db *store.DB, mgr *core.Manager, secrets route.Sealer, warpAPI string, log *slog.Logger) (*route.Service, *route.RuleService, *route.DNSService, error) {
	if warpAPI == "" {
		warpAPI = warp.API
	} else {
		log.Warn("WARP registration goes to a test endpoint, not to Cloudflare", "url", warpAPI)
	}
	cfg := route.Config{Store: store.NewOutbounds(db), Tx: outboundTx{db: db, core: mgr}, Secrets: secrets, Warp: warp.New(warpAPI)}
	outbounds, err := route.NewService(cfg)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("outbound service: %w", err)
	}
	rules, err := route.NewRuleService(cfg)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("route rule service: %w", err)
	}
	dns, err := route.NewDNSService(cfg, rules)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("DNS service: %w", err)
	}
	return outbounds, rules, dns, nil
}

// applyAfterRuleSets 是 rules.Updater 的 RouteSetsAdded：新下载到的规则集让此前被 Builder 略去的路由规则可以进配置，
// 在一个写事务里 Apply 一次（锁的顺序同入站：写锁 → Manager 的串行锁）。配置没变时 Apply 什么也不做。
// 失败只记日志（同一原因一次）：下一次任何来源的 Apply 或面板重启都会按库与缓存重新生成配置，届时规则自然上线。
func applyAfterRuleSets(db *store.DB, mgr applier, log *slog.Logger) func(context.Context) {
	fail := faillog.New(log, "apply sing-box config after rule sets were downloaded", "applied sing-box config after rule sets were downloaded")
	return func(ctx context.Context) {
		err := db.WithTx(ctx, func(q store.Querier) error { return applyTo(mgr, q)(ctx) })
		if ctx.Err() == nil {
			fail.Report(err)
		}
	}
}
