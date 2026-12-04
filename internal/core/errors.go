package core

import (
	"errors"
	"fmt"
)

// ErrNotInstalled 表示核心二进制不存在（或不可执行）。面板在没有核心的情况下也能启动，
// 此时所有需要核心的操作都返回它，由 HTTP 层映射成明确的提示。
var ErrNotInstalled = errors.New("sing-box binary is not installed")

// 版本管理（Versions）的错误。
var (
	ErrVersionNotFound = errors.New("no such core version")
	ErrUpgradeBusy     = errors.New("another core install, switch or rollback is in progress")
	// ErrNoStats：要换上的核心没有 with_v2ray_api，换上之后按用户的流量统计会停止；管理员显式接受才换。
	ErrNoStats = errors.New("this sing-box build lacks with_v2ray_api: per-user traffic stats would stop; accept that explicitly to switch")
	// ErrCustomBinary：设置里指定了核心路径，用的是管理员自己的二进制，版本管理不接管。
	ErrCustomBinary = errors.New("a custom core binary path is set in Settings; clear it to manage core versions here")
	ErrVersionInUse = errors.New("the current and the previous core versions cannot be deleted")
)

// CheckError 表示 sing-box check 拒绝了候选配置，Output 是它的原话。此时活动配置没有被动过。
type CheckError struct{ Output string }

func (e *CheckError) Error() string { return "sing-box rejected the configuration: " + e.Output }

// ActivationError 表示新配置通过了校验，但核心没能在它之上健康运行。
// 调用方的数据库事务应当回滚；回滚的结果记在 Restored / RestoreErr 里。
type ActivationError struct {
	Cause      error
	Restored   bool  // 旧配置已恢复，核心回到了应用之前的状态
	RestoreErr error // 恢复旧配置时又出了错；非 nil 说明核心现在的状态不可信，需要人工查看
}

func (e *ActivationError) Error() string {
	msg := fmt.Sprintf("applying the configuration failed: %v", e.Cause)
	switch {
	case e.RestoreErr != nil:
		return fmt.Sprintf("%s; restoring the previous configuration also failed: %v", msg, e.RestoreErr)
	case e.Restored:
		return msg + "; rolled back to the previous configuration"
	}
	return msg
}

func (e *ActivationError) Unwrap() error { return e.Cause }
