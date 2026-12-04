package subscription

import "testing"

func TestPickFormat(t *testing.T) {
	tests := []struct {
		name, param, ua string
		want            format
	}{
		// 常见客户端的 UA
		{"clash verge", "", "clash-verge/v1.7.7", formatClash},
		{"clash verge rev", "", "clash-verge/v2.0.1", formatClash},
		{"mihomo", "", "mihomo/1.18.8", formatClash},
		{"clash.meta", "", "Clash.Meta/1.16", formatClash},
		{"clash meta for android", "", "ClashMetaForAndroid/2.10.1.Meta", formatClash},
		{"clash for windows", "", "ClashforWindows/0.20.39", formatClash},
		{"stash", "", "Stash/2.5.0 Clash/1.9.0", formatClash},
		{"flclash", "", "FlClash/v0.8.60", formatClash},
		{"clashx", "", "ClashX/1.118.0", formatClash},
		{"sing-box core", "", "sing-box 1.9.3", formatSingBox},
		{"sfa", "", "SFA/1.9.3 (472; sing-box 1.9.3; language zh_CN)", formatSingBox},
		{"sfi", "", "SFI/1.9.3 (123; sing-box 1.9.3)", formatSingBox},
		{"sfm", "", "SFM/1.9.3", formatSingBox},
		{"hiddify names clash too but wants sing-box", "", "HiddifyNext/2.0.5 (android) like ClashMeta v2ray sing-box", formatSingBox},
		{"v2rayn", "", "v2rayN/7.10.5", formatV2Ray},
		{"v2rayng", "", "v2rayNG/1.9.30", formatV2Ray},
		// 默认
		{"browser", "", "Mozilla/5.0 (Windows NT 10.0) AppleWebKit/537.36 Chrome/126 Safari/537.36", defaultFormat},
		{"curl", "", "curl/8.4.0", defaultFormat},
		{"empty", "", "", defaultFormat},
		// 参数优先，且不分大小写
		{"param beats UA", "v2ray", "clash-verge/v2", formatV2Ray},
		{"param singbox alias", "singbox", "v2rayN/7", formatSingBox},
		{"param sing-box", "sing-box", "", formatSingBox},
		{"param upper case", "CLASH", "sing-box 1.9", formatClash},
		// 认不出的参数当作没给
		{"unknown param falls back to UA", "nope", "v2rayN/7", formatV2Ray},
		{"unknown param falls back to default", "nope", "curl/8", defaultFormat},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := pickFormat(tt.param, tt.ua); got != tt.want {
				t.Errorf("pickFormat(%q, %q) = %q, want %q", tt.param, tt.ua, got, tt.want)
			}
		})
	}
}

// 表里每一项指向的格式都存在，免得增补时写错名字。
func TestFormatTablesPointAtRenderers(t *testing.T) {
	for name, f := range formatNames {
		if renderers[f] == nil {
			t.Errorf("format name %q -> %q has no renderer", name, f)
		}
	}
	for _, c := range clientAgents {
		if renderers[c.format] == nil {
			t.Errorf("UA %q -> %q has no renderer", c.contains, c.format)
		}
	}
	if renderers[defaultFormat] == nil {
		t.Error("default format has no renderer")
	}
}
