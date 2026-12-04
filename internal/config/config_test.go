package config

import (
	"errors"
	"flag"
	"testing"
)

func ptr(b bool) *bool { return &b }

func TestLoad(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		env     map[string]string
		want    Config
		wantErr bool
	}{
		{
			name: "defaults",
			want: Config{Listen: defaultListen, DataDir: defaultDataDir},
		},
		{
			name: "env overrides defaults",
			env:  map[string]string{envListen: "0.0.0.0:9000", envDataDir: "/data"},
			want: Config{Listen: "0.0.0.0:9000", DataDir: "/data"},
		},
		{
			name: "flag overrides env",
			args: []string{"-listen", "127.0.0.1:9001", "-data", "/srv"},
			env:  map[string]string{envListen: "0.0.0.0:9000", envDataDir: "/data"},
			want: Config{Listen: "127.0.0.1:9001", DataDir: "/srv"},
		},
		{
			name: "ipv6 listen",
			args: []string{"-listen", "[::1]:9000"},
			want: Config{Listen: "[::1]:9000", DataDir: defaultDataDir},
		},
		{
			name: "proxy protocol unset defers to the setting",
			want: Config{Listen: defaultListen, DataDir: defaultDataDir, ProxyProtocol: nil},
		},
		{
			name: "proxy protocol from env",
			env:  map[string]string{envProxyProtocol: "true"},
			want: Config{Listen: defaultListen, DataDir: defaultDataDir, ProxyProtocol: ptr(true)},
		},
		{
			name: "env false is an override, not unset",
			env:  map[string]string{envProxyProtocol: "false"},
			want: Config{Listen: defaultListen, DataDir: defaultDataDir, ProxyProtocol: ptr(false)},
		},
		{
			name: "flag overrides env",
			args: []string{"-proxy-protocol=false"},
			env:  map[string]string{envProxyProtocol: "true"},
			want: Config{Listen: defaultListen, DataDir: defaultDataDir, ProxyProtocol: ptr(false)},
		},
		{
			name: "bare flag means true",
			args: []string{"-proxy-protocol"},
			want: Config{Listen: defaultListen, DataDir: defaultDataDir, ProxyProtocol: ptr(true)},
		},
		{name: "env not a boolean", env: map[string]string{envProxyProtocol: "yes please"}, wantErr: true},
		{name: "flag not a boolean", args: []string{"-proxy-protocol=maybe"}, wantErr: true},
		{name: "listen without port", args: []string{"-listen", "127.0.0.1"}, wantErr: true},
		{name: "listen port not a number", args: []string{"-listen", "127.0.0.1:http"}, wantErr: true},
		{name: "listen port out of range", args: []string{"-listen", "127.0.0.1:70000"}, wantErr: true},
		{name: "unknown flag", args: []string{"-nope"}, wantErr: true},
		// 联调用的 Bot API 基址只认回环地址：Token 在请求路径里。
		{name: "telegram api on loopback", env: map[string]string{envTelegramAPI: "http://127.0.0.1:18081"}, want: Config{Listen: defaultListen, DataDir: defaultDataDir, TelegramAPI: "http://127.0.0.1:18081"}},
		{name: "telegram api on localhost v6", env: map[string]string{envTelegramAPI: "https://[::1]:8443"}, want: Config{Listen: defaultListen, DataDir: defaultDataDir, TelegramAPI: "https://[::1]:8443"}},
		{name: "telegram api elsewhere", env: map[string]string{envTelegramAPI: "https://evil.example.com"}, wantErr: true},
		{name: "telegram api private address", env: map[string]string{envTelegramAPI: "http://10.0.0.1"}, wantErr: true},
		{name: "telegram api with credentials", env: map[string]string{envTelegramAPI: "http://u:p@127.0.0.1"}, wantErr: true},
		{name: "telegram api not http", env: map[string]string{envTelegramAPI: "file:///tmp"}, wantErr: true},
		{name: "warp api on loopback", env: map[string]string{envWarpAPI: "http://127.0.0.1:18082"}, want: Config{Listen: defaultListen, DataDir: defaultDataDir, WarpAPI: "http://127.0.0.1:18082"}},
		{name: "warp api elsewhere", env: map[string]string{envWarpAPI: "https://api.example.com"}, wantErr: true},
		{name: "warp api with query", env: map[string]string{envWarpAPI: "http://127.0.0.1?x=1"}, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Load(tt.args, func(k string) string { return tt.env[k] })
			if (err != nil) != tt.wantErr {
				t.Fatalf("Load() error = %v, wantErr %v", err, tt.wantErr)
			}
			if got.Listen != tt.want.Listen || got.DataDir != tt.want.DataDir || !sameBool(got.ProxyProtocol, tt.want.ProxyProtocol) || got.TelegramAPI != tt.want.TelegramAPI || got.WarpAPI != tt.want.WarpAPI {
				t.Errorf("Load() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

// restore 命令：-passphrase-file 与参数之后的归档路径；参数写在归档后面就不再当作参数（restore 据此拒绝，免得用错数据目录）。
func TestLoadRestoreArgs(t *testing.T) {
	got, err := Load([]string{"-data", "/srv", "-passphrase-file", "/run/pass", "backup.tar.gz"}, func(string) string { return "" })
	if err != nil || got.DataDir != "/srv" || got.PassphraseFile != "/run/pass" || len(got.Args) != 1 || got.Args[0] != "backup.tar.gz" {
		t.Errorf("Load = %+v, %v", got, err)
	}
	got, err = Load([]string{"backup.tar.gz", "-data", "/srv"}, func(string) string { return "" })
	if err != nil || got.DataDir != defaultDataDir || len(got.Args) != 3 {
		t.Errorf("Load with flags after the archive = %+v, %v", got, err)
	}
}

func TestLoadHelp(t *testing.T) {
	_, err := Load([]string{"-h"}, func(string) string { return "" })
	if !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("Load(-h) error = %v, want flag.ErrHelp", err)
	}
}

func sameBool(a, b *bool) bool { return a == nil && b == nil || a != nil && b != nil && *a == *b }
