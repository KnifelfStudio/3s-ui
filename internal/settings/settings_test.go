package settings

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/KnifelfStudio/cantabox/internal/store"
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
	checked []int // CheckPort 收到的端口
}

// newFixture：面板这次启动在 9527 上，8443 被占用，设置里的 HTTPS 状态由 https 决定。
func newFixture(t *testing.T, mutate ...func(*Config)) *fixture {
	t.Helper()
	f := &fixture{m: memStore{}}
	cfg := Config{
		Store: f.m, Tx: memTx{f.m}, ActivePort: DefaultPort,
		CheckPort: func(_ context.Context, port int) error {
			f.checked = append(f.checked, port)
			if port == 8443 {
				return errors.New("port 8443 is already used by an inbound")
			}
			return nil
		},
	}
	for _, m := range mutate {
		m(&cfg)
	}
	svc, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	f.svc = svc
	return f
}

func TestLoad(t *testing.T) {
	ctx := context.Background()
	if v, err := Load(ctx, memStore{}); err != nil || v != (Values{Port: DefaultPort}) {
		t.Errorf("empty store: %+v, %v", v, err)
	}
	if v, err := Load(ctx, memStore{KeyPort: "8080", KeyDomain: "panel.example.com"}); err != nil || v.Port != 8080 || v.Domain != "panel.example.com" {
		t.Errorf("stored values: %+v, %v", v, err)
	}
	// 端口是面板监听用的：写坏了拒绝启动，而不是悄悄换一个。
	for _, bad := range []string{"abc", "0", "65536", "-1", "80.5"} {
		if _, err := Load(ctx, memStore{KeyPort: bad}); err == nil {
			t.Errorf("panel.port = %q accepted", bad)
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
		{"defaults are fine", Values{PanelPath: "p"}, Values{PanelPath: "p", Port: DefaultPort}, false},
		{"trims and keeps a host name", Values{PanelPath: "p", NodeAddress: "  node.example.com "}, Values{PanelPath: "p", Port: DefaultPort, NodeAddress: "node.example.com"}, false},
		{"ipv4", Values{PanelPath: "p", NodeAddress: "203.0.113.9"}, Values{PanelPath: "p", Port: DefaultPort, NodeAddress: "203.0.113.9"}, false},
		{"ipv6", Values{PanelPath: "p", NodeAddress: "2001:db8::1"}, Values{PanelPath: "p", Port: DefaultPort, NodeAddress: "2001:db8::1"}, false},
		{"node address with a port", Values{NodeAddress: "node.example.com:8443"}, Values{}, true},
		{"node address with a scheme", Values{NodeAddress: "https://node.example.com"}, Values{}, true},
		{"node address with a space inside", Values{NodeAddress: "node example.com"}, Values{}, true},
		{"node address with a leading hyphen label", Values{NodeAddress: "-a.example.com"}, Values{}, true},
		{"non-ascii node address", Values{NodeAddress: "例子.com"}, Values{}, true},
		{"domain is lower-cased", Values{PanelPath: "p", Domain: " Panel.Example.COM "}, Values{PanelPath: "p", Port: DefaultPort, Domain: "panel.example.com"}, false},
		{"domain may be a single label", Values{PanelPath: "p", Domain: "nas"}, Values{PanelPath: "p", Port: DefaultPort, Domain: "nas"}, false},
		{"domain with a scheme", Values{Domain: "https://panel.example.com"}, Values{}, true},
		{"domain with a port", Values{Domain: "panel.example.com:8443"}, Values{}, true},
		{"domain with a path", Values{Domain: "panel.example.com/x"}, Values{}, true},
		{"port is kept", Values{PanelPath: "p", Port: 8080}, Values{PanelPath: "p", Port: 8080}, false},
		{"port too large", Values{PanelPath: "p", Port: 65536}, Values{}, true},
		{"negative port", Values{PanelPath: "p", Port: -1}, Values{}, true},
		{"panel path loses spaces and slashes", Values{PanelPath: " /my-panel_1/ "}, Values{PanelPath: "my-panel_1", Port: DefaultPort}, false},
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

// 改端口先检查它能用；改回此刻在用的端口、没改端口时不检查；端口由 -listen 指定时不许改。
func TestUpdatePort(t *testing.T) {
	ctx := context.Background()
	var ie *InputError

	f := newFixture(t)
	if _, err := f.svc.Update(ctx, Values{PanelPath: "p", Port: 8443}); !errors.As(err, &ie) || !strings.Contains(err.Error(), "already used") {
		t.Fatalf("a busy port: err = %v, want *InputError", err)
	}
	if _, ok := f.m[KeyPort]; ok {
		t.Error("a rejected port was saved")
	}
	if got, err := f.svc.Update(ctx, Values{PanelPath: "p", Port: 9000, Domain: "panel.example.com", NodeAddress: "n.example.com"}); err != nil || got.Port != 9000 {
		t.Fatalf("a free port: %+v, %v", got, err)
	}
	if f.m[KeyPort] != "9000" || f.m[KeyDomain] != "panel.example.com" || f.m[KeyNodeAddress] != "n.example.com" {
		t.Errorf("saved = %v", f.m)
	}
	// 重启之前再保存同一个端口，或改回在用的端口，都不必再检查。
	f.checked = nil
	for _, p := range []int{9000, DefaultPort} {
		if _, err := f.svc.Update(ctx, Values{PanelPath: "p", Port: p}); err != nil {
			t.Fatalf("port %d: %v", p, err)
		}
	}
	if len(f.checked) != 0 {
		t.Errorf("checked %v, want nothing", f.checked)
	}

	locked := newFixture(t, func(c *Config) { c.PortLocked = true })
	if _, err := locked.svc.Update(ctx, Values{PanelPath: "p", Port: 9000}); !errors.As(err, &ie) {
		t.Errorf("locked port: err = %v, want *InputError", err)
	}
	if _, err := locked.svc.Update(ctx, Values{PanelPath: "p", Domain: "panel.example.com"}); err != nil {
		t.Errorf("locked port, other fields: %v", err)
	}
}

func TestPublicURL(t *testing.T) {
	tests := []struct {
		name   string
		stored map[string]string
		https  bool
		active int
		want   string
	}{
		{"no domain", nil, true, DefaultPort, ""},
		{"plain http shows the port", map[string]string{KeyDomain: "panel.example.com"}, false, 9527, "http://panel.example.com:9527"},
		{"https shows the port", map[string]string{KeyDomain: "panel.example.com"}, true, 9527, "https://panel.example.com:9527"},
		{"https on 443 hides the port", map[string]string{KeyDomain: "panel.example.com"}, true, 443, "https://panel.example.com"},
		{"http on 80 hides the port", map[string]string{KeyDomain: "panel.example.com"}, false, 80, "http://panel.example.com"},
		{"https on 80 keeps the port", map[string]string{KeyDomain: "panel.example.com"}, true, 80, "https://panel.example.com:80"},
		{"ipv6", map[string]string{KeyDomain: "2001:db8::1"}, false, 9527, "http://[2001:db8::1]:9527"},
		// 保存的端口重启后才生效，在那之前订阅地址用此刻在用的。
		{"active port wins over the saved one", map[string]string{KeyDomain: "panel.example.com", KeyPort: "9000"}, true, 9527, "https://panel.example.com:9527"},
		{"saved port when nothing is active", map[string]string{KeyDomain: "panel.example.com", KeyPort: "9000"}, true, 0, "https://panel.example.com:9000"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t, func(c *Config) {
				c.ActivePort = tt.active
				c.HTTPS = func(context.Context) (bool, error) { return tt.https, nil }
			})
			for k, v := range tt.stored {
				f.m[k] = v
			}
			if got, err := f.svc.PublicURL(context.Background()); err != nil || got != tt.want {
				t.Errorf("PublicURL = %q, %v; want %q", got, err, tt.want)
			}
		})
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
		{"node address wins", map[string]string{KeyNodeAddress: "node.example.com", KeyDomain: "panel.example.com"}, "req.example.com", "node.example.com", false},
		{"falls back to the panel domain", map[string]string{KeyDomain: "panel.example.com"}, "req.example.com", "panel.example.com", false},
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
		{"panel domain may be a single label", map[string]string{KeyDomain: "nas"}, "127.0.0.1", "nas", false},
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
