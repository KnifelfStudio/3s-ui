package sysinfo

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/disk"
	"github.com/shirou/gopsutil/v4/host"
	"github.com/shirou/gopsutil/v4/mem"
	gnet "github.com/shirou/gopsutil/v4/net"
)

// HostSource 用 gopsutil 读本机。gopsutil 只在这个文件里出现，换实现或测试都不波及上层。
type HostSource struct {
	// DataDir 所在的文件系统就是"磁盘"：面板的数据库、证书和备份都放在这里，装满了它才是问题。
	DataDir string
}

// Read 逐类读取，某一类失败只记进 Failed、不影响其余（受限环境里常常只有个别接口读不到，比如 /proc/net/dev）。
// 全部失败才算 Read 失败。
func (h HostSource) Read(ctx context.Context) (Reading, error) {
	r := Reading{Failed: map[Metric]error{}}
	for _, m := range []struct {
		metric Metric
		read   func(context.Context, *Reading) error
	}{
		{MetricCPU, readCPU},
		{MetricMemory, readMemory},
		{MetricDisk, h.readDisk},
		{MetricNetwork, readNetwork},
		{MetricUptime, readUptime},
	} {
		if err := m.read(ctx, &r); err != nil {
			r.Failed[m.metric] = err
		}
	}
	if len(r.Failed) == len(metrics) {
		return Reading{}, r.failures()
	}
	return r, nil
}

func readCPU(ctx context.Context, r *Reading) error {
	times, err := cpu.TimesWithContext(ctx, false)
	if err != nil {
		return err
	}
	if len(times) == 0 {
		return errors.New("no times reported")
	}
	// Linux 的 user/nice 已经包含了 guest 时间，Total() 会把它重复算一遍，这里减掉；其他系统这两项是 0。
	t := times[0]
	r.CPUTotal = t.Total() - t.Guest - t.GuestNice
	r.CPUBusy = r.CPUTotal - t.Idle - t.Iowait
	return nil
}

func readMemory(ctx context.Context, r *Reading) error {
	vm, err := mem.VirtualMemoryWithContext(ctx)
	if err != nil {
		return err
	}
	r.MemUsed, r.MemTotal = vm.Used, vm.Total
	return nil
}

func (h HostSource) readDisk(ctx context.Context, r *Reading) error {
	du, err := disk.UsageWithContext(ctx, h.DataDir)
	if err != nil {
		return fmt.Errorf("%s: %w", h.DataDir, err)
	}
	// 总量取 已用+可用 而不是文件系统的块总数，与 df 一致：ext4 为 root 保留的那部分不算可用空间。
	r.DiskUsed, r.DiskTotal = du.Used, du.Used+du.Free
	return nil
}

func readNetwork(ctx context.Context, r *Reading) error {
	nics, err := gnet.IOCountersWithContext(ctx, true)
	if err != nil {
		return err
	}
	byName := make(map[string]gnet.IOCountersStat, len(nics))
	names := make([]string, 0, len(nics))
	for _, n := range nics {
		byName[n.Name] = n
		names = append(names, n.Name)
	}
	r.Net = make(map[string]NetCounter)
	for _, name := range selectNICs(names, physicalNIC) {
		r.Net[name] = NetCounter{Rx: byName[name].BytesRecv, Tx: byName[name].BytesSent}
	}
	return nil
}

func readUptime(ctx context.Context, r *Reading) error {
	up, err := host.UptimeWithContext(ctx)
	if err != nil {
		return err
	}
	r.Uptime = time.Duration(up) * time.Second
	return nil
}

// selectNICs 决定哪些网卡算"服务器的网络流量"。回环、网桥、veth、隧道、VLAN 子接口上的流量，
// 都是物理网卡上同一份流量的另一个视图，计入会让速率重复；所以：
//   - 有物理网卡时只算它们。这比按名字排除虚拟网卡牢靠：Docker、Podman（Rocky Linux 9 默认）、
//     libvirt、Kubernetes 各有各的网桥命名，名单永远追不全。
//   - 一块物理网卡都没有（LXC、OpenVZ 里的网卡本身就是虚拟的，或系统没有 sysfs，比如 macOS 开发机）时，
//     退回按名字排除回环与常见的容器网桥：宁可多算也不能显示成 0。
func selectNICs(names []string, physical func(name string) bool) []string {
	var phys, rest []string
	for _, n := range names {
		switch {
		case physical(n):
			phys = append(phys, n)
		case !virtualName(n):
			rest = append(rest, n)
		}
	}
	if len(phys) > 0 {
		return phys
	}
	return rest
}

// sysClassNet 里每块网卡一个条目；物理网卡（真机、virtio、vmxnet3、ENA 等）有 device 链接，虚拟网卡没有。
const sysClassNet = "/sys/class/net"

func physicalNIC(name string) bool {
	_, err := os.Stat(filepath.Join(sysClassNet, name, "device"))
	return err == nil
}

// virtualName 按名字认出回环和常见的容器、虚拟化网桥（只在没有物理网卡可依据时使用）。
func virtualName(name string) bool {
	if name == "lo" || name == "lo0" {
		return true
	}
	for _, p := range [...]string{"docker", "veth", "br-", "podman", "cni", "virbr", "flannel", "cali"} {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}
