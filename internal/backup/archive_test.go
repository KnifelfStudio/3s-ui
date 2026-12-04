package backup

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// tree 列出 dir 下全部文件（相对路径 → 内容），目录不列。
func tree(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		out[filepath.ToSlash(rel)] = string(b)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

var testKey = strings.Repeat("k", 32)

func testManifest() manifest {
	return manifest{Format: formatName, Version: formatVersion, CreatedAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), CertsDir: "/data/certs"}
}

func TestArchiveRoundTrip(t *testing.T) {
	data := t.TempDir()
	writeFile(t, filepath.Join(data, keyName), testKey)
	writeFile(t, filepath.Join(data, "certs/certificates/ca/a.com/a.com.crt"), "cert")
	writeFile(t, filepath.Join(data, "certs/custom/1/privkey.pem"), "key")
	writeFile(t, filepath.Join(data, "certs/locks/issue_cert_a.com.lock"), "lock") // 运行时的锁，不进备份
	writeFile(t, filepath.Join(data, "rules/geosite-cn.srs"), "rules")             // 可重新下载，不进备份
	writeFile(t, filepath.Join(data, "core/config.json"), "{}")                    // 从库生成，不进备份
	writeFile(t, filepath.Join(data, "outside"), "secret")
	if err := os.Symlink(filepath.Join(data, "outside"), filepath.Join(data, "certs/link")); err != nil {
		t.Fatal(err)
	}
	snap := filepath.Join(t.TempDir(), "snap.db")
	writeFile(t, snap, "database")

	var buf bytes.Buffer
	if err := writeArchive(&buf, testManifest(), snap, data); err != nil {
		t.Fatal(err)
	}
	out := t.TempDir()
	m, err := extract(&buf, out, defaultLimits)
	if err != nil {
		t.Fatal(err)
	}
	if m != testManifest() {
		t.Errorf("manifest = %+v, want %+v", m, testManifest())
	}
	want := map[string]string{
		dbName:                                  "database",
		keyName:                                 testKey,
		"certs/certificates/ca/a.com/a.com.crt": "cert",
		"certs/custom/1/privkey.pem":            "key",
	}
	got := tree(t, out)
	if len(got) != len(want) {
		t.Errorf("extracted %v, want %v", keys(got), keys(want))
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}
	if info, err := os.Stat(filepath.Join(out, dbName)); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("extracted file mode = %v, %v; want 0600", info.Mode(), err)
	}
}

func keys(m map[string]string) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

type entry struct {
	name string
	typ  byte
	body string
	link string
}

func file(name, body string) entry { return entry{name: name, typ: tar.TypeReg, body: body} }
func dir(name string) entry        { return entry{name: name, typ: tar.TypeDir} }

