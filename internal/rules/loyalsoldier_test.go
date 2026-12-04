package rules

import (
	"testing"
)

func TestLoyalsoldierBehavior(t *testing.T) {
	want := map[string]string{
		"applications": "classical",
		"lancidr":      "ipcidr", "cncidr": "ipcidr", "telegramcidr": "ipcidr",
		"private": "domain", "reject": "domain", "icloud": "domain", "apple": "domain", "google": "domain",
		"proxy": "domain", "direct": "domain", "gfw": "domain", "tld-not-cn": "domain",
	}
	for name, behavior := range want {
		if got, ok := LoyalsoldierBehavior(name); !ok || got != behavior {
			t.Errorf("LoyalsoldierBehavior(%q) = %q %v, want %q", name, got, ok, behavior)
		}
	}
	if _, ok := LoyalsoldierBehavior("foo"); ok {
		t.Error("an unknown name is accepted")
	}
}

func TestParseFileLoyalsoldier(t *testing.T) {
	for _, name := range []string{"reject", "tld-not-cn", "applications"} {
		s := Set{Loyalsoldier, name}
		for _, f := range formatsFor(s) {
			file := s.File(f)
			if file != "loyalsoldier-"+name+"."+string(f) {
				t.Fatalf("File = %q", file)
			}
			if gs, gf, ok := ParseFile(file); !ok || gs != s || gf != f {
				t.Errorf("ParseFile(%q) = %v %v %v", file, gs, gf, ok)
			}
		}
	}
	// Review Focus 4：路径穿越、未知名字、种类与格式不搭的一律认不出；geoip 与旧的 geosite 文件不再提供给客户端。
	for _, bad := range []string{
		"loyalsoldier-foo.yaml", "loyalsoldier-foo.srs", "loyalsoldier-../x.yaml", "loyalsoldier-reject.mrs",
		"loyalsoldier-reject.list", // Loon 列表已不再提供
		"loyalsoldier-.yaml", "loyalsoldier-Reject.yaml", "geosite-cn.yaml", "geosite-cn.srs", "geosite-cn.mrs", "geoip-cn.srs",
	} {
		if _, _, ok := ParseFile(bad); ok {
			t.Errorf("ParseFile(%q) accepted", bad)
		}
	}
}
