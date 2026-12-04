package cert

import (
	"errors"
	"strings"
	"testing"
)

func TestSettingsNormalize(t *testing.T) {
	tests := []struct {
		name    string
		in      Settings
		want    Settings
		wantErr string
	}{
		{name: "零值补默认", in: Settings{}, want: DefaultSettings()},
		{name: "整理邮箱空白", in: Settings{Email: " me@example.com ", CA: CAZeroSSL, HTTPPort: 8080},
			want: Settings{Email: "me@example.com", CA: CAZeroSSL, HTTPPort: 8080}},
		{name: "邮箱可暂时留空", in: Settings{CA: CALetsEncrypt, HTTPPort: 80}, want: Settings{CA: CALetsEncrypt, HTTPPort: 80}},
		{name: "带显示名的邮箱", in: Settings{Email: "Me <me@example.com>"}, wantErr: "plain address"},
		{name: "不是邮箱", in: Settings{Email: "me"}, wantErr: "plain address"},
		{name: "未知 CA", in: Settings{CA: "evilca"}, wantErr: "unknown CA"},
		{name: "端口过大", in: Settings{HTTPPort: 70000}, wantErr: "port"},
		{name: "端口为负", in: Settings{HTTPPort: -1}, wantErr: "port"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.in
			err := got.Normalize()
			if tc.wantErr != "" {
				var ie *InputError
				if !errors.As(err, &ie) || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want InputError containing %q", err, tc.wantErr)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Errorf("got %+v, %v; want %+v", got, err, tc.want)
			}
		})
	}
}

func TestSettingsReady(t *testing.T) {
	tests := []struct {
		name string
		s    Settings
		want error
	}{
		{"齐全", Settings{Email: "a@b.co", Agreed: true}, nil},
		{"没有邮箱", Settings{Agreed: true}, ErrACMENotConfigured},
		{"没同意条款", Settings{Email: "a@b.co"}, ErrACMENotConfigured},
		{"默认设置", DefaultSettings(), ErrACMENotConfigured},
	}
	for _, tc := range tests {
		if got := tc.s.Ready(); !errors.Is(got, tc.want) {
			t.Errorf("%s: Ready = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestDefaultsAreLetsEncrypt(t *testing.T) {
	if d := DefaultSettings(); d.CA != CALetsEncrypt || d.HTTPPort != DefaultHTTPPort || d.Agreed {
		t.Errorf("DefaultSettings = %+v", d)
	}
}
