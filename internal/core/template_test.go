package core

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/knifelf/3s-ui/internal/store"
)

func TestCheckTemplate(t *testing.T) {
	tests := []struct {
		name    string
		text    string
		wantMsg string // 空表示合法，否则是错误信息里要有的子串
	}{
		{"empty", "", ""},
		{"blank", "  \n\t", ""},
		{"empty object", "{}", ""},
		{"object", `{"ntp":{"enabled":true}}`, ""},
		{"array", `[]`, "JSON object"},
		{"number", `1`, "JSON object"},
		{"null", `null`, "JSON object"},
		{"string", `"x"`, "JSON object"},
		{"broken", `{bad`, "JSON"},
		{"trailing value", `{} {}`, "JSON"},
		{"inbounds", `{"inbounds":[]}`, "inbounds"},
		{"outbounds", `{"outbounds":[]}`, "outbounds"},
		{"endpoints", `{"endpoints":[]}`, "endpoints"},
		// 上限按字节算：一个汉字三个字节。
		{"30000 bytes", `{"a":"` + strings.Repeat("中", 10000) + `"}`, ""},
		{"33000 bytes", `{"a":"` + strings.Repeat("中", 11000) + `"}`, "too large"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := CheckTemplate(tt.text)
			if tt.wantMsg == "" {
				if err != nil {
					t.Fatalf("CheckTemplate = %v, want nil", err)
				}
				return
			}
			var in *InputError
			if !errors.As(err, &in) || !strings.Contains(in.Msg, tt.wantMsg) {
				t.Fatalf("CheckTemplate = %v, want an InputError containing %q", err, tt.wantMsg)
			}
		})
	}
}

