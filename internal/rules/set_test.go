package rules

import "testing"

// 服务端路由规则的 geosite 值只能是 Loyalsoldier 的域名规则集（网段与进程名的集合不能当域名集用），
// geoip 值是 Loyalsoldier/geoip 的名字，只收窄字符集；两者都会拼进缓存的文件名，不许带路径。
func TestNormalizeValueRuleSets(t *testing.T) {
	tests := []struct {
		m       Match
		in      string
		want    string
		wantErr bool
	}{
		{Loyalsoldier, " Google ", "google", false},
		{Loyalsoldier, "tld-not-cn", "tld-not-cn", false},
		{Loyalsoldier, "gfw", "gfw", false},
		{Loyalsoldier, "openai", "", true},       // 上游没有这个集合
		{Loyalsoldier, "lancidr", "", true},      // 是网段集合
		{Loyalsoldier, "applications", "", true}, // 是进程名集合
		{Loyalsoldier, "../google", "", true},
		{GeoIP, "CN", "cn", false},
		{GeoIP, "telegram", "telegram", false},
		{GeoIP, "../cn", "", true},
		{GeoIP, "", "", true},
	}
	for _, tt := range tests {
		got, err := NormalizeValue(tt.m, tt.in)
		if (err != nil) != tt.wantErr || got != tt.want {
			t.Errorf("NormalizeValue(%s, %q) = %q, %v; want %q, err %v", tt.m, tt.in, got, err, tt.want, tt.wantErr)
		}
	}
}
