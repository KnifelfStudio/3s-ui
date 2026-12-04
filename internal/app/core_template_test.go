package app

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"testing"

	"github.com/knifelf/3s-ui/internal/config"
	"github.com/knifelf/3s-ui/internal/core"
)

func TestTemplateService(t *testing.T) {
	ctx := context.Background()
	db, err := openStore(ctx, config.Config{DataDir: filepath.Join(t.TempDir(), "data")}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	mgr := &fakeApplier{}
	svc := newTemplateService(db, mgr)

	const ntp = `{"ntp":{"enabled":true}}`
	steps := []struct {
		name        string
		set         string
		applyErr    error
		wantErr     bool
		wantInput   bool   // 错误应当是 *core.InputError（校验先于一切）
		wantApplies int    // 累计
		wantStored  string // 步骤之后 Template() 的值
		wantReturn  string // 成功时 SetTemplate 的返回值
	}{
		{name: "set a template", set: ntp, wantApplies: 1, wantStored: ntp, wantReturn: ntp},
		// 内容没变（只是前后多了空白）：不碰核心，不重启、不断开连接。
		{name: "same text with whitespace", set: "\n  " + ntp + "  \n", wantApplies: 1, wantStored: ntp, wantReturn: ntp},
		{name: "clear it", set: "", wantApplies: 2, wantStored: "", wantReturn: ""},
		{name: "blank when already empty", set: "   ", wantApplies: 2, wantStored: "", wantReturn: ""},
		{name: "not an object", set: `[1]`, wantErr: true, wantInput: true, wantApplies: 2, wantStored: ""},
		{name: "managed key", set: `{"inbounds":[]}`, wantErr: true, wantInput: true, wantApplies: 2, wantStored: ""},
		// 核心拒绝：整个回滚，库里仍是上一个值。
		{name: "core rejects", set: ntp, applyErr: &core.CheckError{Output: "bad ntp"}, wantErr: true, wantApplies: 3, wantStored: ""},
		// 没装核心：只落库，装好核心启动时按它生成配置。
		{name: "core not installed", set: ntp, applyErr: core.ErrNotInstalled, wantApplies: 4, wantStored: ntp, wantReturn: ntp},
	}
	for _, s := range steps {
		mgr.err = s.applyErr
		got, err := svc.SetTemplate(ctx, s.set)
		var in *core.InputError
		if (err != nil) != s.wantErr || errors.As(err, &in) != s.wantInput {
			t.Fatalf("%s: SetTemplate = %q, %v", s.name, got, err)
		}
		if !s.wantErr && got != s.wantReturn {
			t.Errorf("%s: SetTemplate returned %q, want %q", s.name, got, s.wantReturn)
		}
		stored, err := svc.Template(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if n := mgr.count(); n != s.wantApplies || stored != s.wantStored {
			t.Fatalf("%s: applies %d, stored %q; want %d, %q", s.name, n, stored, s.wantApplies, s.wantStored)
		}
	}
}
