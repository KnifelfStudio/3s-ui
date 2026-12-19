package app

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/KnifelfStudio/cantabox/internal/panelhttps"
	"github.com/KnifelfStudio/cantabox/internal/settings"
	"github.com/KnifelfStudio/cantabox/internal/store"
)

// newPanelHTTPS 组装面板自身的 HTTPS：证书按设置里的面板基础域名从证书表里现找，每次握手与重定向都现读，
// 所以改域名、证书签发与续签都不用重启。
func newPanelHTTPS(db *store.DB, log *slog.Logger) (*panelhttps.Service, error) {
	kv := store.NewSettings(db)
	svc, err := panelhttps.NewService(panelhttps.Config{
		Store: store.NewPanelHTTPS(db), Log: log,
		Domain: func(ctx context.Context) (string, error) {
			v, err := settings.Load(ctx, kv)
			return v.Domain, err
		},
	})
	if err != nil {
		return nil, fmt.Errorf("panel HTTPS: %w", err)
	}
	return svc, nil
}

// panelHTTPSOn 说的是面板此刻在用证书对外提供 HTTPS（找到了证书但文件读不出的 error 状态不算）。
func panelHTTPSOn(svc *panelhttps.Service) func(context.Context) (bool, error) {
	return func(ctx context.Context) (bool, error) {
		st, err := svc.Status(ctx)
		return st.State == panelhttps.StateOn, err
	}
}

// panelDomain 取设置里的面板基础域名。
func panelDomain(svc *settings.Service) func(context.Context) (string, error) {
	return func(ctx context.Context) (string, error) {
		v, err := svc.Get(ctx)
		return v.Domain, err
	}
}
