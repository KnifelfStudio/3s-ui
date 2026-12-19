package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"runtime"
	"syscall"

	"github.com/KnifelfStudio/cantabox/internal/app"
	"github.com/KnifelfStudio/cantabox/internal/config"
	"github.com/KnifelfStudio/cantabox/internal/selfupdate"
)

// 子命令：reset-admin 是丢失密码后的恢复手段，restore 是从备份恢复（面板停着、或起不来时也能用）；
// version 打印版本号，面板自更新时也靠它确认新二进制能运行、就是要装的版本。
const (
	resetAdminCmd = "reset-admin"
	restoreCmd    = "restore"
	versionCmd    = "version"
)

// version 在链接时注入（-ldflags "-X main.version=…"，见 Makefile）；没注入的开发构建是 dev，不能自更新。
var version = "dev"

func main() {
	args := os.Args[1:]
	// 在读配置与数据目录之前：新二进制的自检不该碰任何东西。
	if len(args) == 1 && args[0] == versionCmd {
		fmt.Println(selfupdate.VersionLine(version, runtime.GOOS, runtime.GOARCH))
		return
	}
	var cmd string
	if len(args) > 0 && (args[0] == resetAdminCmd || args[0] == restoreCmd) {
		cmd, args = args[0], args[1:]
	}

	cfg, err := config.Load(args, os.Getenv)
	if errors.Is(err, flag.ErrHelp) {
		return
	}
	// 面板日志的最低级别：日志页可以在运行时调（app 从设置里读出并改它），标准输出与日志页的缓冲区都跟着它。
	level := new(slog.LevelVar)
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))
	if err != nil {
		log.Error("load config", "err", err)
		os.Exit(2)
	}
	// 多出来的位置参数多半是子命令写错了（reset_admin）：不能当成"启动面板"，否则会在真实的数据目录上跑完整的启动流程。
	if cmd == "" && len(cfg.Args) > 0 {
		log.Error("unknown command", "command", cfg.Args[0], "usage", "cantabox [flags] | reset-admin | restore ARCHIVE | version")
		os.Exit(2)
	}

	// 打开数据库之前：回滚没能确认的面板更新，并转到数据目录里更新过的二进制（exec，不返回）；子命令同样转过去，
	// 免得两个版本的二进制交替处理同一个数据目录。这次启动就是一次待确认的更新时，attempt 非 nil，由 app 在开始服务后确认。
	deploy := selfupdate.DetectDeploy(os.Getenv, exists)
	attempt, err := selfupdate.Launch(selfupdate.LaunchOptions{DataDir: cfg.DataDir, Serve: cmd == "", Deploy: deploy, Log: log})
	if err != nil {
		log.Error("panel update", "err", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	switch cmd {
	case resetAdminCmd:
		if err := app.ResetAdmin(ctx, cfg, log, os.Stdout); err != nil {
			log.Error("reset admin", "err", err)
			os.Exit(1)
		}
		return
	case restoreCmd:
		if err := app.Restore(ctx, cfg, log, os.Stdout); err != nil {
			log.Error("restore", "err", err)
			os.Exit(1)
		}
		return
	}
	err = app.Run(ctx, cfg, log, level, app.Build{Version: version, Deploy: deploy, Attempt: attempt})
	if errors.Is(err, app.ErrRestart) {
		stop()
		reexec(log)
	}
	if err != nil {
		log.Error("panel exited", "err", err)
		os.Exit(1)
	}
}

// reexec 用同样的参数与环境重新执行本程序，让面板在导入备份之后从新数据启动（换数据发生在新进程打开数据库之前），
// 或在换上新二进制之后由新版本接手（selfupdate.Launch 认出它）。
// 进程号不变：Docker 里面板是 PID 1（入口脚本 exec 过来的），systemd 的主进程也还是它，两边都不会当成退出。
// exec 失败时以非零码退出，交给 compose 的 restart: unless-stopped 或 systemd 的 Restart=on-failure 再拉起来；
// 待恢复的数据在下一次启动时照样会换上。
func reexec(log *slog.Logger) {
	exe, err := os.Executable()
	if err == nil {
		err = syscall.Exec(exe, os.Args, os.Environ())
	}
	log.Error("restart the panel", "err", err)
	os.Exit(1)
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
