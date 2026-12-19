package app

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"testing"

	"github.com/KnifelfStudio/cantabox/internal/config"
	"github.com/KnifelfStudio/cantabox/internal/core"
	"github.com/KnifelfStudio/cantabox/internal/logbuf"
	"github.com/KnifelfStudio/cantabox/internal/store"
)

func TestLogServiceLevels(t *testing.T) {
	ctx := context.Background()
	db, err := openStore(ctx, config.Config{DataDir: filepath.Join(t.TempDir(), "data")}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	level := new(slog.LevelVar)
	mgr := &fakeApplier{}
	svc := newLogService(db, mgr, level, logbuf.NewRing(1, 1), logbuf.NewRing(1, 1))
	levels := func() (logbuf.Level, logbuf.Level) {
		t.Helper()
		p, c, err := svc.Levels(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return p, c
	}
	if p, c := levels(); p != logbuf.LevelInfo || c != logbuf.LevelInfo {
		t.Fatalf("defaults = %v, %v; want info, info", p, c)
	}

	steps := []struct {
		name         string
		panel, core  logbuf.Level
		applyErr     error
		wantErr      bool
		wantApplies  int // 累计
		wantPanel    logbuf.Level
		wantCore     logbuf.Level
		wantLevelVar slog.Level
	}{
		// 只改面板级别：立即生效，不碰核心。
		{"panel to debug", logbuf.LevelDebug, logbuf.LevelInfo, nil, false, 0, logbuf.LevelDebug, logbuf.LevelInfo, slog.LevelDebug},
		// 改核心级别：同一事务里 Apply 一次。
		{"core to debug", logbuf.LevelDebug, logbuf.LevelDebug, nil, false, 1, logbuf.LevelDebug, logbuf.LevelDebug, slog.LevelDebug},
		{"core unchanged", logbuf.LevelWarn, logbuf.LevelDebug, nil, false, 1, logbuf.LevelWarn, logbuf.LevelDebug, slog.LevelWarn},
		// 核心拒绝：整个回滚，面板级别也不变。
		{"core rejects", logbuf.LevelError, logbuf.LevelTrace, &core.CheckError{Output: "no"}, true, 2, logbuf.LevelWarn, logbuf.LevelDebug, slog.LevelWarn},
		// 没装核心：只落库。
		{"core not installed", logbuf.LevelInfo, logbuf.LevelTrace, core.ErrNotInstalled, false, 3, logbuf.LevelInfo, logbuf.LevelTrace, slog.LevelInfo},
		// 校验先于一切。
		{"panel trace", logbuf.LevelTrace, logbuf.LevelTrace, nil, true, 3, logbuf.LevelInfo, logbuf.LevelTrace, slog.LevelInfo},
		{"core warn", logbuf.LevelInfo, logbuf.LevelWarn, nil, true, 3, logbuf.LevelInfo, logbuf.LevelTrace, slog.LevelInfo},
	}
	for _, s := range steps {
		mgr.err = s.applyErr
		err := svc.SetLevels(ctx, s.panel, s.core)
		if (err != nil) != s.wantErr {
			t.Fatalf("%s: SetLevels = %v", s.name, err)
		}
		p, c := levels()
		if got := mgr.count(); got != s.wantApplies || p != s.wantPanel || c != s.wantCore || level.Level() != s.wantLevelVar {
			t.Fatalf("%s: applies %d, stored %v/%v, LevelVar %v; want %d, %v/%v, %v", s.name, got, p, c, level.Level(), s.wantApplies, s.wantPanel, s.wantCore, s.wantLevelVar)
		}
	}

	// 启动时从库里装进 LevelVar；库被手工改坏时退回 info。
	fresh := new(slog.LevelVar)
	if err := loadPanelLogLevel(ctx, db, fresh); err != nil || fresh.Level() != slog.LevelInfo {
		t.Errorf("load = %v, %v", fresh.Level(), err)
	}
	if err := store.NewSettings(db).Set(ctx, settingPanelLogLevel, "debug"); err != nil {
		t.Fatal(err)
	}
	if err := loadPanelLogLevel(ctx, db, fresh); err != nil || fresh.Level() != slog.LevelDebug {
		t.Errorf("load debug = %v, %v", fresh.Level(), err)
	}
	for _, bad := range []string{"trace", "loud"} {
		if err := store.NewSettings(db).Set(ctx, settingPanelLogLevel, bad); err != nil {
			t.Fatal(err)
		}
		if p, _ := levels(); p != logbuf.LevelInfo {
			t.Errorf("stored %q reads as %v, want info", bad, p)
		}
	}
	if svc.Ring("panel") == nil || svc.Ring("core") == nil || svc.Ring("x") != nil {
		t.Error("Ring does not map the sources")
	}
	var ie *core.InputError
	if err := svc.SetLevels(ctx, logbuf.LevelInfo, logbuf.LevelError); !errors.As(err, &ie) {
		t.Errorf("core error level = %v, want core.InputError", err)
	}
}
