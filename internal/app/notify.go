package app

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/cert"
	"github.com/KnifelfStudio/cantabox/internal/health"
	"github.com/KnifelfStudio/cantabox/internal/notify"
	"github.com/KnifelfStudio/cantabox/internal/secret"
	"github.com/KnifelfStudio/cantabox/internal/store"
	"github.com/KnifelfStudio/cantabox/internal/sysinfo"
	"github.com/KnifelfStudio/cantabox/internal/user"
)

// 通知（4.4）的事件源都接在这里：notify 只认识事件与通道，各模块只给出很小的回调（core 的 OnExit、cert 的 Alert、
// user 的 OnSuspend、backup 的 OnFailure），互不认识。回调都在各模块自己的协程里同步调用，Emit 只入队、立即返回。

// newNotifier 组装通知模块：设置与到期提醒的记录在 settings 表里，通道凭据用主密钥加密（与 DNS 凭据同一个 Box）；
// 资源占用读 sysinfo 的缓存，到期提醒读证书与用户。telegramAPI 非空时替换 Bot API 的基址（只用于本机联调，见 config）。
func newNotifier(db *store.DB, box *secret.Box, sampler *sysinfo.Sampler, telegramAPI string, log *slog.Logger) (*notify.Service, error) {
	channels := notify.Channels()
	if telegramAPI != "" {
		for i, c := range channels {
			if c.ID == notify.TelegramID {
				channels[i] = notify.TelegramSpec(telegramAPI)
			}
		}
		log.Warn("the Telegram Bot API is overridden for local testing", "api", telegramAPI)
	}
	svc, err := notify.NewService(notify.Config{
		Store: store.NewNotify(db), Secrets: box, Channels: channels, Usage: resourceUsage(sampler), Deadlines: expiryDeadlines(db), Log: log,
	})
	if err != nil {
		return nil, fmt.Errorf("notifications: %w", err)
	}
	return svc, nil
}

// resourceUsage 把服务器状态的缓存快照换成占用百分比；读不出来的一项（快照的 Unavailable、总量为零）不给。
func resourceUsage(s *sysinfo.Sampler) func() map[notify.Kind]float64 {
	return func() map[notify.Kind]float64 {
		snap, err := s.Snapshot()
		if err != nil {
			return nil
		}
		out := map[notify.Kind]float64{}
		if !slices.Contains(snap.Unavailable, sysinfo.MetricCPU) {
			out[notify.KindCPU] = snap.CPUPercent
		}
		percent := func(k notify.Kind, m sysinfo.Metric, u sysinfo.Usage) {
			if !slices.Contains(snap.Unavailable, m) && u.Total > 0 {
				out[k] = float64(u.Used) / float64(u.Total) * 100
			}
		}
		percent(notify.KindMemory, sysinfo.MetricMemory, snap.Memory)
		percent(notify.KindDisk, sysinfo.MetricDisk, snap.Disk)
		return out
	}
}

// expiryDeadlines 列出要做到期提醒的对象：已签发的证书（含上传的），有到期日、启用且还没到期的用户
// （已到期的由配额判定暂停，经"用户被暂停"报告）。
func expiryDeadlines(db *store.DB) func(context.Context) ([]notify.Deadline, error) {
	return func(ctx context.Context) ([]notify.Deadline, error) {
		certs, err := store.NewCerts(db).List(ctx)
		if err != nil {
			return nil, err
		}
		users, err := store.NewUsers(db).List(ctx)
		if err != nil {
			return nil, err
		}
		var out []notify.Deadline
		for _, c := range certs {
			if c.Status == cert.StatusIssued && !c.NotAfter.IsZero() {
				out = append(out, notify.Deadline{Kind: notify.KindCertExpiring, ID: strconv.FormatInt(c.ID, 10), Name: "证书 " + c.Domain, At: c.NotAfter})
			}
		}
		now := time.Now()
		for _, u := range users {
			if u.Enabled && u.ExpiresAt != nil && u.ExpiresAt.After(now) {
				out = append(out, notify.Deadline{Kind: notify.KindUserExpiring, ID: strconv.FormatInt(u.ID, 10), Name: "用户 " + u.Name, At: *u.ExpiresAt})
			}
		}
		return out, nil
	}
}

func localTime(t time.Time) string { return t.Local().Format("2006-01-02 15:04") }

// coreExited 接 core 的 Supervisor.OnExit：每次意外退出都报（同一 Key，靠冷却合并）；放弃重启用另一个 Key，不被前者的冷却挡住。
func coreExited(n *notify.Service) func(reason string, gaveUp bool) {
	return func(reason string, gaveUp bool) {
		if gaveUp {
			n.Emit(notify.Event{Kind: notify.KindCore, Key: "core.failed", Severity: notify.SeverityCritical, Title: "sing-box 反复崩溃，已停止自动重启",
				Body: reason + "\n\n代理已中断。请到首页查看核心日志，处理后手动启动。"})
			return
		}
		n.Emit(notify.Event{Kind: notify.KindCore, Key: "core.crash", Severity: notify.SeverityWarning, Title: "sing-box 意外退出，正在自动重启", Body: reason})
	}
}

