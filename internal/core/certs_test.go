package core

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/cert"
	"github.com/KnifelfStudio/cantabox/internal/inbound"
	"github.com/KnifelfStudio/cantabox/internal/rules"
	"github.com/KnifelfStudio/cantabox/internal/store"
)

// panelCertDB 返回一个数据库：一张证书（状态与文件由参数给出）和一个绑定它的 Trojan 入站，外加一个不相干的入站。
func panelCertDB(t *testing.T, c cert.Cert, enabled bool) (*store.DB, int64) {
	t.Helper()
	ctx := context.Background()
	db := newBuilderDB(t)
	c.Domain, c.Challenge, c.CreatedAt = "a.example.com", cert.ChallengeDNS01, time.Unix(1, 0)
	created, err := store.NewCerts(db).Create(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	bound := inbound.Inbound{Name: "bound", Protocol: inbound.Trojan, Port: 20001, Enabled: enabled, TLS: inbound.TLS{Mode: inbound.TLSCert, CertID: created.ID}}
	other := normalized(t, inbound.Inbound{Name: "other", Protocol: inbound.VMess, Port: 20002})
	other.ID = 0
	for _, in := range []inbound.Inbound{bound, other} {
		if _, err := store.NewInbounds(db).Create(ctx, in); err != nil {
			t.Fatal(err)
		}
	}
	return db, created.ID
}

func builtInbounds(t *testing.T, out []byte) map[string]map[string]any {
	t.Helper()
	var doc struct {
		Inbounds []map[string]any `json:"inbounds"`
	}
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatal(err)
	}
	byTag := map[string]map[string]any{}
	for _, ib := range doc.Inbounds {
		byTag[ib["tag"].(string)] = ib
	}
	return byTag
}

// 面板证书的路径在生成配置时查出；证书不可用时只有这个入站不进配置，其余入站与整份配置照常（核心不被它拖垮）。
func TestBuilderPanelCerts(t *testing.T) {
	dir := t.TempDir()
	crt, key := selfSignedCert(t, dir)
	tests := []struct {
		name    string
		cert    cert.Cert
		enabled bool
		want    bool   // 绑定的入站在配置里
		warn    string // 非空：日志里要有这段原因
	}{
		{"issued", cert.Cert{Status: cert.StatusIssued, CertFile: crt, KeyFile: key}, true, true, ""},
		{"not issued yet", cert.Cert{Status: cert.StatusPending}, true, false, "has not been issued"},
		{"first issuance failed after the files were lost", cert.Cert{Status: cert.StatusFailed, CertFile: crt, KeyFile: key}, true, false, "has not been issued"},
		{"files missing on disk", cert.Cert{Status: cert.StatusIssued, CertFile: filepath.Join(dir, "gone.crt"), KeyFile: key}, true, false, "gone.crt"},
		{"disabled inbound is not looked at", cert.Cert{Status: cert.StatusPending}, false, false, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db, _ := panelCertDB(t, tt.cert, tt.enabled)
			var logs bytes.Buffer
			b := NewBuilder(slog.New(slog.NewTextHandler(&logs, nil)), rules.Cache{}, nil)
			out, err := b.Build(context.Background(), db, Features{})
			if err != nil {
				t.Fatalf("Build failed instead of leaving one inbound out: %v", err)
			}
			got := builtInbounds(t, out)
			if _, ok := got[inboundTag(2)]; !ok {
				t.Error("the unrelated inbound is missing")
			}
			ib, ok := got[inboundTag(1)]
			if ok != tt.want {
				t.Fatalf("bound inbound in config = %v, want %v:\n%s", ok, tt.want, out)
			}
			if ok {
				want := map[string]any{"enabled": true, "certificate_path": crt, "key_path": key}
				if tls, _ := ib["tls"].(map[string]any); !equalJSON(tls, want) {
					t.Errorf("tls = %v, want %v", tls, want)
				}
			}
			if tt.warn == "" {
				if logs.Len() != 0 {
					t.Errorf("unexpected log:\n%s", logs.String())
				}
			} else if !strings.Contains(logs.String(), tt.warn) || !strings.Contains(logs.String(), "inbound=bound") {
				t.Errorf("log does not explain why the inbound was left out (want %q):\n%s", tt.warn, logs.String())
			}
		})
	}
}

func equalJSON(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return bytes.Equal(x, y)
}

// Build 在每次 Apply 时都运行：同一个原因只警告一次，证书恢复可用时记一条，配置里重新出现这个入站。
func TestBuilderPanelCertLogsOnce(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	crt, key := selfSignedCert(t, dir)
	db, id := panelCertDB(t, cert.Cert{Status: cert.StatusPending}, true)
	var logs bytes.Buffer
	b := NewBuilder(slog.New(slog.NewTextHandler(&logs, nil)), rules.Cache{}, nil)
	for range 3 {
		if _, err := b.Build(ctx, db, Features{}); err != nil {
			t.Fatal(err)
		}
	}
	if n := strings.Count(logs.String(), "left out"); n != 1 {
		t.Errorf("warned %d times, want once:\n%s", n, logs.String())
	}
	// 签发成功（这就是 certLink 在 cert_obtained 之后 Apply 时的情形）。
	if err := store.NewCerts(db).UpdateState(ctx, cert.Cert{ID: id, Status: cert.StatusIssued, CertFile: crt, KeyFile: key}); err != nil {
		t.Fatal(err)
	}
	out, err := b.Build(ctx, db, Features{})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := builtInbounds(t, out)[inboundTag(1)]; !ok || !strings.Contains(logs.String(), "back in the sing-box config") {
		t.Errorf("inbound back = %v, logs:\n%s", ok, logs.String())
	}
}

// 用面板证书的入站生成的配置要被真实的 sing-box 接受（没有 sing-box 时跳过）。
func TestPanelCertPassesRealSingBoxCheck(t *testing.T) {
	bin := realSingBox(t)
	crt, key := selfSignedCert(t, t.TempDir())
	db, _ := panelCertDB(t, cert.Cert{Status: cert.StatusIssued, CertFile: crt, KeyFile: key}, true)
	out, err := Builder{}.Build(context.Background(), db, Features{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), crt) {
		t.Fatalf("certificate path not in config:\n%s", out)
	}
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, out, 0o600); err != nil {
		t.Fatal(err)
	}
	if b, err := exec.Command(bin, "check", "-c", path, "--disable-color").CombinedOutput(); err != nil {
		t.Fatalf("sing-box check rejected the config: %v\n%s", err, b)
	}
}
