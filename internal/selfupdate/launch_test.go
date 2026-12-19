package selfupdate

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// updateScenario 搭一个数据目录：系统二进制（/usr/local/bin 那个）是 1.0.0，可选地已经有一个更新过的二进制；
// 假 GitHub 上有 target 这个版本（行为是 mode）。触发一次更新，再像 systemd 那样运行到稳定。
type updateScenario struct {
	managed string // 已有的 selfupdate/cantabox 的版本；空表示没有
	target  string
	mode    string
}

func (sc updateScenario) run(t *testing.T) (dataDir, sysBin string) {
	t.Helper()
	root := t.TempDir()
	dataDir = filepath.Join(root, "data")
	sysBin = filepath.Join(root, "bin", "cantabox")
	writeExecutable(t, sysBin, fakeBinary(t, "1.0.0", "ok"))
	if sc.managed != "" {
		writeExecutable(t, filepath.Join(dataDir, dirName, binName), fakeBinary(t, sc.managed, "ok"))
	}
	writeExecutable(t, filepath.Join(dataDir, dbName), []byte("v1 data"))
	writeExecutable(t, filepath.Join(dataDir, triggerName), nil)
	srv, ca := fakeGitHub(t, fakeRelease{tag: "v" + sc.target, pkg: panelPackage(t, sc.target, sc.mode)})
	logs := unit(t, sysBin, dataDir, envFakeAPI+"="+srv.URL, envFakeCA+"="+ca, envFakeTarget+"="+sc.target)
	t.Cleanup(func() {
		if t.Failed() || os.Getenv("SHOW_LOGS") != "" {
			t.Log(logs)
		}
	})
	return dataDir, sysBin
}

func lastResult(t *testing.T, dataDir string) Result {
	t.Helper()
	var r Result
	if err := json.Unmarshal([]byte(readFile(t, filepath.Join(dataDir, dirName, resultName))), &r); err != nil {
		t.Fatalf("result.json: %v", err)
	}
	return r
}

func TestUpdateConfirms(t *testing.T) {
	dataDir, sysBin := updateScenario{target: "1.1.0", mode: "ok"}.run(t)
	dir := filepath.Join(dataDir, dirName)
	if got := runs(t, dataDir); !slices.Equal(got, []string{"1.0.0", "1.1.0"}) {
		t.Errorf("runs = %v, want the old version, then the new one in the same process", got)
	}
	if r := lastResult(t, dataDir); !r.OK || r.From != "1.0.0" || r.To != "1.1.0" {
		t.Errorf("result = %+v", r)
	}
	if string(fakeBinary(t, "1.1.0", "ok")) != readFile(t, filepath.Join(dir, binName)) {
		t.Error("the new binary is not in place")
	}
	for _, name := range []string{pendingName, dbBakName, bakName} {
		if exists(filepath.Join(dir, name)) {
			t.Errorf("%s left behind after a confirmed update", name)
		}
	}
	if got := readFile(t, filepath.Join(dataDir, dbName)); got != "migrated by 1.1.0" {
		t.Errorf("database = %q, want the new version's", got)
	}
	// 之后 systemd 再拉起系统二进制，它转到更新过的那个。
	unit(t, sysBin, dataDir)
	if got := runs(t, dataDir); !slices.Equal(got, []string{"1.0.0", "1.1.0", "1.1.0"}) {
		t.Errorf("runs after a restart = %v, want the updated version", got)
	}
}

// 已经更新过一次的部署再更新：确认之后上一个版本的二进制（cantabox.bak）也要清掉。
func TestUpdateConfirmsRemovesPreviousBinary(t *testing.T) {
	dataDir, _ := updateScenario{managed: "1.1.0", target: "1.2.0", mode: "ok"}.run(t)
	if exists(filepath.Join(dataDir, dirName, bakName)) {
		t.Errorf("%s left behind after a confirmed update", bakName)
	}
}

func TestUpdateRollsBack(t *testing.T) {
	tests := []struct {
		name    string
		sc      updateScenario
		runs    []string
		managed string // 回滚后的 selfupdate/cantabox 的版本；空表示不该存在
	}{
		// 新版本改了库之后崩溃：systemd 拉起系统二进制，进程号变了，回滚，回到 /usr/local/bin 那个。
		{"crash after an install from the system binary", updateScenario{target: "1.1.0", mode: "crash"}, []string{"1.0.0", "1.1.0", "1.0.0"}, ""},
		// 卡住：看门狗让它退出，同样回滚。
		{"hang", updateScenario{target: "1.1.0", mode: "hang"}, []string{"1.0.0", "1.1.0", "1.0.0"}, ""},
		// 已经更新过一次：回到上一个 selfupdate/cantabox（cantabox.bak），而不是系统二进制。
		{"crash after an update from an updated binary", updateScenario{managed: "1.1.0", target: "1.2.0", mode: "crash"}, []string{"1.1.0", "1.2.0", "1.1.0"}, "1.1.0"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dataDir, _ := tt.sc.run(t)
			dir := filepath.Join(dataDir, dirName)
			if got := runs(t, dataDir); !slices.Equal(got, tt.runs) {
				t.Errorf("runs = %v, want %v", got, tt.runs)
			}
			r := lastResult(t, dataDir)
			if r.OK || r.Code != CodeRolledBack || r.To != tt.sc.target {
				t.Errorf("result = %+v, want a rollback from %s", r, tt.sc.target)
			}
			if got := readFile(t, filepath.Join(dataDir, dbName)); got != "v1 data" {
				t.Errorf("database = %q, want the snapshot taken before the update", got)
			}
			if exists(filepath.Join(dataDir, dbName+"-wal")) {
				t.Error("the new version's WAL was left next to the restored database")
			}
			for _, name := range []string{pendingName, dbBakName, bakName} {
				if exists(filepath.Join(dir, name)) {
					t.Errorf("%s left behind after the rollback", name)
				}
			}
			managed := filepath.Join(dir, binName)
			switch {
			case tt.managed == "" && exists(managed):
				t.Error("the failed binary is still in selfupdate/")
			case tt.managed != "" && readFile(t, managed) != string(fakeBinary(t, tt.managed, "ok")):
				t.Errorf("selfupdate/cantabox is not %s after the rollback", tt.managed)
			}
		})
	}
}

func TestLaunchedEnv(t *testing.T) {
	tests := []struct{ in, want []string }{
		{[]string{"A=1"}, []string{"A=1", "PANEL_LAUNCHED=1"}},
		// 已有的空值必须去掉：子进程读到的是第一个，留着它就会一直转下去。
		{[]string{"PANEL_LAUNCHED=", "A=1"}, []string{"A=1", "PANEL_LAUNCHED=1"}},
		{[]string{"PANEL_LAUNCHED=1", "PANEL_LAUNCHED_X=2"}, []string{"PANEL_LAUNCHED_X=2", "PANEL_LAUNCHED=1"}},
	}
	for _, tt := range tests {
		if got := launchedEnv(tt.in); !slices.Equal(got, tt.want) {
			t.Errorf("launchedEnv(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}
