// Package portfwd 为 Hysteria2 的端口跳跃在内核里做端口转发：把一段 UDP 端口重定向到入站真正监听的端口。
// sing-box 只监听入站那一个端口，范围内的包要靠 nftables 的 redirect 转过去。
// 整个转发由面板独占的一张表（tableName）描述，每次同步都整表重建，所以不存在"残留旧规则"，也不碰管理员自己的规则。
package portfwd

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strings"
	"sync"
)

// tableName 是面板独占的 nft 表。
const tableName = "s3ui_portfwd"

// Rule 把 Ports 里的 UDP 端口段（[起, 止]，含两端）转发到本机的 To 端口。
type Rule struct {
	Ports [][2]int
	To    int
}

// Forwarder 把一组 Rule 同步进内核。
type Forwarder struct {
	run func(ctx context.Context, script string) error // 测试可替换

	mu sync.Mutex
	// dirty：内核里可能有我们装过的规则。面板启动时未知，按"可能有"处理，第一次同步空集合时会去清一次；
	// 之后清空成功就不再调用 nft，没用到端口跳跃的机器（没有 nft、没有 CAP_NET_ADMIN）因此不受影响。
	dirty bool
}

// New 返回通过 nft 命令工作的 Forwarder。
func New() *Forwarder { return &Forwarder{run: runNft, dirty: true} }

// Sync 让内核里的转发恰好等于 rules（空就是清掉）。nft 在一次事务里应用，失败时内核状态不变。
//
// 清空时的失败不算错误：没有 nft 或没有权限，意味着我们从来没装成功过规则，也就没有什么可清的。
// ponytail: 清空失败被吞掉，若 nft 在装过规则之后坏了，残留规则要等下次成功同步或重启后才清；到时再考虑把它报出来。
func (f *Forwarder) Sync(ctx context.Context, rules []Rule) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(rules) == 0 && !f.dirty {
		return nil
	}
	err := f.run(ctx, script(rules))
	switch {
	case len(rules) == 0:
		f.dirty = false
		return nil
	case err != nil:
		return fmt.Errorf("port hopping needs the nft command and the CAP_NET_ADMIN capability: %w", err)
	}
	f.dirty = true
	return nil
}

// script 生成 nft 脚本。先 add 再 delete 是 nft 里"表不存在也不报错地删表"的惯用写法，
// 脚本整体是一个事务，所以重建过程中不会出现规则缺失的空窗。
func script(rules []Rule) string {
	var b strings.Builder
	fmt.Fprintf(&b, "add table inet %[1]s\ndelete table inet %[1]s\n", tableName)
	if len(rules) == 0 {
		return b.String()
	}
	fmt.Fprintf(&b, "table inet %s {\n\tchain prerouting {\n\t\ttype nat hook prerouting priority dstnat; policy accept;\n", tableName)
	for _, r := range rules {
		segs := make([]string, len(r.Ports))
		for i, p := range r.Ports {
			segs[i] = fmt.Sprintf("%d-%d", p[0], p[1])
		}
		fmt.Fprintf(&b, "\t\tudp dport { %s } redirect to :%d\n", strings.Join(segs, ", "), r.To)
	}
	b.WriteString("\t}\n}\n")
	return b.String()
}

func runNft(ctx context.Context, script string) error {
	cmd := exec.CommandContext(ctx, "nft", "-f", "-")
	cmd.Stdin = strings.NewReader(script)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		if msg := strings.TrimSpace(out.String()); msg != "" {
			return fmt.Errorf("nft: %w: %s", err, msg)
		}
		return fmt.Errorf("nft: %w", err)
	}
	return nil
}
