package settings

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/knifelf/3s-ui/internal/store"
)

// memStore 是内存里的设置表，实现 Getter 与 Writer。
type memStore map[string]string

func (m memStore) Get(_ context.Context, key string) (string, error) {
	v, ok := m[key]
	if !ok {
		return "", fmt.Errorf("setting %q: %w", key, store.ErrNotFound)
	}
	return v, nil
}

func (m memStore) Set(_ context.Context, key, value string) error { m[key] = value; return nil }

// memTx 让写入"要么全写要么全不写"：fn 失败时丢弃改动。
type memTx struct{ m memStore }

func (t memTx) InTx(_ context.Context, fn func(Writer) error) error {
	scratch := memStore{}
	for k, v := range t.m {
		scratch[k] = v
	}
	if err := fn(scratch); err != nil {
		return err
	}
	for k, v := range scratch {
		t.m[k] = v
	}
	return nil
}

type fixture struct {
	m       memStore
	svc     *Service
	checked []string // CheckRun（会运行二进制的那一步）收到的路径
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{m: memStore{}}
	svc, err := NewService(Config{
		Store: f.m, Tx: memTx{f.m},
		CheckFile: func(path string) error {
			if path == "/missing/singbox" {
				return errors.New("no such file")
			}
			return nil
		},
		CheckRun: func(_ context.Context, path string) error {
			f.checked = append(f.checked, path)
			if path == "/not/singbox" {
				return errors.New("does not look like sing-box")
			}
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	f.svc = svc
	return f
}

func TestLoadDefaultsAndInvalidBool(t *testing.T) {
	ctx := context.Background()
	if v, err := Load(ctx, memStore{}); err != nil || v != (Values{}) {
		t.Errorf("empty store: %+v, %v", v, err)
	}
	// 与此前 proxyProtocolEnabled 的约定一致：写坏了的布尔拒绝启动，而不是悄悄按"关"。
	for _, bad := range []string{"yes", "2", "ture", ""} {
		if _, err := Load(ctx, memStore{KeyProxyProtocol: bad}); err == nil {
			t.Errorf("proxy_protocol = %q accepted", bad)
		}
	}
	for in, want := range map[string]bool{"true": true, "1": true, "false": false, "0": false} {
		if v, err := Load(ctx, memStore{KeyProxyProtocol: in}); err != nil || v.ProxyProtocol != want {
			t.Errorf("proxy_protocol = %q: %v, %v", in, v.ProxyProtocol, err)
		}
	}
}

func TestNormalize(t *testing.T) {
	tests := []struct {
		name    string
		in      Values
		want    Values
		wantErr bool
	}{
		{"defaults are fine", Values{PanelPath: "p"}, Values{PanelPath: "p"}, false},
		{"trims and keeps a host name", Values{PanelPath: "p", NodeAddress: "  node.example.com "}, Values{PanelPath: "p", NodeAddress: "node.example.com"}, false},
		{"ipv4", Values{PanelPath: "p", NodeAddress: "203.0.113.9"}, Values{PanelPath: "p", NodeAddress: "203.0.113.9"}, false},
		{"ipv6", Values{PanelPath: "p", NodeAddress: "2001:db8::1"}, Values{PanelPath: "p", NodeAddress: "2001:db8::1"}, false},
		{"node address with a port", Values{NodeAddress: "node.example.com:8443"}, Values{}, true},
		{"node address with a scheme", Values{NodeAddress: "https://node.example.com"}, Values{}, true},
		{"node address with a space inside", Values{NodeAddress: "node example.com"}, Values{}, true},
		{"node address with a leading hyphen label", Values{NodeAddress: "-a.example.com"}, Values{}, true},
		{"non-ascii node address", Values{NodeAddress: "例子.com"}, Values{}, true},
		{"public url loses the trailing slash", Values{PanelPath: "p", PublicURL: "https://panel.example.com/"}, Values{PanelPath: "p", PublicURL: "https://panel.example.com"}, false},
		{"public url keeps the port", Values{PanelPath: "p", PublicURL: "http://panel.example.com:8080"}, Values{PanelPath: "p", PublicURL: "http://panel.example.com:8080"}, false},
		{"public url without scheme", Values{PublicURL: "panel.example.com"}, Values{}, true},
		{"public url with another scheme", Values{PublicURL: "ftp://panel.example.com"}, Values{}, true},
		{"public url with a path", Values{PublicURL: "https://panel.example.com/x"}, Values{}, true},
		{"public url with a query", Values{PublicURL: "https://panel.example.com/?a=b"}, Values{}, true},
		{"public url with credentials", Values{PublicURL: "https://u:p@panel.example.com"}, Values{}, true},
		{"binary path is cleaned", Values{PanelPath: "p", CoreBinaryPath: "/opt/sb/../sb/sing-box"}, Values{PanelPath: "p", CoreBinaryPath: "/opt/sb/sing-box"}, false},
		{"relative binary path", Values{PanelPath: "p", CoreBinaryPath: "sing-box"}, Values{}, true},
		{"panel path loses spaces and slashes", Values{PanelPath: " /my-panel_1/ "}, Values{PanelPath: "my-panel_1"}, false},
		{"empty panel path", Values{}, Values{}, true},
		{"panel path with a slash inside", Values{PanelPath: "a/b"}, Values{}, true},
		{"panel path with a dot", Values{PanelPath: "a.b"}, Values{}, true},
		{"panel path too long", Values{PanelPath: strings.Repeat("a", 65)}, Values{}, true},
		{"panel path taken by subscriptions", Values{PanelPath: "sub"}, Values{}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.in
			err := got.normalize()
			var ie *InputError
			if tt.wantErr {
				if !errors.As(err, &ie) {
					t.Fatalf("err = %v, want *InputError", err)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Errorf("normalize = %+v, %v; want %+v", got, err, tt.want)
			}
		})
	}
}

func TestUpdateChecksTheBinary(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)

	// 文件本身不对（不存在、不可执行）：直接拒绝，不运行任何东西。
	var ie *InputError
	if _, err := f.svc.Update(ctx, Values{PanelPath: "p", CoreBinaryPath: "/missing/singbox"}); !errors.As(err, &ie) {
		t.Fatalf("a missing binary: err = %v, want *InputError", err)
	}
	if len(f.checked) != 0 {
		t.Errorf("a missing binary: ran %v", f.checked)
	}
	// 文件没问题但运行起来不像 sing-box：运行之后被拒。
	if _, err := f.svc.Update(ctx, Values{PanelPath: "p", CoreBinaryPath: "/not/singbox"}); !errors.As(err, &ie) {
		t.Fatalf("a bad binary: err = %v, want *InputError", err)
	}
	if fmt.Sprint(f.checked) != "[/not/singbox]" {
		t.Errorf("a bad binary: ran %v", f.checked)
	}
	if _, ok := f.m[KeyBinaryPath]; ok {
		t.Error("a rejected binary path was saved")
	}
	f.checked = nil

	got, err := f.svc.Update(ctx, Values{PanelPath: "p", CoreBinaryPath: "/opt/sing-box", ProxyProtocol: true, NodeAddress: "n.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if got.CoreBinaryPath != "/opt/sing-box" || f.m[KeyBinaryPath] != "/opt/sing-box" || f.m[KeyProxyProtocol] != "true" {
		t.Errorf("saved = %+v / %v", got, f.m)
	}
	// 路径没变就不再检查（不必每次保存都运行一遍二进制）；留空 = 回到缺省，也无需检查。
	f.checked = nil
	if _, err := f.svc.Update(ctx, Values{PanelPath: "p", CoreBinaryPath: "/opt/sing-box", ProxyProtocol: true}); err != nil || len(f.checked) != 0 {
		t.Errorf("unchanged path: err %v, checked %v", err, f.checked)
	}
	if _, err := f.svc.Update(ctx, Values{PanelPath: "p", ProxyProtocol: true}); err != nil || len(f.checked) != 0 || f.m[KeyBinaryPath] != "" {
		t.Errorf("clearing the path: err %v, checked %v, stored %q", err, f.checked, f.m[KeyBinaryPath])
	}
}

func TestNodeHost(t *testing.T) {
	tests := []struct {
		name        string
		stored      map[string]string
		requestHost string
		want        string
		wantErr     bool
	}{
		{"node address wins", map[string]string{KeyNodeAddress: "node.example.com", KeyPublicURL: "https://panel.example.com"}, "req.example.com", "node.example.com", false},
		{"falls back to the public url's host", map[string]string{KeyPublicURL: "https://panel.example.com:8443"}, "req.example.com", "panel.example.com", false},
		{"falls back to the request host without its port", nil, "req.example.com:28080", "req.example.com", false},
		{"ipv4 request host", nil, "203.0.113.7:28080", "203.0.113.7", false},
		{"ipv6 request host", nil, "[2001:db8::1]:28080", "2001:db8::1", false},
		{"nothing to go on", nil, "", "", true},
		{"unusable request host", nil, "bad host!", "", true},
		// 面板在反向代理或容器之后时，Host 常常是这些：照着它生成的链接连不上，不如让管理员去填节点地址。
		{"loopback name", nil, "localhost:28080", "", true},
		{"loopback ip", nil, "127.0.0.1:28080", "", true},
		{"loopback ipv6", nil, "[::1]:28080", "", true},
		{"private ip", nil, "192.168.1.5:28080", "", true},
		{"docker gateway", nil, "172.17.0.1:28080", "", true},
		{"link-local", nil, "169.254.1.1", "", true},
		{"unspecified", nil, "0.0.0.0:28080", "", true},
		{"single-label name", nil, "panel:28080", "", true},
		// 管理员明确填写的地址不受这条限制。
		{"explicit address may be private", map[string]string{KeyNodeAddress: "192.168.1.5"}, "127.0.0.1", "192.168.1.5", false},
		{"public url may be a single label", map[string]string{KeyPublicURL: "https://nas"}, "127.0.0.1", "nas", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			for k, v := range tt.stored {
				f.m[k] = v
			}
			got, err := f.svc.NodeHost(context.Background(), tt.requestHost)
			if (err != nil) != tt.wantErr || got != tt.want || (tt.wantErr && !errors.Is(err, ErrNodeAddressRequired)) {
				t.Errorf("NodeHost = %q, %v; want %q, err=%v", got, err, tt.want, tt.wantErr)
			}
		})
	}
}

func TestNewServiceValidatesConfig(t *testing.T) {
	if _, err := NewService(Config{}); err == nil {
		t.Error("empty config accepted")
	}
}
