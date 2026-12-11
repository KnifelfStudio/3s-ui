package diag

import (
	"os"
	"regexp"
	"slices"
	"testing"
)

// 跳转目标是前后端共用的一份清单，两边各写一遍，这里盯着它们一致。
func TestLinkTargetsMatchFrontend(t *testing.T) {
	src, err := os.ReadFile("../../web/src/utils/panelLinks.ts")
	if err != nil {
		t.Fatal(err)
	}
	list := regexp.MustCompile(`(?s)PANEL_TARGETS = \[(.*?)\]`).FindSubmatch(src)
	if list == nil {
		t.Fatal("PANEL_TARGETS not found")
	}
	var got []string
	for _, m := range regexp.MustCompile(`'([^']*)'`).FindAllSubmatch(list[1], -1) {
		got = append(got, string(m[1]))
	}
	if !slices.Equal(got, LinkTargets) {
		t.Errorf("PANEL_TARGETS = %v\nLinkTargets   = %v", got, LinkTargets)
	}
}

// 每个原因码在中英两份文案里都有。
func TestCodesHaveCopy(t *testing.T) {
	for _, locale := range []string{"zh-CN", "en"} {
		src, err := os.ReadFile("../../web/src/locales/" + locale + "/diag.ts")
		if err != nil {
			t.Fatal(err)
		}
		for _, code := range Codes {
			if !regexp.MustCompile(`(?m)^\s*` + code + `: \{`).Match(src) {
				t.Errorf("%s: no copy for %s", locale, code)
			}
		}
	}
}
