package agent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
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

func testBox(t *testing.T) *secret.Box {
	t.Helper()
	box, err := secret.New(bytes.Repeat([]byte{7}, secret.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	return box
}

func newTestService(t *testing.T) (*Service, memStore) {
	t.Helper()
	st := memStore{}
	s, err := New(Config{Store: st, Secrets: testBox(t), Panel: &fakePanel{}})
	if err != nil {
		t.Fatal(err)
	}
	return s, st
}

func TestSettingsSave(t *testing.T) {
	ctx := context.Background()
	s, st := newTestService(t)
	if err := s.Save(ctx, " https://api.example.com/v1/ ", " m ", "sk-test"); err != nil {
		t.Fatal(err)
	}
	got, err := s.Status(ctx)
	if want := (Status{BaseURL: "https://api.example.com/v1", Model: "m", KeySet: true, Enabled: true}); err != nil || got != want {
		t.Fatalf("Status = %+v, %v; want %+v", got, err, want)
	}
	for k, v := range st {
		if strings.Contains(v, "sk-test") {
			t.Errorf("setting %q holds the API key in plaintext", k)
		}
	}
	// 地址不变、Key 传空：沿用。
	if err := s.Save(ctx, "https://api.example.com/v1", "m2", ""); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Status(ctx); !got.KeySet || got.Model != "m2" {
		t.Fatalf("Status = %+v; want the key kept", got)
	}
	// 换了地址却不重填 Key：旧 Key 不能发给新主机，什么都不改。
	err = s.Save(ctx, "https://evil.example.net/v1", "m3", "")
	var in *InputError
	if !errors.As(err, &in) || in.Msg != "API key is required when the API address changes" {
		t.Fatalf("Save = %v; want InputError", err)
	}
	if got, _ := s.Status(ctx); got.BaseURL != "https://api.example.com/v1" || got.Model != "m2" || !got.KeySet {
		t.Fatalf("Status = %+v; want unchanged", got)
	}
	if err := s.Clear(ctx); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Status(ctx); err != nil || got != (Status{}) {
		t.Fatalf("Status after Clear = %+v, %v", got, err)
	}
}

func TestSettingsSaveRejects(t *testing.T) {
	for _, tt := range []struct{ url, model string }{
		{"", "m"}, {"api.example.com", "m"}, {"ftp://x", "m"}, {"https://u:p@x", "m"}, {"https://x/v1?k=1", "m"}, {"https://x", " "},
	} {
		s, st := newTestService(t)
		var in *InputError
		if err := s.Save(context.Background(), tt.url, tt.model, "sk"); !errors.As(err, &in) {
			t.Errorf("Save(%q, %q) = %v; want InputError", tt.url, tt.model, err)
		}
		if len(st) != 0 {
			t.Errorf("Save(%q, %q) wrote %v", tt.url, tt.model, st)
		}
	}
}

// 本地模型常常不要 Key。
func TestSettingsWithoutKey(t *testing.T) {
	s, _ := newTestService(t)
	if err := s.Save(context.Background(), "http://127.0.0.1:11434/v1", "llama", ""); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Status(context.Background()); !got.Enabled || got.KeySet {
		t.Fatalf("Status = %+v; want enabled without a key", got)
	}
}
