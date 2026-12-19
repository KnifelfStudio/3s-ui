// Package app 负责依赖组装与启动/关闭，是唯一知道所有模块的地方。
package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/auth"
	"github.com/KnifelfStudio/cantabox/internal/backup"
	"github.com/KnifelfStudio/cantabox/internal/config"
	"github.com/KnifelfStudio/cantabox/internal/conns"
	"github.com/KnifelfStudio/cantabox/internal/core"
	"github.com/KnifelfStudio/cantabox/internal/diag"
	"github.com/KnifelfStudio/cantabox/internal/httpapi"
	"github.com/KnifelfStudio/cantabox/internal/logbuf"
	"github.com/KnifelfStudio/cantabox/internal/portfwd"
	"github.com/KnifelfStudio/cantabox/internal/route"
	"github.com/KnifelfStudio/cantabox/internal/rules"
	"github.com/KnifelfStudio/cantabox/internal/secret"
	"github.com/KnifelfStudio/cantabox/internal/selfupdate"
	"github.com/KnifelfStudio/cantabox/internal/store"
	"github.com/KnifelfStudio/cantabox/internal/sysinfo"
	"github.com/KnifelfStudio/cantabox/internal/turnstile"
	"github.com/KnifelfStudio/cantabox/web"
)

const (
	shutdownTimeout = 5 * time.Second
	// 配额与到期的判定间隔。
	enforceEvery = 15 * time.Second
	// 核心的停止先给它优雅退出的机会（Supervisor 的宽限期约 3 秒），再强杀，所以比 HTTP 的关闭时间留得宽松。
	coreStopTimeout = 10 * time.Second
)

// Build 是 main 交给 Run 的、关于这个二进制本身的信息。
type Build struct {
	Version string // 链接时注入的版本号，开发构建是 dev
	Deploy  selfupdate.Deploy
	// Attempt 非 nil：这次启动是一次面板更新（selfupdate.Launch 认出的），开始服务后确认它。
	Attempt *selfupdate.Attempt
}

