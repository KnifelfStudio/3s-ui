package logbuf

import (
	"strings"
	"unicode/utf8"
)

// MaxLineBytes 是一行的上限，超出的部分截掉（排障时至少看得到开头）。
const MaxLineBytes = 4096

// Clean 去掉 ANSI 转义序列（颜色、光标控制）与其余控制字符（制表符保留），把无效的 UTF-8 换成 U+FFFD，
// 并按 MaxLineBytes 在字符边界上截断。日志里有外部来的数据（域名、错误原文），页面一律按纯文本显示，
// 这里再保证它是干净的一行：面板启动核心时带了 --disable-color，换上的核心或第三方输出仍可能带颜色码。
func Clean(s string) string {
	if isClean(s) {
		return s
	}
	s = strings.ToValidUTF8(s, "�")
	var b strings.Builder
	b.Grow(min(len(s), MaxLineBytes))
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == 0x1b:
			i = skipEscape(s, i)
			continue
		case c == '\t' || (c >= 0x20 && c != 0x7f):
			_, size := utf8.DecodeRuneInString(s[i:])
			if b.Len()+size > MaxLineBytes {
				return b.String()
			}
			b.WriteString(s[i : i+size])
			i += size
			continue
		}
		i++ // 其余控制字符直接丢掉
	}
	return b.String()
}

func isClean(s string) bool {
	if len(s) > MaxLineBytes || !utf8.ValidString(s) {
		return false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; (c < 0x20 && c != '\t') || c == 0x7f {
			return false
		}
	}
	return true
}

// skipEscape 返回从 s[i]（ESC）开始的转义序列之后的位置：CSI（ESC [ 参数 终止字节）、OSC（ESC ] … BEL 或 ESC \），
// 其余按两个字节的序列处理。没有结束的序列吞掉到行尾。
func skipEscape(s string, i int) int {
	if i+1 >= len(s) {
		return len(s)
	}
	switch s[i+1] {
	case '[':
		for j := i + 2; j < len(s); j++ {
			if s[j] >= 0x40 && s[j] <= 0x7e {
				return j + 1
			}
		}
		return len(s)
	case ']':
		for j := i + 2; j < len(s); j++ {
			if s[j] == 0x07 {
				return j + 1
			}
			if s[j] == 0x1b && j+1 < len(s) && s[j+1] == '\\' {
				return j + 2
			}
		}
		return len(s)
	}
	return i + 2
}
