package backup

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeDB 的快照就是一个写着 content 的文件。
type fakeDB struct{ content string }

func (f fakeDB) Snapshot(_ context.Context, path string) error {
	return os.WriteFile(path, []byte(f.content), 0o600)
}

// fakePrepare 记下调用参数；err 非空时拒绝这个库。
type fakePrepare struct {
	from, to string
	db       string // 被检查的库的内容
	err      error
}

func (f *fakePrepare) prepare(_ context.Context, path, from, to string) (DBInfo, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return DBInfo{}, err
	}
	f.db, f.from, f.to = string(b), from, to
	if f.err != nil {
		return DBInfo{}, f.err
	}
	return DBInfo{PanelPath: "restoredpath", Username: "boss"}, nil
}

type testService struct {
	*Service
	data     string
	prep     *fakePrepare
	restarts int
}

func newTestService(t *testing.T, data string, db Database) *testService {
	t.Helper()
	ts := &testService{data: data, prep: &fakePrepare{}}
	now := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	svc, err := NewService(Config{
		DataDir: data, DB: db, Prepare: ts.prep.prepare, Restart: func() { ts.restarts++ },
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Now: func() time.Time { now = now.Add(time.Second); return now },
		kdf: testKDF,
	})
	if err != nil {
		t.Fatal(err)
	}
	ts.Service = svc
	return ts
}

// sourceData 是一个有数据的数据目录。
func sourceData(t *testing.T) string {
	t.Helper()
	data := t.TempDir()
	writeFile(t, filepath.Join(data, keyName), testKey)
	writeFile(t, filepath.Join(data, "certs/custom/1/fullchain.pem"), "chain")
	return data
}

func exportBytes(t *testing.T, svc *testService, passphrase string) ([]byte, string) {
	t.Helper()
	a, err := svc.Export(context.Background(), passphrase)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := io.ReadAll(a)
	if err != nil {
		t.Fatal(err)
	}
	if int64(len(b)) != a.Size {
		t.Errorf("Size = %d, read %d bytes", a.Size, len(b))
	}
	return b, a.Name
}

// 导出再导入到另一个空的数据目录：下次启动换上之后，库、主密钥、证书都与源一致。
func TestExportImportRoundTrip(t *testing.T) {
	for _, passphrase := range []string{"", "correct horse battery"} {
		t.Run("passphrase="+passphrase, func(t *testing.T) {
			src := newTestService(t, sourceData(t), fakeDB{"source db"})
			b, name := exportBytes(t, src, passphrase)
			if wantSuffix := map[bool]string{false: ".tar.gz", true: ".tar.gz.enc"}[passphrase != ""]; !strings.HasPrefix(name, "cantabox-backup-20260304-") || !strings.HasSuffix(name, wantSuffix) {
				t.Errorf("name = %q", name)
			}
			if encrypted(b) != (passphrase != "") {
				t.Errorf("encrypted = %v, want %v", encrypted(b), passphrase != "")
			}
			// 导出的临时文件没有名字，不在磁盘上。
			if got := tree(t, filepath.Join(src.data, workDirName)); len(got) != 0 {
				t.Errorf("export left files behind: %v", keys(got))
			}

			dst := newTestService(t, t.TempDir(), nil)
			res, err := dst.Import(context.Background(), bytes.NewReader(b), passphrase)
			if err != nil {
				t.Fatal(err)
			}
			if res.PanelPath != "restoredpath" || res.Username != "boss" || res.PreRestore != "" || res.CreatedAt.IsZero() {
				t.Errorf("Import = %+v", res)
			}
			srcCerts, _ := filepath.Abs(filepath.Join(src.data, certsName))
			dstCerts, _ := filepath.Abs(filepath.Join(dst.data, certsName))
			if dst.prep.db != "source db" || dst.prep.from != srcCerts || dst.prep.to != dstCerts {
				t.Errorf("Prepare saw db %q, certs %q → %q", dst.prep.db, dst.prep.from, dst.prep.to)
			}
			if dst.restarts != 1 || !Pending(dst.data) {
				t.Fatalf("restarts = %d, pending = %v", dst.restarts, Pending(dst.data))
			}
			if _, err := ApplyPending(dst.data); err != nil {
				t.Fatal(err)
			}
			got := tree(t, dst.data)
			want := map[string]string{dbName: "source db", keyName: testKey, "certs/custom/1/fullchain.pem": "chain"}
			if len(got) != len(want) {
				t.Errorf("restored %v, want %v", keys(got), keys(want))
			}
			for k, v := range want {
				if got[k] != v {
					t.Errorf("%s = %q, want %q", k, got[k], v)
				}
			}
		})
	}
}

