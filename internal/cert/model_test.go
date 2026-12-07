package cert

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestCovers(t *testing.T) {
	tests := []struct {
		names []string
		host  string
		want  bool
	}{
		{[]string{"panel.example.com"}, "panel.example.com", true},
		{[]string{"panel.example.com"}, "other.example.com", false},
		{[]string{"*.example.com"}, "panel.example.com", true},
		{[]string{"*.example.com"}, "example.com", false},     // 泛域名不含根域名
		{[]string{"*.example.com"}, "a.b.example.com", false}, // 只覆盖一级
		{[]string{"*.example.com"}, "panel.example.net", false},
		{[]string{"example.com", "*.example.com"}, "example.com", true}, // 上传的证书可以同时覆盖两者
		{[]string{"*.example.com"}, "com", false},
		{nil, "panel.example.com", false},
	}
	for _, tt := range tests {
		if got := (Cert{Names: tt.names}).Covers(tt.host); got != tt.want {
			t.Errorf("Cert{Names: %v}.Covers(%q) = %v, want %v", tt.names, tt.host, got, tt.want)
		}
	}
}

func TestNormalizeDomain(t *testing.T) {
	tests := []struct {
		in      string
		want    string
		wantErr string // 空表示应当通过；否则是错误信息里应有的片段
	}{
		{in: "panel.example.com", want: "panel.example.com"},
		{in: "  Panel.Example.COM. ", want: "panel.example.com"},
		{in: "xn--fiq228c.example.com", want: "xn--fiq228c.example.com"},
		{in: "a-b.c1.io", want: "a-b.c1.io"},
		{in: "", wantErr: "required"},
		{in: "   ", wantErr: "required"},
		{in: "*.example.com", want: "*.example.com"},
		{in: " *.Example.COM. ", want: "*.example.com"},
		{in: "*.a.b.example.com", want: "*.a.b.example.com"},
		{in: "foo.*.example.com", wantErr: "leftmost"},
		{in: "*.*.example.com", wantErr: "leftmost"},
		{in: "*", wantErr: "leftmost"},
		{in: "**.example.com", wantErr: "leftmost"},
		{in: "a*.example.com", wantErr: "leftmost"},
		{in: "*a.example.com", wantErr: "leftmost"},
		{in: "example.*", wantErr: "leftmost"},
		{in: "*.com", wantErr: "fully qualified"},
		{in: "*.", wantErr: "leftmost"},
		{in: "*..example.com", wantErr: "not a valid"},
		{in: "*.1.2.3", wantErr: "not a valid"},
		{in: "1.2.3.4", wantErr: "IP"},
		{in: "2001:db8::1", wantErr: "IP"},
		{in: "[::1]", wantErr: "fully qualified"},
		{in: "localhost", wantErr: "fully qualified"},
		{in: "1.2.3", wantErr: "not a valid"},
		{in: "例子.com", wantErr: "punycode"},
		{in: "a..example.com", wantErr: "not a valid"},
		{in: ".example.com", wantErr: "not a valid"},
		{in: "-a.example.com", wantErr: "not a valid"},
		{in: "a-.example.com", wantErr: "not a valid"},
		{in: "a_b.example.com", wantErr: "not a valid"},
		// 路径穿越与其他会进到存储路径里的字符。
		{in: "../etc/passwd", wantErr: "not a valid"},
		{in: "a/b.example.com", wantErr: "not a valid"},
		{in: `a\b.example.com`, wantErr: "not a valid"},
		{in: "a.example.com/../x", wantErr: "not a valid"},
		{in: "a b.example.com", wantErr: "not a valid"},
		{in: "a.example.com:443", wantErr: "not a valid"},
		{in: strings.Repeat("a", 64) + ".example.com", wantErr: "not a valid"},
		{in: strings.Repeat("a.", 130) + "com", wantErr: "too long"},
	}
	for _, tc := range tests {
		got, err := NormalizeDomain(tc.in)
		if tc.wantErr == "" {
			if err != nil || got != tc.want {
				t.Errorf("NormalizeDomain(%q) = %q, %v; want %q", tc.in, got, err, tc.want)
			}
			continue
		}
		var ie *InputError
		if err == nil || !errors.As(err, &ie) || !strings.Contains(err.Error(), tc.wantErr) {
			t.Errorf("NormalizeDomain(%q) = %q, %v; want InputError containing %q", tc.in, got, err, tc.wantErr)
		}
	}
}

