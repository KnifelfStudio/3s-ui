package store

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/knifelf/3s-ui/internal/panelhttps"
)

var _ panelhttps.Store = (*PanelHTTPS)(nil)

// PanelHTTPS 实现 panelhttps.Store：选用的证书 id 与端口存在 settings 表（panelhttps.SettingCert、SettingPort），
// 证书经 Inbounds.Cert 查（"已签发"的含义只在那一处）。
type PanelHTTPS struct {
	q Querier
}

func NewPanelHTTPS(q Querier) *PanelHTTPS { return &PanelHTTPS{q: q} }

// CertID 返回选用的证书 id，没选过为 0。值写坏了报错，而不是悄悄当作关闭。
func (s *PanelHTTPS) CertID(ctx context.Context) (int64, error) {
	v, err := NewSettings(s.q).Get(ctx, panelhttps.SettingCert)
	if errors.Is(err, ErrNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	id, err := strconv.ParseInt(v, 10, 64)
	if err != nil || id < 0 {
		return 0, fmt.Errorf("setting %q = %q: want a certificate id", panelhttps.SettingCert, v)
	}
	return id, nil
}

func (s *PanelHTTPS) SetCertID(ctx context.Context, id int64) error {
	return NewSettings(s.q).Set(ctx, panelhttps.SettingCert, strconv.FormatInt(id, 10))
}

// Port 返回 HTTPS 端口，没设置过为 panelhttps.DefaultPort。值写坏了报错。
func (s *PanelHTTPS) Port(ctx context.Context) (int, error) {
	v, err := NewSettings(s.q).Get(ctx, panelhttps.SettingPort)
	if errors.Is(err, ErrNotFound) {
		return panelhttps.DefaultPort, nil
	}
	if err != nil {
		return 0, err
	}
	p, err := strconv.Atoi(v)
	if err != nil || p < 1 || p > 65535 {
		return 0, fmt.Errorf("setting %q = %q: want a port", panelhttps.SettingPort, v)
	}
	return p, nil
}

func (s *PanelHTTPS) SetPort(ctx context.Context, port int) error {
	return NewSettings(s.q).Set(ctx, panelhttps.SettingPort, strconv.Itoa(port))
}

func (s *PanelHTTPS) Cert(ctx context.Context, id int64) (panelhttps.Cert, bool, error) {
	c, ok, err := NewInbounds(s.q).Cert(ctx, id)
	return panelhttps.Cert{Domain: c.Domain, Issued: c.Issued, CertFile: c.CertFile, KeyFile: c.KeyFile}, ok, err
}