// Run 启动面板并阻塞，直到 ctx 取消（优雅关闭）或服务出错。导入的备份就绪、或面板换上了新版本之后，它也会优雅地停下，返回 ErrRestart。
// level 是 log 的最低级别（构造 log 的 handler 时用的那个）：日志页的设置在运行时改它。
func Run(ctx context.Context, cfg config.Config, log *slog.Logger, level *slog.LevelVar, build Build) error {
	// 面板日志同时进日志页的缓冲区；在最前面接上，之后的每一条（含恢复备份、建表）都在里面。
	panelLogs := logbuf.NewRing(logLines, logStreams)
	log = slog.New(logbuf.NewHandler(log.Handler(), panelLogs, level))
	coreLogs := logbuf.NewRing(logLines, logStreams)
	// 两个缓冲区上的日志流在 HTTP 关闭之前结束（见下面的 Shutdown），否则 Shutdown 要等这些长连接到超时。
	defer panelLogs.Close()
	defer coreLogs.Close()
	// 先于打开数据库：有待恢复的备份（面板里导入后重启、或命令行 restore 之后）就在这里换上，之后的一切都从恢复后的数据开始。
	if restored, err := backup.ApplyPending(cfg.DataDir); err != nil {
		return fmt.Errorf("apply restored backup: %w", err)
	} else if restored {
		log.Info("restored data from backup")
	}
	// 导入备份成功后由备份模块调用 restart（面板更新、设置页的「重启面板」也是）：走与收到 SIGTERM 相同的优雅关闭，只是最后返回 ErrRestart。
	ctx, cancelRun := context.WithCancelCause(ctx)
	defer cancelRun(nil)
	restart := func() { cancelRun(ErrRestart) }

	db, err := openStore(ctx, cfg, log)
	if err != nil {
		return err
	}
	defer func() {
		if err := db.Close(); err != nil {
			log.Error("close database", "err", err)
		}
	}()

	settings := store.NewSettings(db)
	authSvc := newAuthService(db, log)
	panelPath, err := bootstrap(ctx, settings, authSvc, log)
	if err != nil {
		return err
	}
	proxyProtocol := cfg.ProxyProtocol // 只来自环境变量或命令行：开错了改环境变量重启即可恢复
	// 面板端口取保存的设置（重启后生效，所以这里就是本次要用的），-listen / PANEL_LISTEN 显式指定时以它为准。
	listenAddr, panelPort, portLocked, err := panelListen(ctx, settings, cfg.Listen)
	if err != nil {
		return err
	}
	certPort, err := certHTTPPort(ctx, db)
	if err != nil {
		return err
	}
	// 统计端口避开面板与证书验证的端口，并要在核心第一次生成配置之前确定。
	statsPort, err := ensureStatsPort(ctx, db, panelPort, certPort)
	if err != nil {
		return err
	}
	clashPort, err := ensureClashAPI(ctx, db, panelPort, certPort, statsPort)
	if err != nil {
		return err
	}
	box, err := newSecretBox(cfg.DataDir)
	if err != nil {
		return err
	}
	sampler, err := sysinfo.NewSampler(sysinfo.SamplerConfig{Source: sysinfo.HostSource{DataDir: cfg.DataDir}, Log: log})
	if err != nil {
		return fmt.Errorf("server metrics: %w", err)
	}
	// 通知先于一切事件源组装与启动：它的停止（defer 后进先出）排在核心停止与其他后台任务结束之后，
	// 关闭过程中最后的事件（如备份失败）还能在限时内发出去；它只读数据库，排在数据库关闭之前。
	notifier, err := newNotifier(db, box, sampler, cfg.TelegramAPI, log)
	if err != nil {
		return err
	}
	// 脱离 SIGTERM 的取消：它们只由各自的 defer 停止，次序才是上面写的那样（核心停了通知才停；采集器在核心之前补读）。
	notifyCtx, stopNotify := context.WithCancel(context.WithoutCancel(ctx))
	notifyDone := make(chan struct{})
	go func() { defer close(notifyDone); notifier.Run(notifyCtx) }()
	defer func() { stopNotify(); <-notifyDone }()
	if err := loadPanelLogLevel(ctx, db, level); err != nil {
		return err
	}
	// 规则集的本地缓存：订阅经订阅地址提供给客户端（理由见 rules.Cache），服务端的路由规则以 local 规则集直接引用其中的 srs。
	// 用绝对路径：它会写进 sing-box 的配置，而 sing-box 按自己的工作目录解析相对路径。
	ruleDir, err := filepath.Abs(filepath.Join(cfg.DataDir, "rules"))
	if err != nil {
		return fmt.Errorf("rule set cache: %w", err)
	}
	ruleCache := rules.Cache{Dir: ruleDir}
	// 在线连接的用户要从核心日志里认（Clash API 的连接不带用户，见 core.ConnUsers），所以它接在核心的每一行输出上。
	connUsers := core.NewConnUsers()
	coreMgr, err := newCoreManager(db, cfg, ruleCache, box, coreLogs, connUsers.Observe, coreExited(notifier), log)
	if err != nil {
		return err
	}
	// 在数据库关闭之前停掉核心（defer 后进先出）；放在这里而不是正常退出路径上，
	// 这样任何一条提前返回的出错路径也不会留下孤儿 sing-box。
	defer func() {
		stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), coreStopTimeout)
		defer cancel()
		if err := coreMgr.Stop(stopCtx); err != nil {
			log.Error("stop sing-box", "err", err)
		}
	}()
	coreVersions, err := core.NewVersions(core.VersionsConfig{Manager: coreMgr, Source: core.NewGitHub(), Log: log})
	if err != nil {
		return fmt.Errorf("core versions: %w", err)
	}
	// 纳管数据目录里已有的核心（Docker 入口脚本与安装脚本放的那个），在第一次生成配置、拉起核心之前。
	// 失败只记日志：核心照样从 <数据目录>/core/sing-box 启动，下一次换核心时再纳管。
	if err := coreVersions.Prepare(ctx); err != nil {
		log.Warn("adopt the existing sing-box into version management", "err", err)
	}
	portForwarder := portfwd.New()
	inboundSvc, err := newInboundService(db, coreMgr, portForwarder, []int{panelPort, statsPort, certPort, clashPort}, portLocked)
	if err != nil {
		return err
	}
	outboundSvc, routeRuleSvc, dnsSvc, err := newRouteServices(db, coreMgr, box, cfg.WarpAPI, log)
	if err != nil {
		return err
	}
	userSvc, err := newUserService(db, coreMgr, suspensionAlerts(notifier))
	if err != nil {
		return err
	}
	collector, trafficSvc, err := newTraffic(db, coreMgr, log)
	if err != nil {
		return err
	}
	panelHTTPS, err := newPanelHTTPS(db, log)
	if err != nil {
		return err
	}
	settingsSvc, err := newSettingsService(db, settingsRuntime{
		panelHTTPS: panelHTTPS, activePort: panelPort, portLocked: portLocked, reserved: []int{panelPort, statsPort, clashPort},
	})
	if err != nil {
		return err
	}
	shareSvc, err := newShareService(db, settingsSvc)
	if err != nil {
		return err
	}
	subRuleSvc, err := newSubRuleService(db)
	if err != nil {
		return err
	}
	ruleUpdater, err := rules.NewUpdater(rules.UpdaterConfig{
		Cache: ruleCache, Fetch: rules.NewHTTPFetcher(), Compile: coreMgr,
		Table: subRuleSvc, TableChanged: subRuleSvc.Changed(),
		Routes: routeRuleSvc, RoutesChanged: routeRuleSvc.Changed(), RouteSetsAdded: applyAfterRuleSets(db, coreMgr, log), Log: log,
	})
	if err != nil {
		return fmt.Errorf("rule set updater: %w", err)
	}
	subSvc, err := newSubscriptionService(db, settingsSvc, ruleCache, subRuleSvc, log)
	if err != nil {
		return err
	}
	link := newCertLink(db, coreMgr, log)
	certSvc, certMagic, err := newCertService(db, cfg.DataDir, box, link, certAlert(notifier), []int{panelPort, statsPort, clashPort}, log)
	if err != nil {
		return err
	}
	defer certMagic.Close()
	// 自更新服务在备份之后才建：这里先给闭包，建好再赋值（都在开始服务之前，没有并发）。
	var panelUpdate *selfupdate.Service
	updating := func() bool { return panelUpdate != nil && panelUpdate.Busy() }
	backupSvc, err := newBackupService(db, cfg.DataDir, restart, updating, log)
	if err != nil {
		return err
	}
	scheduler, err := newBackupScheduler(db, backupSvc, box, backupFailed(notifier), log)
	if err != nil {
		return err
	}
	bot, err := newTgBot(db, notifier, userSvc, sampler, coreMgr, cfg.TelegramAPI, log)
	if err != nil {
		return err
	}
	healthSvc, err := newHealth(db, coreMgr, inboundAlert(notifier), log)
	if err != nil {
		return err
	}
	panelUpdate, err = newPanelUpdate(db, cfg.DataDir, build, restart, log)
	if err != nil {
		return err
	}
	turnstileSvc, err := newTurnstile(db, box, turnstilePrerequisites(panelHTTPSOn(panelHTTPS), panelDomain(settingsSvc)))
	if err != nil {
		return err
	}
	diagSvc, err := newDiag(db, coreMgr, healthSvc, panelHTTPS, settingsSvc, certSvc)
	if err != nil {
		return err
	}
	agentSvc, err := newAgent(db, box, agentPanel{
		db: db, core: coreMgr, diag: diagSvc, outbounds: outboundSvc, routeRules: routeRuleSvc, dns: dnsSvc, certs: certSvc,
		settings: settingsSvc, system: sampler, panelLogs: panelLogs, coreLogs: coreLogs, localAddrs: diag.HostNet{}.LocalAddrs,
	}, log)
	if err != nil {
		return err
	}
	handler, err := httpapi.New(httpapi.Config{
		Static: web.FS(), PanelPath: panelPath, Auth: authSvc, Core: coreMgr, CoreVersions: coreVersions, Inbounds: inboundSvc, Outbounds: outboundSvc, RouteRules: routeRuleSvc, SubRules: subRuleSvc, DNS: dnsSvc, Users: userSvc,
		Traffic: trafficSvc, Connections: conns.NewService(core.NewConnSource(coreMgr, connUsers)), Health: healthSvc, Diag: untilStopped{stop: ctx, diag: diagSvc}, Agent: agentUntilStopped{AgentService: agentSvc, stop: ctx}, Settings: settingsSvc, Share: shareSvc, Subscriptions: subSvc, Certs: certSvc, System: sampler,
		PanelHTTPS: panelHTTPS, Restart: restart, Backup: backupSvc, BackupSchedule: scheduler, Notify: notifier, TgBot: bot, PanelUpdate: panelUpdate, Turnstile: turnstileSvc,
		Logs: newLogService(db, coreMgr, level, panelLogs, coreLogs), Log: log,
	})
	if err != nil {
		return fmt.Errorf("build http handler: %w", err)
	}
	ln, err := listen(listenAddr, proxyProtocol)
	if err != nil {
		return err
	}
	// 面板端口上明文与 HTTPS 共用：监听器按第一个字节区分（有证书时握手成功，没有时只有明文可用），
	// 请求交给同一个 handler，面板路径隔离与订阅端点的例外完全一致。PROXY 头在 listen 里先剥掉，之后才嗅探与握手。
	// 没有 WriteTimeout：日志页的 SSE 长连接要一直写；空闲的保持连接不能一直占着，所以限 IdleTimeout。
	srv := &http.Server{Handler: panelHTTPS.Handler(handler), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute}
	ln = panelHTTPS.Listener(ln)
	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(ln) }()
	log.Info("panel started", "addr", ln.Addr().String(), "data_dir", cfg.DataDir, "proxy_protocol", proxyProtocol, "version", build.Version)
	// 这次启动是一次面板更新：开始服务一会儿之后确认它（否则下次启动会回滚到旧版本，见 selfupdate.Launch）。
	if build.Attempt != nil {
		confirmDone := make(chan struct{})
		go func() { defer close(confirmDone); build.Attempt.Run(ctx) }()
		defer func() { <-confirmDone }()
	}
	// 面板自更新只动 selfupdate/ 与数据库快照，成功时以重启结束；关闭时中断进行中的下载。
	selfUpdateCtx, stopSelfUpdate := context.WithCancel(ctx)
	selfUpdateDone := make(chan struct{})
	go func() { defer close(selfUpdateDone); panelUpdate.Run(selfUpdateCtx) }()
	defer func() { stopSelfUpdate(); <-selfUpdateDone }()
	// 采样器不碰数据库也不碰核心，不需要排在核心停止之前；但和下面两个后台任务一样用自己的 cancel 并等它结束，
	// 这样 serve 出错的返回路径（此时 ctx 并没有被取消）也不会留下它。
	sampleCtx, stopSample := context.WithCancel(ctx)
	sampleDone := make(chan struct{})
	go func() { defer close(sampleDone); sampler.Run(sampleCtx) }()
	defer func() { stopSample(); <-sampleDone }()
	// 规则集更新读模板与路由规则、写缓存目录；新下载到路由规则要用的规则集时会 Apply 配置（见 applyAfterRuleSets），
	// 所以要先于核心停止（defer 后进先出，它比停核心的那条后注册）。失败只记日志，订阅与核心照常用旧缓存。
	updateCtx, stopUpdate := context.WithCancel(ctx)
	updateDone := make(chan struct{})
	go func() { defer close(updateDone); ruleUpdater.Run(updateCtx) }()
	defer func() { stopUpdate(); <-updateDone }()
	// 定时备份读数据库快照与 certs/、写工作目录与目标，不碰核心；关闭时中断进行中的那一次（不记录，重启后补跑）。
	scheduleCtx, stopSchedule := context.WithCancel(ctx)
	scheduleDone := make(chan struct{})
	go func() { defer close(scheduleDone); scheduler.Run(scheduleCtx) }()
	defer func() { stopSchedule(); <-scheduleDone }()
	// 证书托管读写数据库与 certs/ 目录：恢复托管、消费 certmagic 的事件，退出时停掉续签维护。
	certCtx, stopCert := context.WithCancel(ctx)
	certDone := make(chan struct{})
	go func() { defer close(certDone); certSvc.Run(certCtx) }()
	defer func() { stopCert(); <-certDone }()
	// 签发成功后让引用它的入站生效（见 certLink），会 Apply 配置，所以同样先于核心停止。
	linkCtx, stopLink := context.WithCancel(ctx)
	linkDone := make(chan struct{})
	go func() { defer close(linkDone); link.Run(linkCtx) }()
	defer func() { stopLink(); <-linkDone }()
	// 核心的升级与回滚会重启核心，所以先于核心停止；关闭时中断进行中的那一次（下载中止，换到一半的由 Manager 回滚）。
	versionsCtx, stopVersions := context.WithCancel(ctx)
	versionsDone := make(chan struct{})
	go func() { defer close(versionsDone); coreVersions.Run(versionsCtx) }()
	defer func() { stopVersions(); <-versionsDone }()
	// 采集器停止时会再读一次，所以必须在核心停止之前结束：defer 后进先出，这一条比上面停核心的那条后注册，先执行。
	// 同样脱离 SIGTERM：否则它在收到信号的瞬间就读完最后一次，之后 HTTP 关闭那几秒里核心照常转发的流量就没人入账了。
	collectCtx, stopCollect := context.WithCancel(context.WithoutCancel(ctx))
	collectDone := make(chan struct{})
	go func() { defer close(collectDone); collector.Run(collectCtx) }()
	defer func() { stopCollect(); <-collectDone }()
	// 核心启动时按数据库里的暂停状态生成配置，所以先判定一轮：面板停机期间到期、超额或过了重置日的用户，
	// 不用等第一个定时周期才被处理。此时核心还没拉起，Apply 只更新磁盘上的配置，由随后的启动装载。失败只记日志，定时判定会重试。
	if err := userSvc.Enforce(ctx); err != nil {
		log.Warn("enforce quotas at startup", "err", err)
	}
	// 配额判定会 Apply 配置（重启核心），同样必须先于核心停止。
	enforceCtx, stopEnforce := context.WithCancel(ctx)
	enforceDone := make(chan struct{})
	go func() { defer close(enforceDone); userSvc.RunEnforcement(enforceCtx, enforceEvery, log) }()
	defer func() { stopEnforce(); <-enforceDone }()
	restoreForwards(ctx, db, portForwarder, log)
	// 面板先可用，再按数据库里的配置拉起核心；核心的任何问题都只记日志和状态（并告警），不影响面板。
	if err := startCore(ctx, coreMgr, log); err != nil {
		coreStartFailed(notifier, err)
	}
	// 端口健康检查在核心拉起之后开始：它只读数据库与系统的 socket 表，不碰核心，告警经通知发出（通知最后才停）。
	healthCtx, stopHealth := context.WithCancel(ctx)
	healthDone := make(chan struct{})
	go func() { defer close(healthDone); healthSvc.Run(healthCtx) }()
	defer func() { stopHealth(); <-healthDone }()
	// 诊断助手每天整理一次记忆：只读写数据库的设置表，关闭时中断进行中的请求。
	tidyCtx, stopTidy := context.WithCancel(ctx)
	tidyDone := make(chan struct{})
	go func() { defer close(tidyDone); agentSvc.Run(tidyCtx) }()
	defer func() { stopTidy(); <-tidyDone }()
	// Telegram Bot 在核心拉起之后开始收命令（/status 看到的是启动后的核心）；它的启停用户会 Apply 配置，
	// 所以同样先于核心停止（这一条最后注册，最先执行）。它的任何失败只记日志与状态，不影响面板。
	botCtx, stopBot := context.WithCancel(ctx)
	botDone := make(chan struct{})
	go func() { defer close(botDone); bot.Run(botCtx) }()
	defer func() { stopBot(); <-botDone }()

	select {
	case err := <-serveErr:
		return fmt.Errorf("serve: %w", err)
	case <-ctx.Done():
	}

	// ctx 已取消，关闭流程要用脱离它的 context 才有完整的超时窗口。
	shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownTimeout)
	defer cancel()
	// 先结束日志流（两个监听器上的都是），Shutdown 才不用等这些不会自己结束的长连接；之后的日志照常进缓冲区。
	panelLogs.Close()
	coreLogs.Close()
	// Shutdown 超时（还有连接没断）不能吞掉 ErrRestart：自更新靠它判断"新进程是主动重启"，否则会被当成失败回滚，
	// 手动运行的部署导入备份后也会直接退出。这时强制关掉剩余连接，重启照常进行，Shutdown 的错误并进返回值。
	shutdownErr := srv.Shutdown(shutdownCtx)
	if shutdownErr != nil {
		log.Warn("graceful shutdown failed, closing remaining connections", "err", shutdownErr)
		srv.Close()
		shutdownErr = fmt.Errorf("shutdown: %w", shutdownErr)
	}
	if errors.Is(context.Cause(ctx), ErrRestart) {
		log.Info("panel stopped to restart (restored backup, panel update or restart requested)")
		return errors.Join(ErrRestart, shutdownErr)
	}
	if shutdownErr != nil {
		return shutdownErr
	}
	log.Info("panel stopped")
	return nil
}

