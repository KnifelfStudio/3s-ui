package app

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"strconv"

	"github.com/knifelf/3s-ui/internal/panelhttps"
	"github.com/knifelf/3s-ui/internal/store"
)

// panelHTTPSTx 把面板 HTTPS 的设置写入与监听的变化放进一个数据库事务（实现 panelhttps.TxRunner）。
type panelHTTPSTx struct{ db *store.DB }

func (t panelHTTPSTx) InTx(ctx context.Context, fn func(panelhttps.Store) error) error {
	return t.db.WithTx(ctx, func(q store.Querier) error { return fn(store.NewPanelHTTPS(q)) })
}

// newPanelHTTPS 组装面板自身的 HTTPS：监听在 listenHost 上（端口取自设置），PROXY protocol 与 HTTP 监听一致（listen 先剥 PROXY 头，TLS 在其上）。
// fixed 是面板自己占着的端口（HTTP、核心的两个本机接口）；证书验证端口在设置页可改，与入站端口一起每次现查。
func newPanelHTTPS(db *store.DB, listenHost string, proxyProtocol bool, log *slog.Logger, fixed ...int) (*panelhttps.Service, error) {
	svc, err := panelhttps.NewService(panelhttps.Config{
		Store: store.NewPanelHTTPS(db), Tx: panelHTTPSTx{db: db}, Log: log,
		Listen: func(port int) (net.Listener, error) {
			return listen(net.JoinHostPort(listenHost, strconv.Itoa(port)), proxyProtocol)
		},
		Taken: func(ctx context.Context) ([]int, error) {
			certPort, err := certHTTPPort(ctx, db)
			if err != nil {
				return nil, err
			}
			inbounds, err := store.NewInbounds(db).List(ctx)
			if err != nil {
				return nil, err
			}
			taken := append(fixed[:len(fixed):len(fixed)], certPort)
			for _, in := range inbounds {
				taken = append(taken, in.Port)
			}
			return taken, nil
		},
	})
	if err != nil {
		return nil, fmt.Errorf("panel HTTPS: %w", err)
	}
	return svc, nil
}
