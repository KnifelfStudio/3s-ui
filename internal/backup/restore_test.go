package backup

import (
	"os"
	"path/filepath"
	"testing"
)

// restoreFixture 是一个有旧数据、并且有一份待恢复备份的数据目录。
func restoreFixture(t *testing.T) string {
	t.Helper()
	data := t.TempDir()
	for name, content := range map[string]string{
		"panel.db":             "old db",
		"panel.db-wal":         "old wal",
		"secret.key":           "old key",
		"certs/old.pem":        "old cert",
		"core/config.json":     "old config",
		"core/config.json.bak": "older config",
		"core/sing-box":        "binary",
		"rules/geosite-cn.srs": "rules",
		"backups/pre-restore-20260101-000000.tar.gz": "saved",
		workDirName + "/pending/panel.db":            "new db",
		workDirName + "/pending/secret.key":          "new key",
		workDirName + "/pending/certs/new.pem":       "new cert",
		workDirName + "/staging-123/panel.db":        "abandoned import",
	} {
		writeFile(t, filepath.Join(data, name), content)
	}
	return data
}

// checkRestored 要求数据目录里正好是恢复后的样子：换上的是备份，库的 WAL 与从旧库生成的核心配置不见了，
// 与数据无关的（核心二进制、规则集缓存、留给人看的备份）原样保留，工作目录已清空。
func checkRestored(t *testing.T, data string) {
	t.Helper()
	want := map[string]string{
		"panel.db":             "new db",
		"secret.key":           "new key",
		"certs/new.pem":        "new cert",
		"core/sing-box":        "binary",
		"rules/geosite-cn.srs": "rules",
		"backups/pre-restore-20260101-000000.tar.gz": "saved",
	}
	got := tree(t, data)
	if len(got) != len(want) {
		t.Errorf("data dir has %v, want %v", keys(got), keys(want))
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}
	if Pending(data) {
		t.Error("still pending after the restore")
	}
}

func TestApplyPending(t *testing.T) {
	data := restoreFixture(t)
	restored, err := ApplyPending(data)
	if err != nil || !restored {
		t.Fatalf("ApplyPending = %v, %v; want true", restored, err)
	}
	checkRestored(t, data)

	// 再启动一次什么都不做。
	if restored, err := ApplyPending(data); err != nil || restored {
		t.Errorf("second ApplyPending = %v, %v; want false", restored, err)
	}
}

func TestApplyPendingWithoutPending(t *testing.T) {
	data := t.TempDir()
	if restored, err := ApplyPending(data); err != nil || restored {
		t.Fatalf("ApplyPending on an empty dir = %v, %v", restored, err)
	}
	// 中断的导入与导出留下的临时文件在启动时清掉，数据不动。
	writeFile(t, filepath.Join(data, "panel.db"), "db")
	writeFile(t, filepath.Join(data, workDirName, "staging-1/panel.db"), "half")
	writeFile(t, filepath.Join(data, workDirName, "snapshot-1/panel.db"), "copy")
	if restored, err := ApplyPending(data); err != nil || restored {
		t.Fatalf("ApplyPending = %v, %v", restored, err)
	}
	if got := tree(t, data); len(got) != 1 || got["panel.db"] != "db" {
		t.Errorf("data dir = %v, want only panel.db", got)
	}
}

// 换数据的中途崩溃（断电、被杀）后再启动，从断点继续，结果与一次做完相同。
func TestApplyPendingResumes(t *testing.T) {
	mv := func(t *testing.T, data, from, to string) {
		t.Helper()
		to = filepath.Join(data, to)
		if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(filepath.Join(data, from), to); err != nil {
			t.Fatal(err)
		}
	}
	partial := workDirName + "/old.partial/"
	old := workDirName + "/old/"
	pending := workDirName + "/pending/"
	moveAllAside := func(t *testing.T, data string) {
		for _, n := range []string{"panel.db", "panel.db-wal", "secret.key", "certs", "core/config.json", "core/config.json.bak"} {
			mv(t, data, n, partial+n)
		}
	}
	tests := []struct {
		name  string
		crash func(t *testing.T, data string)
	}{
		{"phase 1 started", func(t *testing.T, data string) {
			mv(t, data, "panel.db", partial+"panel.db")
			mv(t, data, "certs", partial+"certs")
		}},
		{"phase 1 moved everything but did not mark it", moveAllAside},
		{"phase 1 done", func(t *testing.T, data string) {
			moveAllAside(t, data)
			mv(t, data, partial, old)
		}},
		{"phase 2 started", func(t *testing.T, data string) {
			moveAllAside(t, data)
			mv(t, data, partial, old)
			mv(t, data, pending+"panel.db", "panel.db")
			mv(t, data, pending+"certs", "certs")
		}},
		{"phase 2 done", func(t *testing.T, data string) {
			moveAllAside(t, data)
			mv(t, data, partial, old)
			for _, n := range []string{"panel.db", "secret.key", "certs"} {
				mv(t, data, pending+n, n)
			}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data := restoreFixture(t)
			tt.crash(t, data)
			restored, err := ApplyPending(data)
			if err != nil || !restored {
				t.Fatalf("ApplyPending = %v, %v; want true", restored, err)
			}
			checkRestored(t, data)
		})
	}
}
