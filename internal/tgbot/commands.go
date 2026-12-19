package tgbot

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/KnifelfStudio/cantabox/internal/sysinfo"
	"github.com/KnifelfStudio/cantabox/internal/telegram"
	"github.com/KnifelfStudio/cantabox/internal/user"
)

// 命令的解析与回复。回复是纯文本（不设 parse_mode），用户名等外部数据原样放进去；只用到用户的名称、启用、状态、用量、
// 配额、到期与重置日，凭据、订阅令牌、分享链接、面板路径与任何设置都不会出现在回复里。

const (
	// maxIncoming 是愿意处理的消息长度（字节）：最长的合法命令是 /disable 加 64 个字的用户名，远不到它。
	maxIncoming = 512
	// listBudget 是列表类回复的长度预算（UTF-16 码元），给截断提示留出余量，整条不超过 telegram.MaxText。
	listBudget = telegram.MaxText - 200
)

const helpText = `cantabox 面板的 Telegram Bot。命令：

/status 服务器与 sing-box 状态
/core sing-box 核心状态
/users 用户列表
/traffic 所有用户本周期的流量
/traffic 用户名 单个用户的流量与到期
/disable 用户名 停用用户（需要确认）
/enable 用户名 启用用户（需要确认）
/confirm 确认码 确认上一步的操作
/help 显示这条说明`

const unknownText = "没有这个命令。发送 /help 查看可用的命令。"

// bot 处理白名单里的人发来的文字，返回回复（空串表示不回复）。只在 Run 的协程里用，不加锁。
type bot struct {
	users  Users
	system System
	core   Core
	now    func() time.Time
	loc    *time.Location
	code   func() string
	log    *slog.Logger

	limit    limiter
	confirms confirms
}

func (b *bot) handle(ctx context.Context, chat int64, text string) string {
	now := b.now()
	if !b.limit.allow(chat, now) {
		return ""
	}
	if len(text) > maxIncoming {
		return "消息太长了。发送 /help 查看可用的命令。"
	}
	cmd, arg, ok := parse(text)
	if !ok {
		return "发送 /help 查看可用的命令。"
	}
	switch cmd {
	case "start", "help":
		return helpText
	case "status":
		return b.status(ctx)
	case "core":
		return b.coreText(ctx)
	case "users":
		return b.userList(ctx)
	case "traffic":
		if arg == "" {
			return b.trafficList(ctx)
		}
		return b.trafficOf(ctx, arg)
	case "disable", "enable":
		return b.request(ctx, chat, cmd == "enable", arg, now)
	case "confirm":
		return b.confirm(ctx, chat, arg, now)
	}
	return unknownText
}

