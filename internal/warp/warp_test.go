package warp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/route"
)

const pubKey = "LusiDhPVXTGWcXdfcFL4WznZxhdjmNeS/YPAeDT2Lno="

// okBody 照 wgcf 的 Register200Response 写（截取用得到的部分）：v4/v6 带着 :0，host 带着端口。
const okBody = `{"id":"dev","type":"a","token":"tok","account":{"id":"acc","warp_plus":false},
"config":{"client_id":"AQID","peers":[{"public_key":"bmXOC+F1FxEMF9dyiK2H5/1SUtzH0JuVo51h2wPfgyo=",
"endpoint":{"v4":"162.159.192.5:0","v6":"[2606:4700:d0::a29f:c005]:0","host":"engage.cloudflareclient.com:2408","ports":[2408,500]}}],
"interface":{"addresses":{"v4":"172.16.0.2","v6":"2606:4700:110:8a36::2"}},"services":{"http_proxy":"172.16.0.1:2480"}}}`

var okReg = route.WarpRegistration{Server: "engage.cloudflareclient.com", Port: 2408, Address: []string{"172.16.0.2/32", "2606:4700:110:8a36::2/128"},
	PeerPublicKey: "bmXOC+F1FxEMF9dyiK2H5/1SUtzH0JuVo51h2wPfgyo=", Reserved: "1,2,3"}

func TestRegister(t *testing.T) {
	var got struct {
		method, path, ua, version, ctype string
		body                             map[string]any
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got.method, got.path, got.ua, got.version, got.ctype = r.Method, r.URL.Path, r.UserAgent(), r.Header.Get("CF-Client-Version"), r.Header.Get("Content-Type")
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &got.body)
		_, _ = io.WriteString(w, okBody)
	}))
	defer srv.Close()
	c := New(srv.URL + "/")
	c.now = func() time.Time { return time.Date(2026, 11, 22, 1, 2, 3, 4e6, time.UTC) }
	reg, err := c.Register(context.Background(), pubKey)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(reg, okReg) {
		t.Errorf("registration = %+v\nwant           %+v", reg, okReg)
	}
	if got.method != "POST" || got.path != "/"+apiVersion+"/reg" || got.ua != userAgent || got.version != clientVersion || !strings.HasPrefix(got.ctype, "application/json") {
		t.Errorf("request = %+v", got)
	}
	// 只发公钥；tos 是同意条款的时间。
	if got.body["key"] != pubKey || got.body["tos"] != "2026-11-22T01:02:03.004Z" || got.body["key_type"] != "curve25519" || got.body["tunnel_type"] != "wireguard" {
		t.Errorf("body = %v", got.body)
	}
	for k := range got.body {
		if strings.Contains(k, "private") {
			t.Errorf("body has %q", k)
		}
	}
}

func TestRegisterFailures(t *testing.T) {
	tests := []struct {
		name    string
		handler http.HandlerFunc
		kind    route.WarpFailure
		msg     string
	}{
		{"rate limited", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, `{"result":null,"success":false,"errors":[{"code":1015,"message":"rate limited"}],"messages":[]}`)
		}, route.WarpRejected, "429 Too Many Requests; rate limited (code 1015)"},
		{"forbidden html", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, "<html>Attention Required</html>")
		}, route.WarpRejected, "403 Forbidden"},
		{"redirect is not followed", func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "https://example.com/elsewhere", http.StatusFound)
		}, route.WarpRejected, "302 Found"},
		{"malformed json", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{"config":`) }, route.WarpBadResponse, "not the expected JSON"},
		{"no config", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{"id":"x"}`) }, route.WarpBadResponse, "no config"},
		{"no peers", func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, `{"config":{"peers":[],"interface":{"addresses":{"v4":"172.16.0.2"}}}}`)
		}, route.WarpBadResponse, "no peer"},
		{"no endpoint", func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, `{"config":{"peers":[{"public_key":"k","endpoint":{}}],"interface":{"addresses":{"v4":"172.16.0.2"}}}}`)
		}, route.WarpBadResponse, "no peer endpoint"},
		{"no address", func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, `{"config":{"peers":[{"public_key":"k","endpoint":{"host":"a.com:2408"}}],"interface":{"addresses":{}}}}`)
		}, route.WarpBadResponse, "no interface address"},
		{"too large", func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, `{"pad":"`+strings.Repeat("x", maxBody)+`"}`)
		}, route.WarpBadResponse, "larger than"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(tt.handler)
			defer srv.Close()
			_, err := New(srv.URL).Register(context.Background(), pubKey)
			var we *route.WarpError
			if !errors.As(err, &we) || we.Kind != tt.kind || !strings.Contains(we.Msg, tt.msg) {
				t.Errorf("err = %#v, want %s containing %q", err, tt.kind, tt.msg)
			}
		})
	}
}

func TestRegisterUnreachable(t *testing.T) {
	// 连接被拒：服务器已经关了。
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	_, err := New(url).Register(context.Background(), pubKey)
	var we *route.WarpError
	if !errors.As(err, &we) || we.Kind != route.WarpUnreachable || strings.Contains(we.Msg, "Post ") {
		t.Errorf("closed server: %#v", err)
	}

	// 超时：服务器不回。
	block := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-block }))
	defer slow.Close()
	defer close(block)
	c := New(slow.URL)
	c.timeout = 50 * time.Millisecond
	if _, err := c.Register(context.Background(), pubKey); !errors.As(err, &we) || we.Kind != route.WarpUnreachable || !strings.Contains(we.Msg, "deadline") {
		t.Errorf("slow server: %#v", err)
	}
}

// 成功的响应套着 Cloudflare 的 {result} 信封也认；地址已带前缀、端口是 0 时补上 ports 里的第一个。
func TestRegisterEnvelopeAndEndpoints(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"success":true,"result":{"config":{"client_id":"bad!","peers":[{"public_key":"k","endpoint":{"v4":"162.159.192.5:0","ports":[500]}}],
"interface":{"addresses":{"v4":"172.16.0.2/32"}}}}}`)
	}))
	defer srv.Close()
	reg, err := New(srv.URL).Register(context.Background(), pubKey)
	want := route.WarpRegistration{Server: "162.159.192.5", Port: 500, Address: []string{"172.16.0.2/32"}, PeerPublicKey: "k"}
	if err != nil || !reflect.DeepEqual(reg, want) {
		t.Errorf("registration = %+v, %v", reg, err)
	}
	for in, want := range map[string]struct {
		host string
		port int
	}{"engage.cloudflareclient.com:2408": {"engage.cloudflareclient.com", 2408}, "[2606:4700:d0::a29f:c005]:0": {"2606:4700:d0::a29f:c005", 0}, "162.159.192.1": {"162.159.192.1", 0}} {
		if h, p, ok := endpoint(in); !ok || h != want.host || p != want.port {
			t.Errorf("endpoint(%q) = %q %d %v", in, h, p, ok)
		}
	}
}
