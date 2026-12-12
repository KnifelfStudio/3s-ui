package inbound

import (
	"fmt"
	"strconv"
	"strings"
)

const (
	maxPaddingLines = 64
	maxPaddingStop  = 64
	maxPaddingBytes = 65535
)

// normalizePaddingScheme 校验并整理 AnyTLS 的 padding scheme：每行 key=value，恰有一行 stop=N（N 个包之后停止填充），
// 其余的 key 是包序号，value 是逗号分隔的"字节范围 a-b"或检查点 c（后面没数据就停）。留空表示用内置的方案。
// sing-box 的 check 只拦格式性错误（缺 stop、行不成 key=value），放行 "1=abc"，所以数值在这里校验。
// 整理后是用换行连接的规范写法，对它再调一次不变。
func normalizePaddingScheme(s string) (string, error) {
	var lines []string
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			lines = append(lines, l)
		}
	}
	if len(lines) == 0 {
		return "", nil
	}
	if len(lines) > maxPaddingLines {
		return "", paddingErr("at most %d lines", maxPaddingLines)
	}
	seen := map[string]bool{}
	stop := false
	for _, l := range lines {
		key, val, ok := strings.Cut(l, "=")
		key, val = strings.TrimSpace(key), strings.TrimSpace(val)
		if !ok || val == "" {
			return "", paddingErr("line %q must look like key=value", l)
		}
		if seen[key] {
			return "", paddingErr("duplicate key %q", key)
		}
		seen[key] = true
		if key == "stop" {
			n, err := strconv.Atoi(val)
			if err != nil || n < 1 || n > maxPaddingStop {
				return "", paddingErr("stop must be a number between 1 and %d", maxPaddingStop)
			}
			stop = true
			continue
		}
		if n, err := strconv.Atoi(key); err != nil || n < 0 {
			return "", paddingErr("key %q must be stop or a packet number", key)
		}
		for _, tok := range strings.Split(val, ",") {
			if err := checkPaddingToken(strings.TrimSpace(tok)); err != nil {
				return "", paddingErr("line %q: %v", l, err)
			}
		}
	}
	if !stop {
		return "", paddingErr("a stop=N line is required")
	}
	return strings.Join(lines, "\n"), nil
}

// checkPaddingToken 接受检查点 c 或字节范围 a-b（0 ≤ a ≤ b ≤ 65535）。
func checkPaddingToken(tok string) error {
	if tok == "c" {
		return nil
	}
	lo, hi, ok := strings.Cut(tok, "-")
	a, errA := strconv.Atoi(lo)
	b, errB := strconv.Atoi(hi)
	if !ok || errA != nil || errB != nil || a < 0 || a > b || b > maxPaddingBytes {
		return fmt.Errorf("%q must be c or a byte range such as 100-400 (0 to %d)", tok, maxPaddingBytes)
	}
	return nil
}

func paddingErr(format string, args ...any) error {
	return invalid("anytls padding scheme: " + fmt.Sprintf(format, args...))
}