// archiveOf 写一个 tar.gz：manifest 为 nil 时不写清单。
func archiveOf(t *testing.T, m any, entries ...entry) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	if m != nil {
		b, _ := json.Marshal(m)
		entries = append([]entry{file(manifestName, string(b))}, entries...)
	}
	for _, e := range entries {
		h := &tar.Header{Name: e.name, Typeflag: e.typ, Size: int64(len(e.body)), Mode: 0o600, Linkname: e.link}
		if e.typ != tar.TypeReg {
			h.Size = 0
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if e.typ == tar.TypeReg {
			if _, err := tw.Write([]byte(e.body)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestExtractRejects(t *testing.T) {
	m := testManifest()
	db := file(dbName, "database")
	ok := archiveOf(t, m, db)
	isInvalid := func(err error) bool {
		var ie *InvalidError
		return errors.As(err, &ie)
	}
	tests := []struct {
		name string
		data []byte
		lim  limits
		want func(error) bool
	}{
		{"parent traversal", archiveOf(t, m, db, file("../escape", "x")), defaultLimits, isInvalid},
		{"traversal inside certs", archiveOf(t, m, db, file("certs/../../escape", "x")), defaultLimits, isInvalid},
		{"absolute path", archiveOf(t, m, db, file("/tmp/escape", "x")), defaultLimits, isInvalid},
		{"dot segment", archiveOf(t, m, db, file("certs/./a", "x")), defaultLimits, isInvalid},
		{"double slash", archiveOf(t, m, db, file("certs//a", "x")), defaultLimits, isInvalid},
		{"backslash", archiveOf(t, m, db, file(`certs\..\a`, "x")), defaultLimits, isInvalid},
		{"control character", archiveOf(t, m, db, file("certs/a\nb", "x")), defaultLimits, isInvalid},
		{"symlink", archiveOf(t, m, db, entry{name: "certs/link", typ: tar.TypeSymlink, link: "/etc/passwd"}), defaultLimits, isInvalid},
		{"hard link", archiveOf(t, m, db, entry{name: "certs/link", typ: tar.TypeLink, link: dbName}), defaultLimits, isInvalid},
		{"device", archiveOf(t, m, db, entry{name: "certs/dev", typ: tar.TypeChar}), defaultLimits, isInvalid},
		{"duplicate file", archiveOf(t, m, db, file(dbName, "again")), defaultLimits, isInvalid},
		{"duplicate directory", archiveOf(t, m, db, dir("certs/"), dir("certs/")), defaultLimits, isInvalid},
		{"file then directory", archiveOf(t, m, db, file("certs/a", "x"), dir("certs/a/")), defaultLimits, isInvalid},
		{"file inside a file", archiveOf(t, m, db, file("certs/a", "x"), file("certs/a/b", "y")), defaultLimits, isInvalid},
		{"file over an implicit directory", archiveOf(t, m, db, file("certs/a/b", "x"), file("certs/a", "y")), defaultLimits, isInvalid},
		{"unexpected entry", archiveOf(t, m, db, file("rules/x.srs", "x")), defaultLimits, isInvalid},
		{"database as a directory", archiveOf(t, m, dir(dbName+"/")), defaultLimits, isInvalid},
		{"certs as a file", archiveOf(t, m, db, file(certsName, "x")), defaultLimits, isInvalid},
		{"short secret key", archiveOf(t, m, db, file(keyName, "short")), defaultLimits, isInvalid},
		{"no database", archiveOf(t, m, file(keyName, testKey)), defaultLimits, isInvalid},
		{"no manifest", archiveOf(t, nil, db), defaultLimits, isInvalid},
		{"manifest not first", archiveOf(t, nil, db, file(manifestName, "{}")), defaultLimits, isInvalid},
		{"manifest not JSON", archiveOf(t, nil, file(manifestName, "nope"), db), defaultLimits, isInvalid},
		{"other format", archiveOf(t, manifest{Format: "x-ui", Version: 1, CertsDir: "/data/certs"}, db), defaultLimits, isInvalid},
		{"newer format", archiveOf(t, manifest{Format: formatName, Version: formatVersion + 1, CertsDir: "/data/certs"}, db), defaultLimits, func(err error) bool { return errors.Is(err, ErrTooNew) }},
		{"relative certs dir", archiveOf(t, manifest{Format: formatName, Version: 1, CertsDir: "certs"}, db), defaultLimits, isInvalid},
		{"too many entries", archiveOf(t, m, db, file("certs/a", "x"), file("certs/b", "x")), limits{bytes: 1 << 20, entries: 2}, isInvalid},
		{"too large", archiveOf(t, m, db, file("certs/big", strings.Repeat("x", 10000))), limits{bytes: 8000, entries: 10}, func(err error) bool { return errors.Is(err, ErrTooLarge) }},
		{"not gzip", []byte("this is not a backup"), defaultLimits, isInvalid},
		{"empty", nil, defaultLimits, isInvalid},
		{"truncated", ok[:len(ok)-10], defaultLimits, isInvalid},
		{"garbage after the gzip stream", append(bytes.Clone(ok), "trailing"...), defaultLimits, isInvalid},
		{"gzip checksum wrong", func() []byte { b := bytes.Clone(ok); b[len(b)-6] ^= 1; return b }(), defaultLimits, isInvalid},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			parent := t.TempDir()
			out := filepath.Join(parent, "staging", "inner")
			if err := os.MkdirAll(out, 0o700); err != nil {
				t.Fatal(err)
			}
			_, err := extract(bytes.NewReader(tt.data), out, tt.lim)
			if !tt.want(err) {
				t.Fatalf("err = %v, want a different kind of error", err)
			}
			// 解包目录之外什么都没写。
			for p := range tree(t, parent) {
				if !strings.HasPrefix(p, "staging/inner/") {
					t.Errorf("wrote %s outside the extraction directory", p)
				}
			}
			if _, err := os.Lstat("/tmp/escape"); err == nil {
				t.Error("wrote /tmp/escape")
			}
		})
	}
	if _, err := extract(bytes.NewReader(ok), t.TempDir(), defaultLimits); err != nil {
		t.Fatalf("the well-formed archive itself is rejected: %v", err)
	}
}
