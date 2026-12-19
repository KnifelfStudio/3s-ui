package core

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/KnifelfStudio/cantabox/internal/logbuf"
	"github.com/KnifelfStudio/cantabox/internal/store"
)

// newBuilderDB 返回一个全新的、建好表的临时数据库，供 Builder 读取。
func newBuilderDB(t *testing.T) *store.DB {
	t.Helper()
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "panel.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Init(ctx); err != nil {
		t.Fatal(err)
	}
	return db
}

// realSingBox 返回仓库里的真实 sing-box（.tools/ 被 gitignore，没有就跳过，保证没装它的环境里测试照样是绿的）。
func realSingBox(t *testing.T) string {
	t.Helper()
	path, err := filepath.Abs("../../.tools/sing-box/sing-box")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Skipf("real sing-box not found at %s; skipping the test that runs it", path)
	}
	return path
}

func TestBuilderOutput(t *testing.T) {
	db := newBuilderDB(t)
	out, err := Builder{}.Build(context.Background(), db, Features{})
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatalf("output is not JSON: %v\n%s", err, out)
	}

	tests := []struct {
		name string
		got  func() any
		want any
	}{
		// 缺省是 info：Supervisor 靠 info 级的启动行判断就绪。
		{"log level", func() any { return doc["log"].(map[string]any)["level"] }, "info"},
		{"log timestamps", func() any { return doc["log"].(map[string]any)["timestamp"] }, true},
		{"one outbound", func() any { return len(doc["outbounds"].([]any)) }, 1},
		{"outbound type", func() any { return doc["outbounds"].([]any)[0].(map[string]any)["type"] }, "direct"},
		{"outbound tag", func() any { return doc["outbounds"].([]any)[0].(map[string]any)["tag"] }, "direct"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.got(); got != tt.want {
				t.Errorf("= %v (%T), want %v", got, got, tt.want)
			}
		})
	}
	// 空入站必须是 []，不能是 null——sing-box 对两者的处理并不总是一样。
	if !strings.Contains(string(out), `"inbounds": []`) {
		t.Errorf("inbounds not serialized as an empty array:\n%s", out)
	}
	again, _ := Builder{}.Build(context.Background(), db, Features{})
	if string(again) != string(out) {
		t.Error("Build is not deterministic: identical input must give identical bytes, or Apply restarts needlessly")
	}
}

func TestBuilderLogLevel(t *testing.T) {
	tests := []struct {
		name   string
		stored string // 空即不设置
		want   string
	}{
		{"default", "", "info"},
		{"trace", "trace", "trace"},
		{"debug", "debug", "debug"},
		{"info", "info", "info"},
		// 库被手工改坏时退回 info，而不是让配置失败：warn 及以上会让就绪行消失，核心每次都"起不来"。
		{"warn is not allowed", "warn", "info"},
		{"error is not allowed", "error", "info"},
		{"garbage", "loud", "info"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db := newBuilderDB(t)
			if tt.stored != "" {
				if err := store.NewSettings(db).Set(context.Background(), SettingLogLevel, tt.stored); err != nil {
					t.Fatal(err)
				}
			}
			out, err := Builder{}.Build(context.Background(), db, Features{})
			if err != nil {
				t.Fatal(err)
			}
			var doc struct {
				Log logSection `json:"log"`
			}
			if err := json.Unmarshal(out, &doc); err != nil {
				t.Fatal(err)
			}
			if doc.Log.Level != tt.want || !doc.Log.Timestamp {
				t.Errorf("log = %+v, want level %q with timestamps", doc.Log, tt.want)
			}
		})
	}
	for _, l := range []logbuf.Level{logbuf.LevelWarn, logbuf.LevelError} {
		var in *InputError
		if err := CheckLogLevel(l); !errors.As(err, &in) {
			t.Errorf("CheckLogLevel(%v) = %v, want an InputError", l, err)
		}
	}
	for _, l := range LogLevels {
		if err := CheckLogLevel(l); err != nil {
			t.Errorf("CheckLogLevel(%v) = %v", l, err)
		}
	}
}

// 最小配置必须被真实的 sing-box 接受。
func TestBuilderOutputPassesRealSingBoxCheck(t *testing.T) {
	bin := realSingBox(t)
	versionOut, err := exec.Command(bin, "version").Output()
	if err != nil {
		t.Fatal(err)
	}
	// 带统计一节的配置只有支持它的核心才接受（官方发行版会拒绝启动），所以按核心实际的能力来生成；
	// 有端口时同时写 Clash API（6.2），两样并存也要被接受。
	features := parseFeatures(string(versionOut))
	for _, tc := range []struct {
		name string
		f    Features
		port string
	}{{"no stats", Features{}, ""}, {"with stats and clash api", features, "38999"}} {
		for _, level := range LogLevels {
			t.Run(tc.name+"/"+level.String(), func(t *testing.T) {
				db := newBuilderDB(t)
				if err := store.NewSettings(db).Set(context.Background(), SettingLogLevel, level.String()); err != nil {
					t.Fatal(err)
				}
				if tc.port != "" {
					for k, v := range map[string]string{SettingStatsPort: tc.port, SettingClashAPIPort: "38998", SettingClashAPISecret: "s3cret"} {
						if err := store.NewSettings(db).Set(context.Background(), k, v); err != nil {
							t.Fatal(err)
						}
					}
				}
				realCheck(t, bin, db, tc.f)
			})
		}
	}
}

// realCheck 用真实核心 check 从 db 生成的配置。
func realCheck(t *testing.T, bin string, db *store.DB, f Features) {
	t.Helper()
	out, err := Builder{}.Build(context.Background(), db, f)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, out, 0o600); err != nil {
		t.Fatal(err)
	}
	if b, err := exec.Command(bin, "check", "-c", path, "--disable-color").CombinedOutput(); err != nil {
		t.Fatalf("sing-box check rejected the config: %v\n%s", err, b)
	}
}
