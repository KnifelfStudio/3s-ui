package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/KnifelfStudio/cantabox/internal/core"
	"github.com/KnifelfStudio/cantabox/internal/logbuf"
	"github.com/KnifelfStudio/cantabox/internal/store"
)

// 日志页的两个缓冲区（面板、核心）各保存最近 logLines 行（单行至多 logbuf.MaxLineBytes，所以合计至多约 16 MiB），
// 各自同时至多 logStreams 个实时流：单管理员用不了这么多，上限只是不让忘关的标签页或脚本无限占用。
const (
	logLines   = 2000
	logStreams = 10
)

// settingPanelLogLevel 是 settings 里面板日志最低级别的键（缺省 info）。核心的在 core.SettingLogLevel。
const settingPanelLogLevel = "log.panel_level"

// 日志来源的名字，API 的 source 参数。
const (
	logSourcePanel = "panel"
	logSourceCore  = "core"
)

// panelLogLevel 读设置里的面板日志级别；库被手工改坏时退回 info，不让面板因此起不来。
func panelLogLevel(ctx context.Context, q store.Querier) (logbuf.Level, error) {
	v, err := store.NewSettings(q).Get(ctx, settingPanelLogLevel)
	if errors.Is(err, store.ErrNotFound) {
		return logbuf.LevelInfo, nil
	}
	if err != nil {
		return 0, err
	}
	l, err := logbuf.ParseLevel(v)
	if err != nil {
		return logbuf.LevelInfo, nil
	}
	if _, err := l.Slog(); err != nil {
		return logbuf.LevelInfo, nil
	}
	return l, nil
}

// loadPanelLogLevel 在启动时把设置里的级别装进 level（在此之前是缺省的 info）。
func loadPanelLogLevel(ctx context.Context, db *store.DB, level *slog.LevelVar) error {
	l, err := panelLogLevel(ctx, db)
	if err != nil {
		return fmt.Errorf("panel log level: %w", err)
	}
	sl, _ := l.Slog() // panelLogLevel 只返回 Slog 认得的级别
	level.Set(sl)
	return nil
}

// logService 是日志页的后端：两个缓冲区，以及两个"产生什么级别"的设置。它同时碰设置、核心与面板的 LevelVar，
// 与 inboundTx 一样是 app 里的粘合处（logbuf 不认识 store 与 core）。
type logService struct {
	db    *store.DB
	core  applier
	level *slog.LevelVar
	rings map[string]*logbuf.Ring
}

func newLogService(db *store.DB, mgr applier, level *slog.LevelVar, panel, coreLogs *logbuf.Ring) *logService {
	return &logService{db: db, core: mgr, level: level, rings: map[string]*logbuf.Ring{logSourcePanel: panel, logSourceCore: coreLogs}}
}

func (s *logService) Ring(source string) *logbuf.Ring { return s.rings[source] }

func (s *logService) Levels(ctx context.Context) (panel, coreLevel logbuf.Level, err error) {
	if panel, err = panelLogLevel(ctx, s.db); err != nil {
		return 0, 0, err
	}
	if coreLevel, err = core.LogLevel(ctx, s.db); err != nil {
		return 0, 0, err
	}
	return panel, coreLevel, nil
}

// SetLevels 保存两个级别。面板的级别立即生效（LevelVar）；核心的级别写进 sing-box 配置的 log.level，
// 变了才在同一个事务里 Apply（重启核心、断开所有连接，失败整个回滚），没变不碰核心。
func (s *logService) SetLevels(ctx context.Context, panel, coreLevel logbuf.Level) error {
	sl, err := panel.Slog()
	if err != nil {
		return err
	}
	if err := core.CheckLogLevel(coreLevel); err != nil {
		return err
	}
	err = s.db.WithTx(ctx, func(tx store.Querier) error {
		settings := store.NewSettings(tx)
		if err := settings.Set(ctx, settingPanelLogLevel, panel.String()); err != nil {
			return err
		}
		cur, err := core.LogLevel(ctx, tx)
		if err != nil || cur == coreLevel {
			return err
		}
		if err := settings.Set(ctx, core.SettingLogLevel, coreLevel.String()); err != nil {
			return err
		}
		return applyTo(s.core, tx)(ctx)
	})
	if err != nil {
		return err
	}
	s.level.Set(sl)
	return nil
}
