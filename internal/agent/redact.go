package agent

import (
	"cmp"
	"fmt"
	"maps"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// 先认凭据（它们里面带着域名和地址，要整个换掉），再认用户名，最后是地址与域名。
var (
	shareLinkRe    = regexp.MustCompile(`(?i)\b(?:vless|vmess|trojan|hysteria2|hy2|tuic|anytls|naive\+https|snell|ss)://\S+`)
	subscriptionRe = regexp.MustCompile(`\S*/sub/\S+`)
	uuidRe         = regexp.MustCompile(`(?i)\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b`)
	wireguardRe    = regexp.MustCompile(`[A-Za-z0-9+/]{43}=`)
	longRe         = regexp.MustCompile(`[A-Za-z0-9+_=-]{24,}`)
	// 面板日志里的 username 是管理员的登录名，panel_path 是面板的隐藏入口（首次启动时记一次），chat_id 是 Telegram 账号。
	attrRe = regexp.MustCompile(`\b(username|panel_path|chat_id)=(?:"[^"]*"|\S+)`)
	// 错误原文里的 user "名字"（slog 里引号带反斜杠）：已删掉的用户不在名单上，只能按这个写法认。
	quotedUserRe = regexp.MustCompile(`(\buser (?:named )?\\?")([^"\\]+)`)
	// 核心认出用户时写 "inbound/vless[in-3]: [名字] …"：这个位置上的一定是用户名，已删掉的用户也认得出。
	coreUserRe = regexp.MustCompile(`(inbound/[^\[\]: ]+\[[^\]]*\]: )\[([^\]]*)\]`)
	// 候选再交给 netip 确认：时间 12:34:56 之类也长这样。
	ipv6Re = regexp.MustCompile(`[\w.%]*:[\w.%]*:[\w.:%]*`)
	ipv4Re = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}\b`)
	// 标签按 Unicode 认：日志里可能是没转成 punycode 的中文或带变音符号的域名。
	domainRe = regexp.MustCompile(`(?i)(?:[\p{L}\p{M}\p{N}_](?:[\p{L}\p{M}\p{N}_-]*[\p{L}\p{M}\p{N}_])?\.)+(?:xn--[a-z0-9-]+|\p{L}[\p{L}\p{M}]+)`)
)

// 以这些结尾的是文件名，不是域名。
var fileExt = []string{"json", "db", "pem", "crt", "key", "srs", "yaml", "yml", "log", "tmp"}

// redactor 打码一次对话里的文字：同一个地址或域名总换成同一个占位符，模型才能把几行日志对起来。
type redactor struct {
	p      Private
	ids    map[string]int64 // 用户名 → id
	names  *regexp.Regexp   // 全部用户名，长的在前；没有用户时是 nil
	seen   map[string]string
	counts map[string]int
}

func newRedactor(p Private) *redactor {
	r := &redactor{p: p, ids: map[string]int64{}, seen: map[string]string{}, counts: map[string]int{}}
	for id, name := range p.Users {
		if name != "" {
			r.ids[name] = id
		}
	}
	names := slices.SortedFunc(maps.Keys(r.ids), func(a, b string) int { return cmp.Or(cmp.Compare(len(b), len(a)), strings.Compare(a, b)) })
	if len(names) > 0 {
		for i, n := range names {
			names[i] = regexp.QuoteMeta(n)
		}
		r.names = regexp.MustCompile(strings.Join(names, "|"))
	}
	return r
}

// looksRandom 区分长随机串和长单词：字母与数字都有。
func looksRandom(m string) bool {
	return strings.ContainsAny(m, "0123456789") && strings.ContainsFunc(m, isASCIILetter)
}

// hasSecret 报告文字里有没有凭据样式的东西（记忆拒收它们）。
func hasSecret(s string) bool {
	return shareLinkRe.MatchString(s) || subscriptionRe.MatchString(s) || uuidRe.MatchString(s) || wireguardRe.MatchString(s) ||
		slices.ContainsFunc(longRe.FindAllString(s, -1), looksRandom)
}

func (r *redactor) redact(s string) string {
	s = shareLinkRe.ReplaceAllString(s, "[link]")
	s = subscriptionRe.ReplaceAllString(s, "[subscription]")
	s = uuidRe.ReplaceAllString(s, "[uuid]")
	s = wireguardRe.ReplaceAllString(s, "[secret]")
	s = longRe.ReplaceAllStringFunc(s, func(m string) string {
		if looksRandom(m) {
			return "[secret]"
		}
		return m
	})
	s = attrRe.ReplaceAllString(s, "$1=[redacted]")
	s = coreUserRe.ReplaceAllStringFunc(s, func(m string) string {
		g := coreUserRe.FindStringSubmatch(m)
		if id, ok := r.ids[g[2]]; ok {
			return fmt.Sprintf("%s[user#%d]", g[1], id)
		}
		return g[1] + "[user#?]"
	})
	s = r.users(s)
	s = quotedUserRe.ReplaceAllStringFunc(s, func(m string) string {
		g := quotedUserRe.FindStringSubmatch(m)
		if strings.HasPrefix(g[2], "user#") {
			return m // 在名单上的，上一步已经换好
		}
		return g[1] + "user#?"
	})
	s = ipv6Re.ReplaceAllStringFunc(s, r.ipv6)
	s = ipv4Re.ReplaceAllStringFunc(s, func(m string) string {
		if a, err := netip.ParseAddr(m); err == nil {
			return r.addr(a, m)
		}
		return m
	})
	return domainRe.ReplaceAllStringFunc(s, r.domain)
}

// users 换掉其余位置的用户名。名字首尾是 ASCII 时要求前后不挨着单词字符，免得叫 "in" 的用户把 inbound、in-3 打烂；
// 带点名字里的一段（叫 "hk" 的用户与 hk.example.com）也不换，整个域名交给后面那一步。
// 中文名字没有词边界可言，见到就换。挨着 '#' 的是已经换好的占位符。
func (r *redactor) users(s string) string {
	if r.names == nil {
		return s
	}
	var b strings.Builder
	last := 0
	for _, m := range r.names.FindAllStringIndex(s, -1) {
		from, to := m[0], m[1]
		before, _ := utf8.DecodeLastRuneInString(s[:from])
		after, _ := utf8.DecodeRuneInString(s[to:])
		first, _ := utf8.DecodeRuneInString(s[from:to])
		final, _ := utf8.DecodeLastRuneInString(s[from:to])
		if before == '#' || after == '#' ||
			isWord(first) && (isWord(before) || dotted(before, s[:max(from-1, 0)], utf8.DecodeLastRuneInString)) ||
			isWord(final) && (isWord(after) || dotted(after, s[min(to+1, len(s)):], utf8.DecodeRuneInString)) {
			continue
		}
		fmt.Fprintf(&b, "%suser#%d", s[last:from], r.ids[s[from:to]])
		last = to
	}
	b.WriteString(s[last:])
	return b.String()
}

// dotted 判断紧邻的是不是"点加单词字符"：edge 是紧邻的字符，rest 是点另一侧的文字，next 取它挨着点的那个字符。
func dotted(edge rune, rest string, next func(string) (rune, int)) bool {
	if edge != '.' {
		return false
	}
	c, _ := next(rest)
	return isWord(c) || unicode.IsLetter(c)
}

func isASCIILetter(c rune) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }

func isWord(c rune) bool { return isASCIILetter(c) || c >= '0' && c <= '9' || c == '-' || c == '_' }

// ipv6 处理一个带两个以上冒号的候选串：前后可能黏着别的东西（"addr:2001:db8::1"、"2001:db8::1: refused"）。
func (r *redactor) ipv6(m string) string {
	for prefix, rest := "", m; ; {
		body, tail := rest, ""
		a, err := netip.ParseAddr(body)
		if err != nil && (strings.HasSuffix(body, ":") || strings.HasSuffix(body, ".")) {
			body, tail = body[:len(body)-1], body[len(body)-1:]
			a, err = netip.ParseAddr(body)
		}
		if err == nil {
			return prefix + r.addr(a, body) + tail
		}
		i := strings.IndexByte(rest, ':')
		if i < 0 {
			return m
		}
		prefix, rest = prefix+rest[:i+1], rest[i+1:]
	}
}

func (r *redactor) addr(a netip.Addr, text string) string {
	a = a.Unmap()
	own := func(l netip.Addr) bool { return l.Unmap() == a }
	ownHost := func(h string) bool {
		b, err := netip.ParseAddr(h)
		return err == nil && own(b)
	}
	if a.IsLoopback() || a.IsUnspecified() || slices.ContainsFunc(r.p.Local, own) || slices.ContainsFunc(r.p.Hosts, ownHost) {
		return text
	}
	return r.placeholder("ip", a.String())
}

func (r *redactor) domain(m string) string {
	name := strings.ToLower(m)
	// 中文不用空格分词，"解析panel.example.com失败"会整个匹配进来：认自己的域名与文件名时去掉两头的非 ASCII。
	// 管理员填的域名都是 ASCII（见 hostname.Valid）。
	own := strings.TrimFunc(name, func(c rune) bool { return c >= utf8.RuneSelf })
	if slices.Contains(fileExt, own[strings.LastIndexByte(own, '.')+1:]) {
		return m
	}
	_, parent, _ := strings.Cut(own, ".")
	for _, h := range r.p.Hosts {
		h = strings.ToLower(strings.TrimSuffix(h, "."))
		if h == own || h == "*."+parent {
			return m
		}
	}
	return r.placeholder("host", name)
}

func (r *redactor) placeholder(kind, value string) string {
	if p, ok := r.seen[value]; ok {
		return p
	}
	r.counts[kind]++
	p := fmt.Sprintf("%s#%d", kind, r.counts[kind])
	r.seen[value] = p
	return p
}
