package rules

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode"
)

// MaxCustomBytes 是自定义规则文本的上限：JSON 请求体上限 64 KiB，引号与换行转义后文本会变长，留出一倍余量。
const MaxCustomBytes = 32 << 10

// customTypes 是自定义规则支持的 Clash 规则类型 → 值的规范化。GEOIP、GEOSITE、PROCESS-NAME 用客户端内置的数据或本机信息，
// sing-box 订阅表示不了 GEOIP、GEOSITE（没有内置数据），由它的渲染器略过；其余两种格式都写。
// MATCH 不收：它会让分流表整个失效。AND/OR、RULE-SET 等不收：拒绝比悄悄忽略好。
var customTypes = map[string]func(string) (string, error){
	"DOMAIN":         func(v string) (string, error) { return NormalizeValue(Domain, v) },
	"DOMAIN-SUFFIX":  func(v string) (string, error) { return NormalizeValue(DomainSuffix, v) },
	"DOMAIN-KEYWORD": func(v string) (string, error) { return NormalizeValue(DomainKeyword, v) },
	"IP-CIDR":        func(v string) (string, error) { return NormalizeValue(IPCIDR, v) },
	"IP-CIDR6":       func(v string) (string, error) { return NormalizeValue(IPCIDR, v) },
	"SRC-IP-CIDR":    func(v string) (string, error) { return NormalizeValue(IPCIDR, v) },
	"GEOIP":          setName,
	"GEOSITE":        setName,
	"DST-PORT":       portOrRange,
	"PROCESS-NAME":   processName,
}

// noResolveTypes 是 no-resolve 对它有意义的类型（按 IP 匹配的）；其余类型写了也丢掉。
var noResolveTypes = map[string]bool{"IP-CIDR": true, "IP-CIDR6": true, "GEOIP": true}

// ParseCustom 把 Clash 语法的规则（一行一条：类型,值,策略[,no-resolve]）解析成分流表的行，订阅渲染时排在分流表之前。
// 空行与 # 开头的注释跳过；行首的 "- " 去掉，从 Clash 配置的 rules: 里整段粘贴也能用。
// 策略只有订阅里有的三种：DIRECT、REJECT（REJECT-DROP 也当它）、PROXY（节点选择组），不区分大小写。
func ParseCustom(text string) ([]Entry, error) {
	if len(text) > MaxCustomBytes {
		return nil, fmt.Errorf("custom rules are at most %d KiB", MaxCustomBytes>>10)
	}
	var out []Entry
	for i, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "- "))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		e, err := parseCustomLine(line)
		if err != nil {
			return nil, fmt.Errorf("custom rules line %d: %w", i+1, err)
		}
		out = append(out, e)
	}
	return out, nil
}

func parseCustomLine(line string) (Entry, error) {
	f := strings.Split(line, ",")
	for i := range f {
		f[i] = strings.TrimSpace(f[i])
	}
	if len(f) < 3 || len(f) > 4 || (len(f) == 4 && f[3] != "no-resolve") {
		return Entry{}, fmt.Errorf("%q is not TYPE,VALUE,POLICY[,no-resolve]", line)
	}
	typ := strings.ToUpper(f[0])
	norm, ok := customTypes[typ]
	if !ok {
		return Entry{}, fmt.Errorf("unsupported rule type %q", f[0])
	}
	v, err := norm(f[1])
	if err != nil {
		return Entry{}, fmt.Errorf("%s %q: %w", typ, f[1], err)
	}
	e := Entry{Type: typ, Value: v, NoResolve: len(f) == 4 && noResolveTypes[typ]}
	switch strings.ToUpper(f[2]) {
	case "DIRECT":
		e.Target = Direct
	case "REJECT", "REJECT-DROP":
		e.Target = Reject
	case "PROXY":
		e.Target = Proxy
	default:
		return Entry{}, fmt.Errorf("policy %q is not DIRECT, REJECT or PROXY", f[2])
	}
	return e, nil
}

func setName(v string) (string, error) {
	v = strings.ToLower(v)
	if !setNameRe.MatchString(v) {
		return "", errors.New("a name is 1-64 characters of a-z 0-9 ! @ _ -")
	}
	return v, nil
}

// portOrRange 接受 443 或 1000-2000。
func portOrRange(v string) (string, error) {
	lo, hi, isRange := strings.Cut(v, "-")
	if !isRange {
		hi = lo
	}
	a, errA := strconv.Atoi(lo)
	b, errB := strconv.Atoi(hi)
	if errA != nil || errB != nil || a < 1 || b > 65535 || a > b {
		return "", errors.New("a port is 1-65535, a range is like 1000-2000")
	}
	if a == b {
		return strconv.Itoa(a), nil
	}
	return fmt.Sprintf("%d-%d", a, b), nil
}

// processName 收进程名（可以有空格，如 Telegram Desktop）；逗号已被拆行挡掉，控制字符不收。
func processName(v string) (string, error) {
	if v == "" || len(v) > 255 || strings.ContainsFunc(v, unicode.IsControl) {
		return "", errors.New("not a process name")
	}
	return v, nil
}
