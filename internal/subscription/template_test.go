package subscription

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

func TestMergeValue(t *testing.T) {
	tests := []struct {
		name string
		t, g any
		want any
	}{
		{"objects merge by key", map[string]any{"a": 1, "b": 2}, map[string]any{"b": 3, "c": 4}, map[string]any{"a": 1, "b": 2, "c": 4}},
		{"nested objects", map[string]any{"dns": map[string]any{"strategy": "ipv4_only"}}, map[string]any{"dns": map[string]any{"servers": []any{"x"}}},
			map[string]any{"dns": map[string]any{"strategy": "ipv4_only", "servers": []any{"x"}}}},
		{"lists join with the template first", []any{"t1"}, []any{"g1", "g2"}, []any{"t1", "g1", "g2"}},
		{"template scalar wins", "rule", "global", "rule"},
		{"template wins on a type mismatch", []any{"t"}, map[string]any{"k": 1}, []any{"t"}},
		{"generated keys the template lacks stay", map[string]any{}, map[string]any{"k": []any{1}}, map[string]any{"k": []any{1}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := mergeValue(tt.t, tt.g); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}
}

func TestCheckTemplate(t *testing.T) {
	tests := []struct {
		f    format
		text string
		err  string // 非空：错误里要有这段
	}{
		{formatSingBox, "", ""},
		{formatSingBox, `{"log":{"level":"warn"}}`, ""},
		{formatSingBox, `{"log":`, "not valid JSON"},
		{formatSingBox, `[1]`, "must be an object"},
		{formatSingBox, `{} {}`, "unexpected data"},
		{formatClash, "mixed-port: 7891\nallow-lan: true\n", ""},
		{formatClash, "- a\n- b\n", "must be an object"},
		{formatClash, "a: [", "not valid YAML"},
		{formatClash, strings.Repeat("a", MaxTemplateBytes+1), "too large"},
	}
	for _, tt := range tests {
		err := checkTemplate(tt.f, tt.text)
		if tt.err == "" {
			if err != nil {
				t.Errorf("%s %q: %v", tt.f, tt.text, err)
			}
			continue
		}
		var input *InputError
		if !errors.As(err, &input) || !strings.Contains(err.Error(), tt.err) {
			t.Errorf("%s %.20q: err = %v, want an InputError with %q", tt.f, tt.text, err, tt.err)
		}
	}
}

// 存了模板的格式在有节点时合并：模板的标量胜出、列表接在前面；没有节点的订阅（拒绝一切）不合并；没有模板的订阅逐字节不变。
func TestRenderAppliesTemplates(t *testing.T) {
	ctx := context.Background()
	st := newStore()
	svc := newService(t, st, fakeSettings{host: "node.example.com"})
	render := func(token, f string) []byte {
		t.Helper()
		res, err := svc.Render(ctx, Request{Token: token, Host: "sub.example.com", Format: f})
		if err != nil {
			t.Fatal(err)
		}
		return res.Body
	}
	plainSB, plainClash := render("tok-alice", "sing-box"), render("tok-alice", "clash")

	if _, err := svc.SetTemplate(ctx, "sing-box", `{"log":{"level":"warn"},"inbounds":[{"type":"mixed","tag":"mixed-in","listen_port":2080}],"route":{"final":"direct"}}`); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SetTemplate(ctx, "clash", "mixed-port: 7891\nrules:\n  - DOMAIN,a.com,DIRECT\n"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SetTemplate(ctx, "v2ray", "{}"); !errors.Is(err, ErrNoTemplate) {
		t.Errorf("v2ray template: err = %v, want ErrNoTemplate", err)
	}

	var sb struct {
		Log      map[string]any
		Inbounds []map[string]any
		Route    map[string]any
	}
	if err := json.Unmarshal(render("tok-alice", "sing-box"), &sb); err != nil {
		t.Fatal(err)
	}
	if sb.Log["level"] != "warn" || sb.Route["final"] != "direct" || len(sb.Inbounds) != 2 || sb.Inbounds[0]["tag"] != "mixed-in" || sb.Inbounds[1]["tag"] != "tun-in" {
		t.Errorf("merged sing-box: log %v, route.final %v, inbounds %v", sb.Log, sb.Route["final"], sb.Inbounds)
	}
	var cl struct {
		MixedPort int      `yaml:"mixed-port"`
		Rules     []string `yaml:"rules"`
		Proxies   []any    `yaml:"proxies"`
	}
	if err := yaml.Unmarshal(render("tok-alice", "clash"), &cl); err != nil {
		t.Fatal(err)
	}
	if cl.MixedPort != 7891 || cl.Rules[0] != "DOMAIN,a.com,DIRECT" || !strings.HasPrefix(cl.Rules[len(cl.Rules)-1], "MATCH,") || len(cl.Proxies) != 2 {
		t.Errorf("merged clash: mixed-port %d, rules %v, %d proxies", cl.MixedPort, cl.Rules, len(cl.Proxies))
	}

	// 没有节点：拒绝一切的配置不合并模板。
	if body := string(render("tok-dave", "sing-box")); strings.Contains(body, "mixed-in") {
		t.Errorf("a subscription without nodes got the template:\n%s", body)
	}
	// 清空模板后回到逐字节相同。
	for _, f := range []string{"sing-box", "clash"} {
		if _, err := svc.SetTemplate(ctx, f, " \n"); err != nil {
			t.Fatal(err)
		}
	}
	if got := render("tok-alice", "sing-box"); string(got) != string(plainSB) {
		t.Error("sing-box subscription changed after clearing the template")
	}
	if got := render("tok-alice", "clash"); string(got) != string(plainClash) {
		t.Error("clash subscription changed after clearing the template")
	}
}