// 导入的任何一步失败，当前数据都原样不动：没有待恢复的备份，没有留下暂存，没有重启。
func TestImportFailureKeepsCurrentData(t *testing.T) {
	src := newTestService(t, sourceData(t), fakeDB{"source db"})
	plain, _ := exportBytes(t, src, "")
	enc, _ := exportBytes(t, src, "correct horse battery")
	isInvalid := func(err error) bool {
		var ie *InvalidError
		return errors.As(err, &ie)
	}
	tests := []struct {
		name       string
		data       []byte
		passphrase string
		prepareErr error
		want       func(error) bool
	}{
		{"not a backup", []byte("hello"), "", nil, isInvalid},
		{"truncated", plain[:len(plain)/2], "", nil, isInvalid},
		{"no passphrase", enc, "", nil, func(err error) bool { return errors.Is(err, ErrPassphraseRequired) }},
		{"wrong passphrase", enc, "wrong horse battery", nil, func(err error) bool { return errors.Is(err, ErrBadPassphrase) }},
		// 这份备份不到一块（64 KiB），截断的就是第一块：与口令不对无从区分。
		{"encrypted and truncated", enc[:len(enc)-1], "correct horse battery", nil, func(err error) bool { return errors.Is(err, ErrBadPassphrase) }},
		{"preparer refuses", plain, "", ErrTooNew, func(err error) bool { return errors.Is(err, ErrTooNew) }},
		{"not a panel database", plain, "", &InvalidError{Msg: "no admin"}, isInvalid},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data := t.TempDir()
			writeFile(t, filepath.Join(data, dbName), "current db")
			writeFile(t, filepath.Join(data, keyName), "current key")
			dst := newTestService(t, data, fakeDB{"current db"})
			dst.prep.err = tt.prepareErr
			_, err := dst.Import(context.Background(), bytes.NewReader(tt.data), tt.passphrase)
			if !tt.want(err) {
				t.Fatalf("err = %v, want a different kind of error", err)
			}
			if dst.restarts != 0 || Pending(data) {
				t.Errorf("restarts = %d, pending = %v", dst.restarts, Pending(data))
			}
			got := tree(t, data)
			if len(got) != 2 || got[dbName] != "current db" || got[keyName] != "current key" {
				t.Errorf("data dir changed: %v", got)
			}
		})
	}
}

// 已有一份就绪的备份在等重启时，再导入直接拒绝。
func TestImportWhilePending(t *testing.T) {
	data := t.TempDir()
	writeFile(t, filepath.Join(data, workDirName, pendingName, dbName), "waiting")
	svc := newTestService(t, data, nil)
	if _, err := svc.Import(context.Background(), strings.NewReader("x"), ""); !errors.Is(err, ErrBusy) {
		t.Errorf("Import = %v, want ErrBusy", err)
	}
}

// 面板正在自更新时导入备份会和它抢同一次重启，直接拒绝。
func TestImportWhileUpdating(t *testing.T) {
	svc := newTestService(t, t.TempDir(), nil)
	svc.cfg.Blocked = func() bool { return true }
	if _, err := svc.Import(context.Background(), strings.NewReader("x"), ""); !errors.Is(err, ErrBusy) {
		t.Errorf("Import = %v, want ErrBusy", err)
	}
}

// 导入前先把当前数据另存成 backups/pre-restore-*.tar.gz（本身是一份能导入的备份），只留最近几份。
func TestImportSavesCurrentData(t *testing.T) {
	src := newTestService(t, sourceData(t), fakeDB{"source db"})
	b, _ := exportBytes(t, src, "")

	data := t.TempDir()
	writeFile(t, filepath.Join(data, keyName), testKey)
	for i := range keepPreRestore + 2 {
		writeFile(t, filepath.Join(data, backupsDirName, preRestorePrefix+"2025010"+string(rune('0'+i))+"-000000.tar.gz"), "old")
	}
	dst := newTestService(t, data, fakeDB{"current db"})
	res, err := dst.Import(context.Background(), bytes.NewReader(b), "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(res.PreRestore, filepath.Join(backupsDirName, preRestorePrefix)) {
		t.Fatalf("PreRestore = %q", res.PreRestore)
	}
	saved, err := os.Open(filepath.Join(data, res.PreRestore))
	if err != nil {
		t.Fatal(err)
	}
	defer saved.Close()
	if info, _ := saved.Stat(); info.Mode().Perm() != 0o600 {
		t.Errorf("pre-restore backup mode = %v, want 0600", info.Mode())
	}
	out := t.TempDir()
	if _, err := extract(saved, out, defaultLimits); err != nil {
		t.Fatalf("the pre-restore backup is not a valid backup: %v", err)
	}
	if got := tree(t, out); got[dbName] != "current db" {
		t.Errorf("pre-restore backup has database %q, want the current one", got[dbName])
	}
	files, _ := filepath.Glob(filepath.Join(data, backupsDirName, "*"))
	if len(files) != keepPreRestore {
		t.Errorf("%d pre-restore backups kept, want %d: %v", len(files), keepPreRestore, files)
	}
	if files[len(files)-1] != filepath.Join(data, res.PreRestore) {
		t.Errorf("the newest backup was pruned: %v", files)
	}
}

func TestExportChecksPassphrase(t *testing.T) {
	svc := newTestService(t, sourceData(t), fakeDB{"db"})
	_, err := svc.Export(context.Background(), "short")
	var ie *InputError
	if !errors.As(err, &ie) {
		t.Errorf("Export = %v, want an InputError", err)
	}
}
