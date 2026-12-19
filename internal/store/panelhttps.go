package store

import (
	"context"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/cert"
	"github.com/KnifelfStudio/cantabox/internal/panelhttps"
)

var _ panelhttps.Store = (*PanelHTTPS)(nil)

// PanelHTTPS 实现 panelhttps.Store：面板 HTTPS 的证书不单独存，按基础域名从证书表里找。
type PanelHTTPS struct {
	q Querier
}

func NewPanelHTTPS(q Querier) *PanelHTTPS { return &PanelHTTPS{q: q} }

// CertFor 返回覆盖 host 且已签发（有文件）、没过期的证书。有几张时精确域名的优先于泛域名，同类里取 id 小的。
// 过期的不选：上传的证书不会自动续签，选中它浏览器就会拒绝连接；没有可用的证书时明文照常可用。
func (s *PanelHTTPS) CertFor(ctx context.Context, host string) (panelhttps.Cert, bool, error) {
	all, err := NewCerts(s.q).List(ctx)
	if err != nil {
		return panelhttps.Cert{}, false, err
	}
	var best *cert.Cert
	now := time.Now()
	for i, c := range all {
		if c.Status != cert.StatusIssued || c.CertFile == "" || c.KeyFile == "" || !c.Covers(host) {
			continue
		}
		if !c.NotAfter.IsZero() && !c.NotAfter.After(now) {
			continue
		}
		if best == nil || (cert.IsWildcard(best.Domain) && !cert.IsWildcard(c.Domain)) {
			best = &all[i]
		}
	}
	if best == nil {
		return panelhttps.Cert{}, false, nil
	}
	return panelhttps.Cert{Domain: best.Domain, CertFile: best.CertFile, KeyFile: best.KeyFile}, true, nil
}
