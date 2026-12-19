package httpapi

import (
	"net/http"

	"github.com/KnifelfStudio/cantabox/internal/auth"
	"github.com/KnifelfStudio/cantabox/internal/sysinfo"
)

// SystemService 是服务器状态路由需要的能力，由 *sysinfo.Sampler 实现。
type SystemService interface {
	Snapshot() (sysinfo.Snapshot, error)
}

type usageResponse struct {
	UsedBytes  uint64 `json:"used_bytes"`
	TotalBytes uint64 `json:"total_bytes"`
}

type networkResponse struct {
	RxBytesPerSec uint64 `json:"rx_bytes_per_sec"`
	TxBytesPerSec uint64 `json:"tx_bytes_per_sec"`
	RxTotalBytes  uint64 `json:"rx_total_bytes"` // 开机以来累计
	TxTotalBytes  uint64 `json:"tx_total_bytes"`
}

type systemResponse struct {
	CPUPercent    float64         `json:"cpu_percent"`
	Memory        usageResponse   `json:"memory"`
	Disk          usageResponse   `json:"disk"` // 面板数据目录所在的文件系统
	Network       networkResponse `json:"network"`
	UptimeSeconds int64           `json:"uptime_seconds"` // 服务器开机以来
	// Unavailable 是这次读不出来的指标（cpu/memory/disk/network/uptime），对应的数字是 0、不能当真；没有则是 []。
	// 个别接口读不到不该让整块仪表盘变空，所以单独列出，原因在面板日志里。
	Unavailable []string `json:"unavailable"`
}

// handleSystem 返回后台最近一次采样的服务器状态。只有资源占用的数字，令牌也可以读（与核心状态同理）。
func (s *server) handleSystem(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	snap, err := s.cfg.System.Snapshot()
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	unavailable := make([]string, 0, len(snap.Unavailable))
	for _, m := range snap.Unavailable {
		unavailable = append(unavailable, string(m))
	}
	writeJSON(w, http.StatusOK, systemResponse{
		CPUPercent: snap.CPUPercent,
		Memory:     usageResponse{snap.Memory.Used, snap.Memory.Total},
		Disk:       usageResponse{snap.Disk.Used, snap.Disk.Total},
		Network: networkResponse{
			RxBytesPerSec: snap.RxRate, TxBytesPerSec: snap.TxRate,
			RxTotalBytes: snap.RxTotal, TxTotalBytes: snap.TxTotal,
		},
		UptimeSeconds: int64(snap.Uptime.Seconds()),
		Unavailable:   unavailable,
	})
}
