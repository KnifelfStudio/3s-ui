package route

import (
	"slices"
	"strings"
	"testing"
)

func socks(tag, detour string) Outbound {
	return Outbound{Tag: tag, Type: SOCKS, Options: Options{Server: "a.com", Port: 1, Detour: detour}}
}

func group(tag string, members ...string) Outbound {
	return Outbound{Tag: tag, Type: Selector, Options: Options{Members: members}}
}

func TestFindCycle(t *testing.T) {
	tests := []struct {
		name string
		all  []Outbound
		want []string // nil 即没有环
	}{
		{"empty", nil, nil},
		{"chain", []Outbound{socks("a", "b"), socks("b", "c"), socks("c", "")}, nil},
		{"diamond is not a loop", []Outbound{group("g", "a", "b"), socks("a", "c"), socks("b", "c"), socks("c", "")}, nil},
		{"builtin direct", []Outbound{group("g", "direct"), socks("a", "direct")}, nil},
		{"self detour", []Outbound{socks("a", "a")}, []string{"a", "a"}},
		{"self member", []Outbound{group("g", "x", "g")}, []string{"g", "g"}},
		{"detour loop", []Outbound{socks("a", "b"), socks("b", "c"), socks("c", "a")}, []string{"a", "b", "c", "a"}},
		{"group loop", []Outbound{group("g1", "g2"), group("g2", "direct", "g1")}, []string{"g1", "g2", "g1"}},
		// 环经过分组与 detour 两种边：分组里的代理又以这个分组为前置。
		{"mixed loop", []Outbound{group("g", "a"), socks("a", "g")}, []string{"g", "a", "g"}},
		{"loop not at start", []Outbound{socks("x", "a"), socks("a", "b"), socks("b", "a")}, []string{"a", "b", "a"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := findCycle(tt.all); !slices.Equal(got, tt.want) {
				t.Errorf("findCycle = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestCheckRefs(t *testing.T) {
	others := []Outbound{socks("a", ""), group("g", "a"), {Tag: "d", Type: Direct}, {Tag: "d2", Type: Direct, Options: Options{BindInterface: "eth0"}}}
	tests := []struct {
		name string
		o    Outbound
		err  string // 空即通过
	}{
		{"existing detour", socks("b", "a"), ""},
		{"builtin member", group("g2", "direct", "a", "g"), ""},
		{"missing detour", socks("b", "nope"), `"nope" does not exist`},
		// sing-box 拒绝空的直连出站当前置，但 check 不查，启动才报。
		{"builtin direct as detour", socks("b", "direct"), "leave the detour empty"},
		{"empty direct as detour", socks("b", "d"), "leave the detour empty"},
		{"bound direct as detour", socks("b", "d2"), ""},
		{"empty direct as member", group("g2", "d"), ""},
		{"missing member", group("g2", "a", "zz"), `"zz" does not exist`},
		{"self", socks("b", "b"), "loop: b -> b"},
		// a 改成以 g 为前置，而 g 的成员是 a。
		{"loop through existing", socks("a", "g"), "loop"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rest := slices.DeleteFunc(slices.Clone(others), func(x Outbound) bool { return x.Tag == tt.o.Tag })
			err := checkRefs(tt.o, rest)
			if tt.err == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.err) {
				t.Errorf("err = %v, want it to contain %q", err, tt.err)
			}
		})
	}
}
