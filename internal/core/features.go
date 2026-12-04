package core

import "strings"

// Features 是核心二进制编译进去的、面板要用的能力。官方发行版没有 V2Ray API，
// 而按用户统计流量只能靠它（Clash API 的连接里没有用户信息），所以面板要求自己编译的核心（见 make core）。
// 核心不带某个 tag 时面板照常工作，只是少了对应的功能，并且配置里不能出现那一节（sing-box 会拒绝启动）：
// 没有 v2ray_api 就不统计流量，没有 clash_api 就看不到在线连接（6.2；官方发行版与 make core 都带它）。
type Features struct {
	V2RayAPI bool
	ClashAPI bool
}

// parseFeatures 从 `sing-box version` 输出里的 "Tags: a,b,c" 一行取出能力。
func parseFeatures(out string) Features {
	for _, line := range strings.Split(out, "\n") {
		tags, ok := strings.CutPrefix(strings.TrimSpace(line), "Tags:")
		if !ok {
			continue
		}
		var f Features
		for _, tag := range strings.Split(tags, ",") {
			switch strings.TrimSpace(tag) {
			case "with_v2ray_api":
				f.V2RayAPI = true
			case "with_clash_api":
				f.ClashAPI = true
			}
		}
		return f
	}
	return Features{}
}
