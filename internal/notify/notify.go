// Package notify 把值得管理员知道的事（资源超标、核心崩溃、证书与用户到期、备份失败）发到通知通道（先有 Telegram）。
//
// 它只认识"事件"与"通道"：各模块经 app 里的适配（app 是唯一认识所有模块的地方）把事件交给 Service.Emit，
// Emit 只入队、立即返回，去重、冷却与发送都在 Run 的协程里，所以发送慢或失败拖不住调用方
// （核心的监督协程、证书事件的消费协程、配额判定）。资源占用与到期提醒由 Run 自己定期经小接口读取。
package notify

import (
	"slices"
	"time"
)

// Kind 是事件类型：开关、阈值都按它设置。
type Kind string

const (
	KindCPU           Kind = "resource.cpu"
	KindMemory        Kind = "resource.memory"
	KindDisk          Kind = "resource.disk"
	KindCore          Kind = "core.crash"
	KindInboundDown   Kind = "inbound.unreachable"
	KindCertFailed    Kind = "cert.renew_failed"
	KindCertExpiring  Kind = "cert.expiring"
	KindUserExpiring  Kind = "user.expiring"
	KindUserSuspended Kind = "user.suspended"
	KindBackupFailed  Kind = "backup.failed"
)

// Threshold 描述一类事件的阈值，前端据此渲染输入框。
type Threshold struct {
	Label    string
	Unit     string
	Min, Max int
	Default  []int
	// Multi 表示可以填几个（如证书提前 14、7、3 天各提醒一次），最多 maxThresholds 个。
	Multi bool
}

// KindSpec 是一类事件的声明。前端按 Kinds() 渲染开关与阈值，新增事件类型不用改前端。
type KindSpec struct {
	ID          Kind
	Name        string
	Description string
	Threshold   *Threshold // nil 表示没有阈值
}

var (
	percent = func(def int) *Threshold {
		return &Threshold{Label: "阈值", Unit: "%", Min: 1, Max: 100, Default: []int{def}}
	}
	daysLeft = func(def ...int) *Threshold {
		return &Threshold{Label: "提前天数", Unit: "天", Min: 1, Max: 365, Default: def, Multi: true}
	}
)

var kinds = []KindSpec{
	{KindCPU, "CPU 占用过高", "持续 1 分钟以上不低于阈值时告警，回落到阈值以下 10 个百分点并持续 1 分钟后恢复", percent(90)},
	{KindMemory, "内存占用过高", "规则同 CPU", percent(90)},
	{KindDisk, "磁盘空间不足", "数据目录所在磁盘的占用，规则同 CPU", percent(90)},
	{KindCore, "sing-box 崩溃", "核心意外退出、自动重启，或反复崩溃后放弃重启（转为 failed），以及面板启动时核心起不来", nil},
	{KindInboundDown, "入站端口无法连通", "sing-box 在运行，但某个入站的端口连续 3 次检查（约 1.5 分钟）都没被它监听（没监听，或被别的程序占了），恢复时报一次。只检查本机，防火墙与云安全组要从外部验证", nil},
	{KindCertFailed, "证书签发或续签失败", "同一个失败原因只报一次（certmagic 会按退避反复重试），恢复时报一次", nil},
	{KindCertExpiring, "证书将到期", "剩余天数越过每个提前天数时各提醒一次，过期时再提醒一次；续签后重新计算", daysLeft(14, 7, 3)},
	{KindUserExpiring, "用户将到期", "规则同证书将到期；到期后的暂停另由「用户被暂停」报告", daysLeft(3)},
	{KindUserSuspended, "用户被暂停", "流量用尽或到期被自动暂停，以及之后自动恢复（如重置日）", nil},
	{KindBackupFailed, "定时备份失败", "每次失败都报，靠冷却时间合并", nil},
}

// Kinds 返回全部事件类型，顺序即前端的展示顺序。
func Kinds() []KindSpec { return slices.Clone(kinds) }

func kindSpec(k Kind) (KindSpec, bool) {
	i := slices.IndexFunc(kinds, func(s KindSpec) bool { return s.ID == k })
	if i < 0 {
		return KindSpec{}, false
	}
	return kinds[i], true
}

// Severity 决定消息的前缀。
type Severity string

const (
	SeverityWarning  Severity = "warning"
	SeverityCritical Severity = "critical"
)

// Event 是交给 Emit 的一件事。
type Event struct {
	Kind Kind
	// Key 标识"同一件事"，去重与冷却按它算，如 cert.renew_failed:example.com、resource.cpu；空串取 Kind。
	Key      string
	Severity Severity
	Title    string // 一行
	// Body 是详情，可以多行。里面的域名、用户名、错误原文是外部数据：通道一律按纯文本发送，不解析任何标记。
	Body string
	// Recovered 是恢复通知：只在同一个 Key 发出过告警之后才发，发了就清掉它的冷却，下一次出事立即能再告警。
	Recovered bool
	At        time.Time // 零值取 Emit 的时刻

	tries   int       // 已经发送失败的次数，见 Service.flush
	retryAt time.Time // 下次重试的时刻
}

func (e Event) key() string {
	if e.Key == "" {
		return string(e.Kind)
	}
	return e.Key
}

// Message 是交给通道的一条消息，已排好版的纯文本。
type Message struct {
	Title string
	Body  string
}

// Deadline 是一个有到期时间的对象（证书、用户），供"将到期"提醒。
type Deadline struct {
	Kind Kind   // KindCertExpiring 或 KindUserExpiring
	ID   string // 在同一类里唯一且稳定，如证书 id；记录"提醒到哪一级"时用
	Name string // 给人看的，如"证书 example.com"
	At   time.Time
}
