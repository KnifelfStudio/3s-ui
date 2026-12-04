//go:build unix

package core

import (
	"os/exec"
	"syscall"
)

// 面板只在 Linux（部署目标）和 macOS（开发）上运行，所以进程组管理直接用 Unix 系统调用，不做 Windows 抽象。

// setProcessGroup 让子进程自成一个进程组：强制停止时可以整组杀掉，不留孤儿；
// 同时终端里的 Ctrl-C 只发给面板，由面板按自己的节奏优雅关闭核心，而不是核心先被信号打死。
func setProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// terminate 请求进程优雅退出（只发给组长：sing-box 自己会收拾它的资源）。
func terminate(pid int) { _ = syscall.Kill(pid, syscall.SIGTERM) }

// killGroup 杀掉整个进程组（组长的 pid 就是组 id）。组已空时返回 ESRCH，忽略即可。
func killGroup(pid int) { _ = syscall.Kill(-pid, syscall.SIGKILL) }