func TestMergeTemplate(t *testing.T) {
	tests := []struct {
		name string
		tmpl string
		doc  string
		want string
	}{
		{
			"panel scalars win, template-only keys stay",
			`{"log":{"level":"trace","output":"/var/log/x"}}`,
			`{"log":{"level":"info","timestamp":true}}`,
			`{"log":{"level":"info","output":"/var/log/x","timestamp":true}}`,
		},
		{
			"arrays are replaced as a whole by the panel",
			`{"route":{"rules":[{"a":1}],"auto_detect_interface":true}}`,
			`{"route":{"rules":[{"b":2}],"final":"direct"}}`,
			`{"route":{"rules":[{"b":2}],"auto_detect_interface":true,"final":"direct"}}`,
		},
		{
			"sections the panel did not write survive",
			`{"ntp":{"enabled":true},"dns":{"strategy":"ipv4_only"}}`,
			`{"log":{"level":"info"}}`,
			`{"log":{"level":"info"},"ntp":{"enabled":true},"dns":{"strategy":"ipv4_only"}}`,
		},
		{
			"nested objects merge recursively",
			`{"experimental":{"cache_file":{"enabled":true},"clash_api":{"external_controller":"0.0.0.0:1"}}}`,
			`{"experimental":{"clash_api":{"external_controller":"127.0.0.1:2","secret":"s"}}}`,
			`{"experimental":{"cache_file":{"enabled":true},"clash_api":{"external_controller":"127.0.0.1:2","secret":"s"}}}`,
		},
		{
			"mismatched types: the panel wins",
			`{"log":null,"route":"x"}`,
			`{"log":{"level":"info"},"route":{"final":"direct"}}`,
			`{"log":{"level":"info"},"route":{"final":"direct"}}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out, err := mergeTemplate(tt.tmpl, []byte(tt.doc))
			if err != nil {
				t.Fatal(err)
			}
			var got, want any
			if err := json.Unmarshal(out, &got); err != nil {
				t.Fatalf("output is not JSON: %v\n%s", err, out)
			}
			if err := json.Unmarshal([]byte(tt.want), &want); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("merged = %s\nwant     %s", out, tt.want)
			}
		})
	}

	// 空对象等于没有模板：原样返回，连格式都不动。
	doc := []byte("{\"b\": 1,\n  \"a\": 2}\n")
	if out, err := mergeTemplate("{}", doc); err != nil || string(out) != string(doc) {
		t.Errorf("empty object template = %q, %v; want the document untouched", out, err)
	}
}

func TestMergeTemplateKeepsNumbersAndText(t *testing.T) {
	out, err := mergeTemplate(`{"x":{"big":12345678901234567890,"s":"a<b>&c"}}`, []byte(`{"log":{"level":"info"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "12345678901234567890") {
		t.Errorf("a large integer lost digits:\n%s", out)
	}
	var doc struct {
		X struct{ S string }
	}
	if err := json.Unmarshal(out, &doc); err != nil || doc.X.S != "a<b>&c" {
		t.Errorf("string = %q, %v", doc.X.S, err)
	}
}

func TestMergeTemplateIsDeterministic(t *testing.T) {
	tmpl, doc := `{"ntp":{"enabled":true},"dns":{"strategy":"ipv4_only"}}`, []byte(`{"log":{"level":"info"},"inbounds":[]}`)
	a, err := mergeTemplate(tmpl, doc)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := mergeTemplate(tmpl, doc)
	if string(a) != string(b) {
		t.Error("identical input must give identical bytes, or Apply restarts the core needlessly")
	}
	if !strings.HasSuffix(string(a), "}\n") || !strings.Contains(string(a), "\n  \"log\": {") {
		t.Errorf("want two-space indentation and a trailing newline:\n%s", a)
	}
}

func TestBuilderBaseTemplate(t *testing.T) {
	ctx := context.Background()
	build := func(t *testing.T, db *store.DB) []byte {
		t.Helper()
		out, err := Builder{}.Build(ctx, db, Features{})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	set := func(t *testing.T, db *store.DB, v string) {
		t.Helper()
		if err := store.NewSettings(db).Set(ctx, SettingBaseTemplate, v); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("no template leaves the config byte for byte unchanged", func(t *testing.T) {
		db := newBuilderDB(t)
		want := build(t, db)
		for _, v := range []string{"", "  \n", "{}"} {
			set(t, db, v)
			if got := build(t, db); string(got) != string(want) {
				t.Errorf("template %q changed the config:\n%s\nwant\n%s", v, got, want)
			}
		}
	})

	t.Run("template is the base layer", func(t *testing.T) {
		db := newBuilderDB(t)
		set(t, db, `{"ntp":{"enabled":true,"server":"time.apple.com"},"log":{"level":"trace"}}`)
		var doc struct {
			NTP     struct{ Server string }
			Log     logSection
			Inbound []any `json:"inbounds"`
		}
		if err := json.Unmarshal(build(t, db), &doc); err != nil {
			t.Fatal(err)
		}
		if doc.NTP.Server != "time.apple.com" || doc.Log.Level != "info" || doc.Inbound == nil {
			t.Errorf("doc = %+v, want ntp from the template, log level from the panel and inbounds still []", doc)
		}
	})

	t.Run("a broken stored template fails the build", func(t *testing.T) {
		for _, v := range []string{`[1]`, `{bad`} {
			db := newBuilderDB(t)
			set(t, db, v)
			if _, err := (Builder{}).Build(ctx, db, Features{}); err == nil || !strings.Contains(err.Error(), "base template") {
				t.Errorf("template %q: Build = %v, want an error mentioning the base template", v, err)
			}
		}
	})
}

func TestBuilderBaseTemplatePassesRealSingBoxCheck(t *testing.T) {
	bin := realSingBox(t)
	db := newBuilderDB(t)
	if err := store.NewSettings(db).Set(context.Background(), SettingBaseTemplate, `{"ntp":{"enabled":true,"server":"time.apple.com"}}`); err != nil {
		t.Fatal(err)
	}
	realCheck(t, bin, db, Features{})
}