// ResetAdmin 是命令行 reset-admin 的实现：把管理员密码重置为默认的 admin（还没有管理员则创建；登录后要先改掉），
// 让所有会话和 API Token 失效（撤销了令牌的话，额外打印一行个数），关掉两步验证（开着的话，同样额外打印一行说明），
// 并把面板路径、用户名和新密码一次性打印到 out。
// 面板在运行时也能用：会话存在数据库里，旧会话下一个请求就会失效。
func ResetAdmin(ctx context.Context, cfg config.Config, log *slog.Logger, out io.Writer) error {
	// 待恢复的备份会在面板下次启动时整个换掉数据库，现在改密码会随旧库一起被丢掉，还让操作者以为改成了。
	if backup.Pending(cfg.DataDir) {
		return errors.New("a restored backup is waiting to replace the data: start (or restart) the panel first, then run reset-admin")
	}
	db, err := openStore(ctx, cfg, log)
	if err != nil {
		return err
	}
	defer func() {
		if err := db.Close(); err != nil {
			log.Error("close database", "err", err)
		}
	}()

	path, err := ensurePanelPath(ctx, store.NewSettings(db))
	if err != nil {
		return fmt.Errorf("panel path: %w", err)
	}
	creds, err := newAuthService(db, log).ResetAdmin(ctx)
	if err != nil {
		return fmt.Errorf("reset admin: %w", err)
	}
	// 登录页的人机验证也一并关掉：Cloudflare 连不上或站点密钥写错时，它会让登录页再也通不过，而 reset-admin 正是这时的退路。
	turnstileWasOn, err := disableTurnstile(ctx, cfg, db)
	if err != nil {
		return fmt.Errorf("turn off human verification: %w", err)
	}
	// 凭据是命令的输出，不是日志，所以写 out 而不是 log。
	if _, err = fmt.Fprintf(out, "panel path: /%s/\nusername:   %s\npassword:   %s\n", path, creds.Username, creds.Password); err != nil {
		return err
	}
	if creds.TwoFactorDisabled {
		// 操作者得知道登录页不会再要验证码，也提醒他登录后重新开启。
		if _, err = fmt.Fprintln(out, "two-factor: was on, now disabled (enable it again in the panel after signing in)"); err != nil {
			return err
		}
	}
	if turnstileWasOn {
		if _, err = fmt.Fprintln(out, "human verification: was on, now disabled (set it up again in the panel after signing in)"); err != nil {
			return err
		}
	}
	if creds.TokensRevoked > 0 {
		// 用到令牌的脚本会开始收到 401，操作者要知道原因并重新创建。
		_, err = fmt.Fprintf(out, "api tokens: %d revoked (create new ones in the panel after signing in)\n", creds.TokensRevoked)
	}
	return err
}