// coreStartFailed 报告面板启动时核心没能起来：这时没有人在看页面（多半是服务器重启之后）。
func coreStartFailed(n *notify.Service, err error) {
	n.Emit(notify.Event{Kind: notify.KindCore, Key: "core.start_failed", Severity: notify.SeverityCritical, Title: "面板启动时 sing-box 没能运行",
		Body: err.Error() + "\n\n请到首页查看核心状态与日志。"})
}

// certAlert 接 cert 的 Alert（3.6）：签发或续签失败（原因变了才再报）与失败之后的恢复，同一域名一个 Key。
func certAlert(n *notify.Service) func(c cert.Cert, failed bool) {
	return func(c cert.Cert, failed bool) {
		ev := notify.Event{Kind: notify.KindCertFailed, Key: "cert.renew_failed:" + c.Domain, Severity: notify.SeverityWarning}
		switch {
		case !failed:
			ev.Recovered, ev.Title = true, "证书签发已恢复"
			ev.Body = fmt.Sprintf("%s 的证书已签发，有效期到 %s。", c.Domain, localTime(c.NotAfter))
		case c.Status == cert.StatusIssued:
			ev.Title = "证书续签失败"
			ev.Body = fmt.Sprintf("%s：%s\n\n旧证书仍可用（%s 到期），certmagic 会继续重试。一直失败的话请检查验证方式、DNS 凭据与端口转发。", c.Domain, c.LastError, localTime(c.NotAfter))
		default:
			ev.Severity, ev.Title = notify.SeverityCritical, "证书签发失败"
			ev.Body = fmt.Sprintf("%s：%s\n\n这个域名还没有可用的证书，certmagic 会按退避继续重试。", c.Domain, c.LastError)
		}
		n.Emit(ev)
	}
}

// suspensionAlerts 接 user 的 OnSuspend：配额判定自动暂停（超额、到期）与恢复，同一用户一个 Key。
func suspensionAlerts(n *notify.Service) func([]user.SuspensionChange) {
	return func(changes []user.SuspensionChange) {
		for _, c := range changes {
			ev := notify.Event{Kind: notify.KindUserSuspended, Key: "user.suspended:" + strconv.FormatInt(c.UserID, 10), Severity: notify.SeverityWarning}
			switch c.To {
			case user.SuspendedQuota:
				ev.Title, ev.Body = "用户流量用尽，已暂停", fmt.Sprintf("用户 %s 本周期的流量已用完，已自动暂停；到重置日或调高配额后自动恢复。", c.Name)
			case user.SuspendedExpired:
				ev.Title, ev.Body = "用户已到期，已暂停", fmt.Sprintf("用户 %s 已到期，已自动暂停；续期后自动恢复。", c.Name)
			default:
				ev.Recovered, ev.Title, ev.Body = true, "用户已恢复", fmt.Sprintf("用户 %s 已自动恢复。", c.Name)
				if c.From == user.SuspendedQuota {
					ev.Body = fmt.Sprintf("用户 %s 已自动恢复（新的流量周期开始）。", c.Name)
				}
			}
			n.Emit(ev)
		}
	}
}

// backupFailed 接 backup 的 SchedulerConfig.OnFailure：每次失败都报，靠冷却合并。错误里没有凭据（见 backup 的目标）。
func backupFailed(n *notify.Service) func(error) {
	return func(err error) {
		n.Emit(notify.Event{Kind: notify.KindBackupFailed, Key: "backup.failed", Severity: notify.SeverityWarning, Title: "定时备份失败", Body: err.Error()})
	}
}

// inboundAlert 接 health 的 OnChange（6.3）：入站端口连续检查失败的告警与之后的恢复，同一入站一个 Key。
// 健康检查自己已经数过连续次数，所以这里每个变化都直接报；重复与冷却由通知模块的 Key 管。
func inboundAlert(n *notify.Service) func(health.Change) {
	return func(c health.Change) {
		ev := notify.Event{Kind: notify.KindInboundDown, Key: "inbound.unreachable:" + strconv.FormatInt(c.ID, 10), Severity: notify.SeverityCritical}
		what := fmt.Sprintf("入站「%s」（%s，%s 端口 %d）", c.Name, c.Protocol, strings.ToUpper(c.Network), c.Port)
		if c.Recovered {
			ev.Recovered, ev.Title = true, "入站端口已恢复"
			ev.Body = what + "已经在监听了。"
		} else {
			ev.Title = "入站端口没有在监听"
			ev.Body = fmt.Sprintf("%s连续 %d 次检查都不可用：\n%s\n\n客户端现在连不上这个入站。注意这只是本机检查，防火墙与云厂商安全组是否放行要从外部验证。", what, c.Failures, c.Detail)
		}
		n.Emit(ev)
	}
}
