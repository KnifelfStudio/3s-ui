package secret

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func newBox(t *testing.T, fill byte) *Box {
	t.Helper()
	b, err := New(bytes.Repeat([]byte{fill}, KeySize))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestNewKeySize(t *testing.T) {
	for _, n := range []int{0, 16, 31, 33, 64} {
		if _, err := New(make([]byte, n)); err == nil {
			t.Errorf("New with %d-byte key should fail", n)
		}
	}
}

func TestSealOpen(t *testing.T) {
	box := newBox(t, 1)
	tests := []struct {
		name  string
		plain string
	}{
		{"typical", `{"api_token":"abc123"}`},
		{"empty", ""},
		{"unicode", "令牌-🔑"},
		{"long", string(bytes.Repeat([]byte("x"), 10000))},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sealed, err := box.Seal([]byte(tt.plain), []byte("ctx"))
			if err != nil {
				t.Fatal(err)
			}
			if tt.plain != "" && bytes.Contains(sealed, []byte(tt.plain)) {
				t.Error("ciphertext contains the plaintext")
			}
			got, err := box.Open(sealed, []byte("ctx"))
			if err != nil || string(got) != tt.plain {
				t.Errorf("Open = %q, %v; want %q", got, err, tt.plain)
			}
		})
	}
}

func TestOpenFailures(t *testing.T) {
	box := newBox(t, 1)
	sealed, err := box.Seal([]byte("secret"), []byte("cloudflare"))
	if err != nil {
		t.Fatal(err)
	}
	flip := func(i int) []byte {
		c := bytes.Clone(sealed)
		c[i] ^= 1
		return c
	}
	tests := []struct {
		name   string
		box    *Box
		sealed []byte
		aad    string
	}{
		{"wrong key", newBox(t, 2), sealed, "cloudflare"},
		{"wrong aad", box, sealed, "other"},
		{"tampered nonce", box, flip(0), "cloudflare"},
		{"tampered body", box, flip(len(sealed) - 1), "cloudflare"},
		{"truncated", box, sealed[:len(sealed)-1], "cloudflare"},
		{"too short", box, []byte{1, 2, 3}, "cloudflare"},
		{"nil", box, nil, "cloudflare"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := tt.box.Open(tt.sealed, []byte(tt.aad)); !errors.Is(err, ErrOpen) {
				t.Errorf("err = %v, want ErrOpen", err)
			}
		})
	}
}

func TestSealNonceUnique(t *testing.T) {
	box := newBox(t, 1)
	seen := map[string]bool{}
	for range 1000 {
		s, err := box.Seal([]byte("same"), nil)
		if err != nil {
			t.Fatal(err)
		}
		n := string(s[:box.aead.NonceSize()])
		if seen[n] {
			t.Fatal("nonce reused")
		}
		seen[n] = true
	}
}

func TestLoadOrCreateKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "secret.key")
	k1, err := LoadOrCreateKey(path)
	if err != nil || len(k1) != KeySize {
		t.Fatalf("create: %v, len %d", err, len(k1))
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("key file mode = %v, %v; want 0600", fi, err)
	}
	k2, err := LoadOrCreateKey(path)
	if err != nil || !bytes.Equal(k1, k2) {
		t.Errorf("second load differs or failed: %v", err)
	}
	// 损坏的文件必须报错，且不能被覆盖。
	if err := os.WriteFile(path, []byte("short"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOrCreateKey(path); err == nil {
		t.Error("corrupt key file accepted")
	}
	if b, _ := os.ReadFile(path); string(b) != "short" {
		t.Error("corrupt key file was overwritten")
	}
}
