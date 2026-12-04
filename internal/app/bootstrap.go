package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/knifelf/3s-ui/internal/auth"
	"github.com/knifelf/3s-ui/internal/settings"
	"github.com/knifelf/3s-ui/internal/store"
)

// settings 里与面板访问有关的键。
const (
	settingPanelPath     = settings.KeyPanelPath     // 首次启动写入 defaultPanelPath
	settingProxyProtocol = settings.KeyProxyProtocol // 这几项都在设置页，规则归 settings 包
)

// defaultPanelPath 是固定的初始面板路径（不再随机：好记，丢了也不用找回）。
// 已有数据库里存着的路径不变。
const defaultPanelPath = "3s-ui"

// ensurePanelPath 返回面板路径段，首次调用时写入 defaultPanelPath。
func ensurePanelPath(ctx context.Context, settings *store.Settings) (string, error) {
	path, err := settings.Get(ctx, settingPanelPath)
	if err == nil {
		return path, nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return "", err
	}
	path = defaultPanelPath
	if err := settings.Set(ctx, settingPanelPath, path); err != nil {
		return "", err
	}
	return path, nil
}

// proxyProtocolEnabled 决定"监听器是否要求 PROXY protocol"：命令行/环境变量（override）优先，
// 否则读设置项（键不存在即为关；值不是合法布尔时报错，见 settings.Load）。
// 有覆盖时不读库：设置里的值坏了也不该挡住用来恢复的覆盖项。
func proxyProtocolEnabled(ctx context.Context, kv *store.Settings, override *bool, log *slog.Logger) (bool, error) {
	if override != nil {
		// 设置页的开关此时不起作用，操作者得知道原因。
		log.Info("proxy protocol set by flag/environment; the setting is ignored", "proxy_protocol", *override)
		return *override, nil
	}
	v, err := settings.Load(ctx, kv)
	return v.ProxyProtocol, err
}

// bootstrap 保证面板路径和初始管理员都存在，返回面板路径。
// 初始管理员只在这一次被创建，凭据（含明文密码）只在此刻写进日志一次。
func bootstrap(ctx context.Context, settings *store.Settings, svc *auth.Service, log *slog.Logger) (string, error) {
	path, err := ensurePanelPath(ctx, settings)
	if err != nil {
		return "", fmt.Errorf("panel path: %w", err)
	}
	creds, err := svc.EnsureAdmin(ctx)
	if err != nil {
		return "", fmt.Errorf("initial admin: %w", err)
	}
	if creds != nil {
		log.Info("initial admin created with the fixed default credentials; change the password after signing in",
			"panel_path", "/"+path+"/", "username", creds.Username, "password", creds.Password)
	}
	return path, nil
}