// parse 把 "/cmd@botname 参数" 拆成小写的命令名与去掉首尾空白的参数（参数里的空白保留：用户名可以带空格）。
// @ 后缀不核对是哪个机器人：只处理私聊，私聊里的命令总是发给这个 Bot 的。不是 / 开头的返回 ok 为假。
// 命令名不合规（如 "/" 或带了奇怪字符）返回空命令名，按未知命令处理。
func parse(text string) (cmd, arg string, ok bool) {
	text = strings.TrimSpace(text)
	if !strings.HasPrefix(text, "/") {
		return "", "", false
	}
	head := text
	if i := strings.IndexFunc(text, unicode.IsSpace); i >= 0 {
		head, arg = text[:i], strings.TrimSpace(text[i:])
	}
	name, _, _ := strings.Cut(head[1:], "@")
	name = strings.ToLower(name)
	if name == "" || len(name) > 32 || strings.ContainsFunc(name, func(r rune) bool { return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_') }) {
		return "", arg, true
	}
	return name, arg, true
}

// validName 与 user 包对名称的规则一致（1–64 个字），另外不许控制字符：不合规的根本不可能是哪个用户的名字。
func validName(s string) bool {
	n := utf8.RuneCountInString(s)
	return n >= 1 && n <= 64 && utf8.ValidString(s) && !strings.ContainsFunc(s, unicode.IsControl)
}

func (b *bot) status(ctx context.Context) string {
	var sb strings.Builder
	sb.WriteString("服务器\n")
	snap, err := b.system.Snapshot()
	switch {
	case errors.Is(err, sysinfo.ErrNotReady):
		sb.WriteString("面板刚启动，还在采集第一轮数据，稍后再试。\n")
	case err != nil:
		sb.WriteString("读取失败，原因见面板日志。\n")
	default:
		bad := func(m sysinfo.Metric) bool { return slices.Contains(snap.Unavailable, m) }
		line := func(label string, m sysinfo.Metric, value string) {
			if bad(m) {
				value = "读取失败"
			}
			fmt.Fprintf(&sb, "%s：%s\n", label, value)
		}
		line("CPU", sysinfo.MetricCPU, fmt.Sprintf("%.0f%%", snap.CPUPercent))
		line("内存", sysinfo.MetricMemory, usage(snap.Memory))
		line("磁盘", sysinfo.MetricDisk, usage(snap.Disk))
		line("网络", sysinfo.MetricNetwork, fmt.Sprintf("↓ %s/s  ↑ %s/s", formatBytes(int64(snap.RxRate)), formatBytes(int64(snap.TxRate))))
		line("开机", sysinfo.MetricUptime, formatDuration(snap.Uptime))
	}
	st := b.core.Status(ctx)
	fmt.Fprintf(&sb, "\nsing-box：%s", coreState(st.State))
	if st.Version != "" {
		sb.WriteString(" " + st.Version)
	}
	if st.State == "running" {
		sb.WriteString("，已运行 " + formatDuration(st.Uptime))
	}
	return sb.String()
}

func (b *bot) coreText(ctx context.Context) string {
	st := b.core.Status(ctx)
	var sb strings.Builder
	fmt.Fprintf(&sb, "sing-box：%s\n", coreState(st.State))
	if st.Version != "" {
		fmt.Fprintf(&sb, "版本：%s\n", st.Version)
		stats := "可用"
		if !st.Stats {
			stats = "不可用（核心没有 with_v2ray_api）"
		}
		fmt.Fprintf(&sb, "流量统计：%s\n", stats)
	}
	if st.State == "running" {
		fmt.Fprintf(&sb, "已运行：%s\n", formatDuration(st.Uptime))
	}
	if st.Restarts > 0 {
		fmt.Fprintf(&sb, "自动重启：%d 次\n", st.Restarts)
	}
	if st.LastError != "" {
		fmt.Fprintf(&sb, "最近的错误：%s\n", telegram.Clip(st.LastError, 300))
	}
	if st.State == "failed" {
		sb.WriteString("\n核心反复崩溃后已停止自动重启，请到面板首页查看日志后手动启动。")
	}
	return strings.TrimRight(sb.String(), "\n")
}

// coreState 是核心状态（core.State 的取值）的说法。
func coreState(s string) string {
	switch s {
	case "running":
		return "运行中"
	case "starting":
		return "启动中"
	case "stopped":
		return "已停止"
	case "failed":
		return "已失败"
	case "not_installed":
		return "未安装"
	}
	return s
}

func userState(s user.State) string {
	switch s {
	case user.StateActive:
		return "正常"
	case user.StateExpiring:
		return "即将到期"
	case user.StateExhausted:
		return "流量用尽"
	case user.StateExpired:
		return "已到期"
	case user.StateDisabled:
		return "已停用"
	}
	return string(s)
}

// list 把每个用户一行拼起来，超出预算时截断并说明还有几个没列出。
func list(title string, users []user.User, line func(user.User) string) string {
	if len(users) == 0 {
		return "还没有用户。"
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "%s（%d）\n", title, len(users))
	for i, u := range users {
		l := line(u) + "\n"
		if utf16Len(sb.String())+utf16Len(l) > listBudget {
			fmt.Fprintf(&sb, "……还有 %d 个用户没有列出，发送 /traffic 用户名 查看单个用户。", len(users)-i)
			return sb.String()
		}
		sb.WriteString(l)
	}
	return strings.TrimRight(sb.String(), "\n")
}

func (b *bot) userList(ctx context.Context) string {
	users, err := b.users.List(ctx)
	if err != nil {
		return b.failed("list users", err)
	}
	return list("用户", users, func(u user.User) string { return u.Name + "：" + userState(u.State) })
}

func (b *bot) trafficList(ctx context.Context) string {
	users, err := b.users.List(ctx)
	if err != nil {
		return b.failed("list users", err)
	}
	return list("本周期流量", users, func(u user.User) string {
		return fmt.Sprintf("%s：%s（%s）", u.Name, usedOf(u), userState(u.State))
	})
}

func (b *bot) trafficOf(ctx context.Context, name string) string {
	u, reply := b.find(ctx, name)
	if reply != "" {
		return reply
	}
	expires := "永不过期"
	if u.ExpiresAt != nil {
		expires = u.ExpiresAt.In(b.loc).Format("2006-01-02 15:04")
		if left := u.ExpiresAt.Sub(b.now()); left > 0 {
			expires += "（还剩 " + formatDuration(left) + "）"
		}
	}
	reset := "不重置"
	if u.ResetDay > 0 {
		reset = fmt.Sprintf("每月 %d 日", u.ResetDay)
	}
	return fmt.Sprintf("用户「%s」\n状态：%s\n本周期已用：%s\n到期：%s\n流量重置：%s", u.Name, userState(u.State), usedOf(u), expires, reset)
}

func usedOf(u user.User) string {
	if u.QuotaBytes <= 0 {
		return formatBytes(u.Used) + " / 不限"
	}
	return fmt.Sprintf("%s / %s，%.0f%%", formatBytes(u.Used), formatBytes(u.QuotaBytes), float64(u.Used)/float64(u.QuotaBytes)*100)
}

// find 按名称精确查找用户（与库里的唯一约束一样区分大小写）。找不到或名称不合规时 reply 是给人看的说明。
func (b *bot) find(ctx context.Context, name string) (user.User, string) {
	if !validName(name) {
		return user.User{}, "用户名应为 1–64 个字。"
	}
	users, err := b.users.List(ctx)
	if err != nil {
		return user.User{}, b.failed("list users", err)
	}
	for _, u := range users {
		if u.Name == name {
			return u, ""
		}
	}
	return user.User{}, fmt.Sprintf("没有名为「%s」的用户（区分大小写）。发送 /users 查看全部用户。", name)
}

// request 登记一个待确认的启停，回复确认码。已经是目标状态的不登记。
func (b *bot) request(ctx context.Context, chat int64, enable bool, name string, now time.Time) string {
	verb, cmd := "停用", "disable"
	if enable {
		verb, cmd = "启用", "enable"
	}
	if name == "" {
		return fmt.Sprintf("用法：/%s 用户名", cmd)
	}
	u, reply := b.find(ctx, name)
	if reply != "" {
		return reply
	}
	if u.Enabled == enable {
		return fmt.Sprintf("用户「%s」已经是%s状态。", u.Name, verb)
	}
	code := b.code()
	b.confirms.open(chat, pending{code: code, enable: enable, userID: u.ID, name: u.Name, expires: now.Add(confirmTTL)})
	effect := "他的连接会断开，订阅地址将返回 404。"
	if enable {
		effect = "被自动暂停（流量用尽、到期）的用户启用后仍是暂停的，到条件解除才恢复。"
	}
	return fmt.Sprintf("将%s用户「%s」。%s\n\n30 秒内发送 /confirm %s 确认。", verb, u.Name, effect, code)
}

func (b *bot) confirm(ctx context.Context, chat int64, code string, now time.Time) string {
	if code == "" {
		return "用法：/confirm 确认码"
	}
	p, res := b.confirms.take(chat, code, now)
	switch res {
	case noPending:
		return "没有待确认的操作。"
	case expired:
		return "确认码已过期，操作已取消。请重新发送命令。"
	case wrongCode:
		return "确认码不对，操作已取消。请重新发送命令。"
	}
	verb := "停用"
	if p.enable {
		verb = "启用"
	}
	// 与网页同一条路径：同一事务里改库并应用到 sing-box，失败（含 sing-box 拒绝新配置、没能按它运行）整个回滚。
	u, err := b.users.SetEnabled(ctx, p.userID, p.enable)
	switch {
	case errors.Is(err, user.ErrNotFound):
		return fmt.Sprintf("用户「%s」已经不存在了。", p.name)
	case err != nil:
		b.log.Warn("telegram bot: set user enabled", "user_id", p.userID, "enabled", p.enable, "err", err)
		return fmt.Sprintf("没能%s用户「%s」，没有做任何改动。原因见面板日志（sing-box 拒绝了新配置、核心没能按它运行等）。", verb, p.name)
	}
	return fmt.Sprintf("已%s用户「%s」，当前状态：%s。", verb, u.Name, userState(u.State))
}

// failed 记日志并给一个不带内部细节的回复：错误原文可能有路径、SQL 之类，留在日志里。
func (b *bot) failed(op string, err error) string {
	b.log.Warn("telegram bot: "+op, "err", err)
	return "操作失败，没有做任何改动。原因见面板日志。"
}

func usage(u sysinfo.Usage) string {
	if u.Total == 0 {
		return formatBytes(int64(u.Used))
	}
	return fmt.Sprintf("%s / %s，%.0f%%", formatBytes(int64(u.Used)), formatBytes(int64(u.Total)), float64(u.Used)/float64(u.Total)*100)
}

// formatBytes 与前端的 formatBytes 一致："512 MB"、"5 GB"、"1.5 TB"（1024 进位）。
func formatBytes(n int64) string {
	units := []string{"B", "KB", "MB", "GB", "TB"}
	v, i := float64(max(n, 0)), 0
	for v >= 1024 && i < len(units)-1 {
		v /= 1024
		i++
	}
	if v == float64(int64(v)) {
		return fmt.Sprintf("%d %s", int64(v), units[i])
	}
	return fmt.Sprintf("%.1f %s", v, units[i])
}

// formatDuration 与前端的 formatDuration 一致：最粗的两级非零单位，如 "3 天 4 小时"、"5 分 12 秒"。
func formatDuration(d time.Duration) string {
	rest := max(int64(d/time.Second), 0)
	var parts []string
	for _, u := range []struct {
		size  int64
		label string
	}{{86400, "天"}, {3600, "小时"}, {60, "分"}, {1, "秒"}} {
		if n := rest / u.size; n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, u.label))
			rest -= n * u.size
		}
		if len(parts) == 2 {
			break
		}
	}
	if len(parts) == 0 {
		return "0 秒"
	}
	return strings.Join(parts, " ")
}

func utf16Len(s string) int {
	n := 0
	for _, r := range s {
		n += utf16.RuneLen(r)
	}
	return n
}