func TestApply(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	files := Files{CertFile: "/d/a.crt", KeyFile: "/d/a.key", NotAfter: now.Add(90 * 24 * time.Hour)}
	issued := Cert{Status: StatusIssued, CertFile: "/d/a.crt", KeyFile: "/d/a.key", NotAfter: files.NotAfter, LastResult: ResultOK}
	tests := []struct {
		name string
		cur  Cert
		ev   Event
		want func(Cert) Cert // 在 cur 的基础上写出期望
	}{
		{"首次签发开始", Cert{Status: StatusPending}, Event{Kind: EventObtaining}, func(c Cert) Cert { c.Status = StatusIssuing; return c }},
		{"失败后重试开始", Cert{Status: StatusFailed, LastResult: ResultError, LastError: "x"}, Event{Kind: EventObtaining},
			func(c Cert) Cert { c.Status = StatusIssuing; return c }},
		{"续签开始不改状态", issued, Event{Kind: EventObtaining, Renewal: true}, func(c Cert) Cert { return c }},
		{"首次签发成功", Cert{Status: StatusIssuing}, Event{Kind: EventObtained}, func(c Cert) Cert {
			c.Status, c.CertFile, c.KeyFile, c.NotAfter = StatusIssued, files.CertFile, files.KeyFile, files.NotAfter
			c.LastResult, c.LastResultAt = ResultOK, now
			return c
		}},
		{"失败后成功清掉错误", Cert{Status: StatusFailed, LastResult: ResultError, LastError: "boom"}, Event{Kind: EventObtained}, func(c Cert) Cert {
			c.Status, c.CertFile, c.KeyFile, c.NotAfter = StatusIssued, files.CertFile, files.KeyFile, files.NotAfter
			c.LastResult, c.LastError, c.LastResultAt = ResultOK, "", now
			return c
		}},
		{"续签成功更新到期时间", Cert{Status: StatusIssued, NotAfter: now.Add(time.Hour), CertFile: "old"}, Event{Kind: EventObtained, Renewal: true}, func(c Cert) Cert {
			c.CertFile, c.KeyFile, c.NotAfter = files.CertFile, files.KeyFile, files.NotAfter
			c.LastResult, c.LastResultAt = ResultOK, now
			return c
		}},
		{"首次签发失败", Cert{Status: StatusIssuing}, Event{Kind: EventFailed, Err: "boom"}, func(c Cert) Cert {
			c.Status, c.LastResult, c.LastError, c.LastResultAt = StatusFailed, ResultError, "boom", now
			return c
		}},
		{"续签失败保持 issued", issued, Event{Kind: EventFailed, Renewal: true, Err: "boom"}, func(c Cert) Cert {
			c.LastResult, c.LastError, c.LastResultAt = ResultError, "boom", now
			return c
		}},
		{"没有证书时的续签失败算失败", Cert{Status: StatusPending}, Event{Kind: EventFailed, Renewal: true, Err: "boom"}, func(c Cert) Cert {
			c.Status, c.LastResult, c.LastError, c.LastResultAt = StatusFailed, ResultError, "boom", now
			return c
		}},
		{"过长的错误被截断", Cert{Status: StatusIssuing}, Event{Kind: EventFailed, Err: strings.Repeat("错", 600)}, func(c Cert) Cert {
			c.Status, c.LastResult, c.LastError, c.LastResultAt = StatusFailed, ResultError, strings.Repeat("错", 500)+"…", now
			return c
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.cur.apply(tc.ev, files, now)
			if want := tc.want(tc.cur); !reflect.DeepEqual(got, want) {
				t.Errorf("apply = %+v\nwant   %+v", got, want)
			}
		})
	}
}
