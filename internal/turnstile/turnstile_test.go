package turnstile

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strings"
	"testing"

	"github.com/KnifelfStudio/cantabox/internal/secret"
	"github.com/KnifelfStudio/cantabox/internal/store"
)

type memStore map[string]string

func (m memStore) Get(_ context.Context, k string) (string, error) {
	v, ok := m[k]
	if !ok {
		return "", fmt.Errorf("setting %q: %w", k, store.ErrNotFound)
	}
	return v, nil
}

func (m memStore) Set(_ context.Context, k, v string) error { m[k] = v; return nil }

// fakeCloudflare 按 secret 与 response 的取值回答，并记下最近一次请求的表单。
type fakeCloudflare struct {
	last map[string]string
	srv  *httptest.Server
}

func newFakeCloudflare(t *testing.T) *fakeCloudflare {
	t.Helper()
	f := &fakeCloudflare{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		f.last = map[string]string{"secret": r.Form.Get("secret"), "response": r.Form.Get("response"), "remoteip": r.Form.Get("remoteip")}
		var res any
		switch {
		case r.Form.Get("secret") == "down":
			http.Error(w, "boom", http.StatusBadGateway)
			return
		case r.Form.Get("secret") != "good-secret":
			res = map[string]any{"success": false, "error-codes": []string{"invalid-input-secret"}}
		case r.Form.Get("response") == "good-token":
			res = map[string]any{"success": true}
		default:
			res = map[string]any{"success": false, "error-codes": []string{"invalid-input-response"}}
		}
		_ = json.NewEncoder(w).Encode(res)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func newTestService(t *testing.T, cf *fakeCloudflare) (*Service, memStore) {
	t.Helper()
	box, err := secret.New(bytes.Repeat([]byte{7}, secret.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	st := memStore{}
	svc, err := NewService(Config{Store: st, Secrets: box, VerifyURL: cf.srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	return svc, st
}

func TestSave(t *testing.T) {
	tests := []struct {
		name         string
		site, secret string
		preset       bool // 先保存过一份正确的配置
		wantInput    string
	}{
		{name: "ok", site: "0xSITE", secret: "good-secret"},
		{name: "blank site key", site: " ", secret: "good-secret", wantInput: "site key is required"},
		{name: "site key with a space inside", site: "0x S", secret: "good-secret", wantInput: "site key is not valid"},
		{name: "secret omitted, none stored", site: "0xSITE", wantInput: "secret key is required"},
		{name: "secret omitted keeps the stored one", site: "0xNEW", preset: true},
		{name: "wrong secret", site: "0xSITE", secret: "bad", wantInput: "Cloudflare rejected the secret key"},
		{name: "cloudflare down", site: "0xSITE", secret: "down", wantInput: "cannot check the secret key"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc, st := newTestService(t, newFakeCloudflare(t))
			ctx := context.Background()
			if tt.preset {
				if err := svc.Save(ctx, "0xOLD", "good-secret"); err != nil {
					t.Fatal(err)
				}
			}
			err := svc.Save(ctx, tt.site, tt.secret)
			if tt.wantInput != "" {
				var in *InputError
				if !errors.As(err, &in) || !strings.Contains(in.Msg, tt.wantInput) {
					t.Fatalf("Save = %v; want InputError containing %q", err, tt.wantInput)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			got, err := svc.Status(ctx)
			if err != nil || !got.Enabled || got.SiteKey != strings.TrimSpace(tt.site) {
				t.Fatalf("Status = %+v, %v", got, err)
			}
			for k, v := range st {
				if strings.Contains(v, "good-secret") {
					t.Errorf("setting %q holds the secret key in plaintext", k)
				}
			}
		})
	}
}

func TestVerify(t *testing.T) {
	ip := netip.MustParseAddr("203.0.113.9")
	tests := []struct {
		name    string
		token   string
		ip      netip.Addr
		wantErr func(error) bool
		wantIP  string
	}{
		{name: "valid", token: "good-token", ip: ip, wantErr: func(err error) bool { return err == nil }, wantIP: "203.0.113.9"},
		{name: "valid without ip", token: "good-token", wantErr: func(err error) bool { return err == nil }},
		{name: "rejected", token: "stale", ip: ip, wantErr: func(err error) bool { return errors.Is(err, ErrFailed) }, wantIP: "203.0.113.9"},
		{name: "empty token never reaches cloudflare", token: "", wantErr: func(err error) bool { return errors.Is(err, ErrFailed) }},
		{name: "oversized token never reaches cloudflare", token: strings.Repeat("x", maxTokenLen+1), wantErr: func(err error) bool { return errors.Is(err, ErrFailed) }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cf := newFakeCloudflare(t)
			svc, _ := newTestService(t, cf)
			ctx := context.Background()
			if err := svc.Save(ctx, "0xSITE", "good-secret"); err != nil {
				t.Fatal(err)
			}
			cf.last = nil
			err := svc.Verify(ctx, tt.token, tt.ip)
			if !tt.wantErr(err) {
				t.Fatalf("Verify = %v", err)
			}
			if tt.token == "" || len(tt.token) > maxTokenLen {
				if cf.last != nil {
					t.Error("a token that cannot be valid still called Cloudflare")
				}
				return
			}
			if cf.last["secret"] != "good-secret" || cf.last["response"] != tt.token || cf.last["remoteip"] != tt.wantIP {
				t.Errorf("Cloudflare got %v", cf.last)
			}
		})
	}
}

func TestVerifyUnavailable(t *testing.T) {
	cf := newFakeCloudflare(t)
	svc, _ := newTestService(t, cf)
	ctx := context.Background()
	if err := svc.Save(ctx, "0xSITE", "good-secret"); err != nil {
		t.Fatal(err)
	}
	cf.srv.Close()
	var un *UnavailableError
	if err := svc.Verify(ctx, "good-token", netip.Addr{}); !errors.As(err, &un) {
		t.Fatalf("Verify = %v; want *UnavailableError", err)
	}
}

func TestClear(t *testing.T) {
	svc, _ := newTestService(t, newFakeCloudflare(t))
	ctx := context.Background()
	if err := svc.Save(ctx, "0xSITE", "good-secret"); err != nil {
		t.Fatal(err)
	}
	if err := svc.Clear(ctx); err != nil {
		t.Fatal(err)
	}
	if got, err := svc.Status(ctx); err != nil || got.Enabled || got.SiteKey != "" {
		t.Fatalf("Status after Clear = %+v, %v", got, err)
	}
	// 清掉之后再保存必须重新给秘密密钥：旧的不能悄悄留着。
	if err := svc.Save(ctx, "0xSITE", ""); err == nil {
		t.Fatal("Save without a secret after Clear should fail")
	}
}

func TestSaveNeedsPrerequisites(t *testing.T) {
	svc, st := newTestService(t, newFakeCloudflare(t))
	missing := []string{NeedPanelHTTPS}
	svc.cfg.Missing = func(context.Context) ([]string, error) { return missing, nil }
	ctx := context.Background()

	var pe *PrerequisiteError
	if err := svc.Save(ctx, "0xSITE", "good-secret"); !errors.As(err, &pe) || !slices.Equal(pe.Missing, missing) {
		t.Fatalf("Save = %v; want PrerequisiteError %v", err, missing)
	}
	if len(st) != 0 {
		t.Errorf("a refused Save wrote %v", st)
	}
	if got, err := svc.Missing(ctx); err != nil || !slices.Equal(got, missing) {
		t.Errorf("Missing = %v, %v", got, err)
	}

	missing = nil
	if err := svc.Save(ctx, "0xSITE", "good-secret"); err != nil {
		t.Fatal(err)
	}
	// 已经开着时，前提之后又不满足了：不会被自动关掉，也能关；只是再改不了。
	missing = []string{NeedPublicURL}
	if got, err := svc.Status(ctx); err != nil || !got.Enabled {
		t.Fatalf("Status = %+v, %v; want still enabled", got, err)
	}
	if err := svc.Save(ctx, "0xOTHER", ""); !errors.As(err, &pe) {
		t.Errorf("Save = %v; want PrerequisiteError", err)
	}
	if err := svc.Clear(ctx); err != nil {
		t.Errorf("Clear = %v", err)
	}
}
