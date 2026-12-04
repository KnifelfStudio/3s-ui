package notify

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"unicode"
)

// 通道用注册表组织（同 DNS 提供商与备份目标）：每种一个文件（telegram.go），在 init 里调 registerChannel 声明自己，
// 新增邮件、Webhook 只需加一个文件；前端按字段定义渲染表单，不用改。注册表只在启动时由 init 写入，之后只读；
// Service 经 Config.Channels 注入，测试可以换成假的。

// Channel 是一个通知通道。Send 要在 ctx 结束前返回；错误信息里不能有凭据（会显示在设置页、写进日志）。
type Channel interface {
	Send(ctx context.Context, m Message) error
}

// Field 描述通道的一项配置，前端据此渲染表单。
type Field struct {
	ID    string
	Label string
	// Secret 的值只写不读：加密后存库，绝不经 API 返回；保存时留空表示保持原值。其余字段照常回显，留空就是清空。
	Secret   bool
	Required bool
	Hint     string // 输入框的占位示例
}

// ChannelSpec 是一种通道的声明。
type ChannelSpec struct {
	ID     string
	Name   string
	Help   string // 一两句说明凭据从哪里来，显示在表单上方
	Fields []Field
	// New 用（已通过 merge 的）字段值建出通道，只检查格式，不联网：凭据对不对在测试消息或第一次告警时才知道。
	// 格式不对返回 *InputError，信息里不含字段的值。
	New func(values map[string]string) (Channel, error)
}

var channelRegistry []ChannelSpec

// registerChannel 供各通道文件的 init 调用。声明写错是编程错误，直接 panic，让测试与启动立刻暴露。
func registerChannel(s ChannelSpec) {
	if s.ID == "" || s.Name == "" || s.New == nil || len(s.Fields) == 0 {
		panic("notify: incomplete channel spec " + s.ID)
	}
	for _, f := range s.Fields {
		if f.ID == "" || f.Label == "" {
			panic("notify: channel " + s.ID + " has an invalid field")
		}
	}
	if slices.ContainsFunc(channelRegistry, func(o ChannelSpec) bool { return o.ID == s.ID }) {
		panic("notify: duplicate channel " + s.ID)
	}
	channelRegistry = append(channelRegistry, s)
	slices.SortFunc(channelRegistry, func(a, b ChannelSpec) int { return strings.Compare(a.ID, b.ID) })
}

// Channels 返回已注册的全部通道，按 id 排序。
func Channels() []ChannelSpec { return slices.Clone(channelRegistry) }

const maxFieldLen = 512

// merge 把提交的 in 与已保存的 old（通道换了就是空）合并成完整的字段值：秘密字段留空保持原值，其余以提交的为准。
// 值去首尾空白，不许含空白与控制字符（多半是粘贴带进来的换行；Token 会拼进 URL）。错误信息里不含字段的值。
func (s ChannelSpec) merge(old, in map[string]string) (map[string]string, error) {
	for id := range in {
		if !slices.ContainsFunc(s.Fields, func(f Field) bool { return f.ID == id }) {
			return nil, &InputError{Msg: fmt.Sprintf("unknown field %q for %s", id, s.Name)}
		}
	}
	out := make(map[string]string, len(s.Fields))
	for _, f := range s.Fields {
		v := strings.TrimSpace(in[f.ID])
		if v == "" && f.Secret {
			v = old[f.ID]
		}
		switch {
		case len(v) > maxFieldLen || strings.ContainsFunc(v, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }):
			return nil, &InputError{Msg: fmt.Sprintf("%s must be at most %d characters without spaces", f.ID, maxFieldLen)}
		case f.Required && v == "":
			return nil, &InputError{Msg: f.ID + " is required"}
		}
		if v != "" {
			out[f.ID] = v
		}
	}
	return out, nil
}

// split 把字段值分成回显的普通字段与加密保存的秘密字段。
func (s ChannelSpec) split(values map[string]string) (config, secrets map[string]string) {
	config, secrets = map[string]string{}, map[string]string{}
	for _, f := range s.Fields {
		if v, ok := values[f.ID]; ok {
			if f.Secret {
				secrets[f.ID] = v
			} else {
				config[f.ID] = v
			}
		}
	}
	return config, secrets
}