// disableTurnstile 关掉登录页的人机验证，返回它之前是否开着。
func disableTurnstile(ctx context.Context, cfg config.Config, db *store.DB) (wasOn bool, err error) {
	box, err := newSecretBox(cfg.DataDir)
	if err != nil {
		return false, err
	}
	svc, err := newTurnstile(db, box, nil)
	if err != nil {
		return false, err
	}
	st, err := svc.Status(ctx)
	if err != nil || !st.Enabled {
		return false, err
	}
	return true, svc.Clear(ctx)
}

// newCoreManager 组装 sing-box 的进程管理：核心目录在数据目录下，进程由 Supervisor 守护（输出进 logs），配置由 Builder 从数据库生成
// （secrets 解密 WireGuard 出站的私钥）。onExit 收到核心的意外退出（告警用），可以为 nil。
func newCoreManager(db *store.DB, cfg config.Config, ruleSets rules.Cache, secrets route.Opener, logs *logbuf.Ring, onLine func(string), onExit func(string, bool), log *slog.Logger) (*core.Manager, error) {
	mgr, err := core.NewManager(core.Options{
		Dir:     filepath.Join(cfg.DataDir, "core"),
		DB:      db,
		Builder: core.NewBuilder(log, ruleSets, secrets),
		Process: core.NewSupervisor(core.SupervisorConfig{Log: log, Logs: logs, OnLine: onLine, OnExit: onExit}),
		Log:     log,
	})
	if err != nil {
		return nil, fmt.Errorf("core manager: %w", err)
	}
	return mgr, nil
}

