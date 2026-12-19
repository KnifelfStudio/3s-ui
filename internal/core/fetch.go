package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// fetchTimeout 是一次连通测试的上限；调用方一般给更短的 ctx。
const fetchTimeout = 15 * time.Second

// Fetch 用核心的 `tools fetch` 按客户端配置 config 的 outbound 出站访问 url，成功返回 nil。
// 它另起一个短命的进程，不改正在运行的核心，所以与 Compile 一样不取 Manager 的串行锁。
// config 里有用户的凭据：只写进 0600 的临时目录，用完即删。错误里只带核心输出的开头一段，并抹掉临时目录的路径。
func (m *Manager) Fetch(ctx context.Context, config []byte, outbound, url string) error {
	bin, err := m.binaryPath(ctx, m.opts.DB)
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "cantabox-fetch-")
	if err != nil {
		return fmt.Errorf("fetch through node: %w", err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "client.json")
	if err := os.WriteFile(path, config, 0o600); err != nil {
		return fmt.Errorf("fetch through node: %w", err)
	}
	cctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, bin, "tools", "fetch", "--disable-color", "-c", path, "-o", outbound, url)
	cmd.Dir = dir
	cmd.WaitDelay = time.Second
	b, err := cmd.CombinedOutput()
	if err == nil {
		return nil
	}
	if cctx.Err() != nil { // 被超时杀掉的进程没有说得出原因的输出
		return fmt.Errorf("sing-box tools fetch: %w", cctx.Err())
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		return fmt.Errorf("run sing-box tools fetch: %w", err)
	}
	msg := strings.TrimSpace(strings.ReplaceAll(string(b), dir, "."))
	if len(msg) > 300 { // 原因在最后的 FATAL 行，前面是启动日志
		msg = strings.ToValidUTF8(msg[len(msg)-300:], "")
	}
	return fmt.Errorf("sing-box tools fetch: %s", msg)
}
