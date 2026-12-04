package app

import (
	"context"
	"strings"

	"github.com/knifelf/3s-ui/internal/core"
	"github.com/knifelf/3s-ui/internal/store"
)

// templateService 保存设置页的「核心模板」。它同时碰设置与核心（在同一个事务里落库并 Apply），
// 与 logService、inboundTx 一样是 app 里的粘合处：core 不认识 HTTP，settings 包也不依赖 core.Manager。
type templateService struct {
	db   *store.DB
	core applier
}

func newTemplateService(db *store.DB, core applier) *templateService {
	return &templateService{db: db, core: core}
}

// Template 返回已保存的模板；没有模板时是空串。
func (s *templateService) Template(ctx context.Context) (string, error) {
	return core.BaseTemplate(ctx, s.db)
}

// SetTemplate 保存模板并返回保存后的文本（去掉首尾空白）。内容变了才落库并 Apply（重启核心、断开所有连接，
// sing-box check 不过或核心起不来就整个回滚，库里仍是上一个值），没变不碰核心。形状不对先于一切，不碰库。
func (s *templateService) SetTemplate(ctx context.Context, text string) (string, error) {
	text = strings.TrimSpace(text)
	if err := core.CheckTemplate(text); err != nil {
		return "", err
	}
	err := s.db.WithTx(ctx, func(tx store.Querier) error {
		cur, err := core.BaseTemplate(ctx, tx)
		if err != nil || cur == text {
			return err
		}
		if err := store.NewSettings(tx).Set(ctx, core.SettingBaseTemplate, text); err != nil {
			return err
		}
		return applyTo(s.core, tx)(ctx)
	})
	if err != nil {
		return "", err
	}
	return text, nil
}
