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

	"github.com/KnifelfStudio/cantabox/internal/rules"
)

var _ rules.Compiler = (*Manager)(nil)

// compileTimeout 够编最大的规则集（reject 约二十万条）：实测远小于一秒，留足慢机器的余量。
const compileTimeout = time.Minute

// Compile 用核心的 `rule-set compile` 把 sing-box 规则集的源格式 JSON 编成 srs（rules.Compiler）。
// 与 check 一样用当前生效的核心二进制，所以 srs 的版本不会比核心更新；不改核心的配置与进程，因此不取 Manager 的串行锁。
// 错误里只带核心 stderr 的开头一段，并抹掉临时目录的路径。
func (m *Manager) Compile(ctx context.Context, source []byte) ([]byte, error) {
	bin, err := m.binaryPath(ctx, m.opts.DB)
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "cantabox-ruleset-")
	if err != nil {
		return nil, fmt.Errorf("compile rule set: %w", err)
	}
	defer os.RemoveAll(dir)
	in, out := filepath.Join(dir, "in.json"), filepath.Join(dir, "out.srs")
	if err := os.WriteFile(in, source, 0o600); err != nil {
		return nil, fmt.Errorf("compile rule set: %w", err)
	}
	cctx, cancel := context.WithTimeout(ctx, compileTimeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, bin, "rule-set", "compile", "--output", out, in)
	cmd.Dir = dir
	cmd.WaitDelay = time.Second
	if b, err := cmd.CombinedOutput(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			msg := strings.TrimSpace(strings.ReplaceAll(string(b), dir, "."))
			if len(msg) > 200 {
				msg = msg[:200]
			}
			return nil, fmt.Errorf("sing-box rule-set compile: %s", msg)
		}
		return nil, fmt.Errorf("run sing-box rule-set compile: %w", err)
	}
	srs, err := os.ReadFile(out)
	if err != nil {
		return nil, fmt.Errorf("read compiled rule set: %w", err)
	}
	return srs, nil
}