// startCore 面板启动时让核心按数据库里的配置运行。没装核心时面板照常启动，状态里显示"未安装"。
// 返回没装核心之外的启动失败（已记日志），调用方据此告警。
func startCore(ctx context.Context, mgr *core.Manager, log *slog.Logger) error {
	err := mgr.Start(ctx)
	switch {
	case err == nil:
		log.Info("sing-box is running", "version", mgr.Status(ctx).Version)
	case errors.Is(err, core.ErrNotInstalled):
		log.Warn("sing-box is not installed; the panel starts without it", "err", err)
		return nil
	default:
		log.Error("start sing-box", "err", err)
	}
	return err
}

func newTurnstile(db *store.DB, box *secret.Box, missing func(context.Context) ([]string, error)) (*turnstile.Service, error) {
	return turnstile.NewService(turnstile.Config{Store: store.NewSettings(db), Secrets: box, Missing: missing})
}

// turnstilePrerequisites 说明人机验证开启前还缺什么：面板自己在用证书对外提供 HTTPS，并且设置了面板基础域名，
// 而且它是域名不是 IP（Turnstile 的 Widget 绑定域名，用 IP 访问时验证过不了）。
func turnstilePrerequisites(httpsOn func(context.Context) (bool, error), domain func(context.Context) (string, error)) func(context.Context) ([]string, error) {
	return func(ctx context.Context) ([]string, error) {
		var missing []string
		on, err := httpsOn(ctx)
		if err != nil {
			return nil, err
		}
		if !on {
			missing = append(missing, turnstile.NeedPanelHTTPS)
		}
		d, err := domain(ctx)
		if err != nil {
			return nil, err
		}
		if _, err := netip.ParseAddr(d); d == "" || err == nil {
			missing = append(missing, turnstile.NeedPublicURL)
		}
		return missing, nil
	}
}

func newAuthService(db *store.DB, log *slog.Logger) *auth.Service {
	return auth.NewService(store.NewAdmins(db), store.NewSessions(db), store.NewTokens(db), store.NewAuthTx(db), auth.NewLimiter(auth.LimiterConfig{}), log, nil)
}

// openStore 创建数据目录、打开数据库，建表或把老库升到当前版本（store.DB.Init）。
func openStore(ctx context.Context, cfg config.Config, _ *slog.Logger) (*store.DB, error) {
	// 数据目录里有数据库、证书私钥和备份，只允许运行面板的用户访问。
	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return nil, fmt.Errorf("create data dir: %w", err)
	}
	db, err := store.Open(ctx, filepath.Join(cfg.DataDir, "panel.db"))
	if err != nil {
		return nil, err
	}
	if err := db.Init(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("init database: %w", err)
	}
	return db, nil
}
