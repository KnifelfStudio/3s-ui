package rules

import (
	"slices"
	"testing"
)

// 分流表的顺序就是命中的优先级（取自 Loyalsoldier/clash-rules README 的白名单模式），改动要有意为之。
func TestTableOrder(t *testing.T) {
	var got []string
	for _, e := range Table() {
		got = append(got, e.Type+","+e.Value+","+string(e.Target))
	}
	want := []string{
		"RULE-SET,applications,direct", "DOMAIN,clash.razord.top,direct", "DOMAIN,yacd.haishan.me,direct",
		"RULE-SET,private,direct", "RULE-SET,reject,reject", "RULE-SET,icloud,direct", "RULE-SET,apple,direct",
		"RULE-SET,google,proxy", "RULE-SET,proxy,proxy", "RULE-SET,direct,direct", "RULE-SET,lancidr,direct", "RULE-SET,cncidr,direct",
		"RULE-SET,telegramcidr,proxy", "GEOIP,LAN,direct", "GEOIP,CN,direct", "MATCH,,proxy",
	}
	if !slices.Equal(got, want) {
		t.Errorf("Table =\n%q\nwant\n%q", got, want)
	}
	// 每次一份新的：调用方改了不影响别处。
	tbl := Table()
	tbl[0].Target = Reject
	if Table()[0].Target != Direct {
		t.Error("Table shares its backing array between calls")
	}
}

func TestTableSets(t *testing.T) {
	got := TableSets()
	if len(got) != 11 || got[0] != (Set{Loyalsoldier, "applications"}) || got[len(got)-1] != (Set{Loyalsoldier, "telegramcidr"}) {
		t.Fatalf("TableSets = %v", got)
	}
	for _, s := range got {
		if _, ok := LoyalsoldierBehavior(s.Name); !ok {
			t.Errorf("%s is not a known Loyalsoldier set", s.Name)
		}
	}
}
