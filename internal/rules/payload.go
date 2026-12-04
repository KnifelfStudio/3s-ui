package rules

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"strings"
)

// yamlValueRe 是 Loyalsoldier 文本里一个值的字符：域名（可带 +. 与 *）、网段、PROCESS-NAME,名字 这样的经典规则。
// 值会原样出现在 Clash 的规则集里，所以不信任上游：认不出的行让整份作废（保留旧缓存）。
var yamlValueRe = regexp.MustCompile(`^[A-Za-z0-9+*_.,:/!@-]+$`)

// 经典规则（applications）里有带空格与 % 的进程名（Surge 2、Surge%202），只对它放宽这两个字符。
var yamlClassicalValueRe = regexp.MustCompile(`^[A-Za-z0-9+*_.,:/!@% -]+$`)

// PayloadItems 解析 `payload:` 加一行一项的列表（`  - '值'`），返回去掉引号的各项；一项也没有也算错。
func PayloadItems(body []byte, classical bool) ([]string, error) {
	valueRe := yamlValueRe
	if classical {
		valueRe = yamlClassicalValueRe
	}
	sc := bufio.NewScanner(bytes.NewReader(body))
	sc.Buffer(make([]byte, 0, 4096), 4096)
	if !sc.Scan() || strings.TrimSpace(sc.Text()) != "payload:" {
		return nil, errors.New("not a rule set list (no payload header)")
	}
	var items []string
	for line := 2; sc.Scan(); line++ {
		text := strings.TrimRight(sc.Text(), " \r")
		if text == "" {
			continue
		}
		item, ok := strings.CutPrefix(text, "  - ")
		if !ok {
			return nil, fmt.Errorf("line %d is not a list item", line)
		}
		if len(item) >= 2 && item[0] == '\'' && item[len(item)-1] == '\'' {
			item = item[1 : len(item)-1]
		}
		if !valueRe.MatchString(item) {
			return nil, fmt.Errorf("line %d has an unexpected value", line)
		}
		items = append(items, item)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return nil, errors.New("the list is empty")
	}
	return items, nil
}

// singBoxSource 是 sing-box 规则集的源格式。版本 1 就够用（domain、ip_cidr、process_name 都在里面），
// `rule-set compile` 写出的 srs 也是这个最低版本，所以老客户端读得了。
// 一份规则集只会有一类字段（域名一类、网段一类、进程名一类）：sing-box 里不同类的字段是"且"的关系，混在一条规则里会永远不命中。
type singBoxSource struct {
	Version int               `json:"version"`
	Rules   []singBoxHeadless `json:"rules"`
}

type singBoxHeadless struct {
	Domain       []string `json:"domain,omitempty"`
	DomainSuffix []string `json:"domain_suffix,omitempty"`
	DomainRegex  []string `json:"domain_regex,omitempty"`
	IPCIDR       []string `json:"ip_cidr,omitempty"`
	ProcessName  []string `json:"process_name,omitempty"`
}

// SingBoxSource 把一份规则集的各项（PayloadItems 的结果）写成 sing-box 的源格式 JSON；behavior 是 LoyalsoldierBehavior。
// 域名按小写写出（上游有大写，sing-box 按小写匹配）；`+.x` 与 `.x` 都写成后缀（`.x` 多匹配了 x 本身，换来不要求较新的客户端）；
// 带 `*` 的写成正则，`*` 是一个标签。各项去重、保持原顺序。
func SingBoxSource(behavior string, items []string) ([]byte, error) {
	var r singBoxHeadless
	// 用集合去重：上游列表有二十多万项，逐个线性查重是 O(n²)，曾让一次转换耗时十几秒，面板关闭也要等它跑完。
	// 键带上字段：同一个 x 可以既是 domain 又是 domain_suffix（上游的 `x` 与 `+.x`），两边都要留。
	type key struct {
		field *[]string
		v     string
	}
	seen := make(map[key]struct{}, len(items))
	add := func(dst *[]string, v string) {
		k := key{dst, v}
		if _, dup := seen[k]; dup {
			return
		}
		seen[k] = struct{}{}
		*dst = append(*dst, v)
	}
	for _, it := range items {
		switch behavior {
		case "ipcidr":
			p, err := netip.ParsePrefix(it)
			if err != nil {
				return nil, fmt.Errorf("%q is not a CIDR", it)
			}
			add(&r.IPCIDR, p.String())
		case "classical":
			name, ok := strings.CutPrefix(it, "PROCESS-NAME,")
			if !ok {
				return nil, fmt.Errorf("unsupported rule %q (only PROCESS-NAME)", it)
			}
			add(&r.ProcessName, name)
		default:
			v := strings.ToLower(it)
			suffix := false
			if rest, ok := strings.CutPrefix(v, "+."); ok {
				v, suffix = rest, true
			} else if rest, ok := strings.CutPrefix(v, "."); ok {
				v, suffix = rest, true
			}
			switch {
			case strings.Contains(v, "*"):
				parts := strings.Split(v, "*")
				for i := range parts {
					parts[i] = regexp.QuoteMeta(parts[i])
				}
				add(&r.DomainRegex, "^"+strings.Join(parts, "[^.]+")+"$")
			case suffix:
				add(&r.DomainSuffix, v)
			default:
				add(&r.Domain, v)
			}
		}
	}
	return json.Marshal(singBoxSource{Version: 1, Rules: []singBoxHeadless{r}})
}
