package app

import (
	"fmt"
	"log/slog"

	"github.com/knifelf/3s-ui/internal/backup"
	"github.com/knifelf/3s-ui/internal/core"
	"github.com/knifelf/3s-ui/internal/selfupdate"
	"github.com/knifelf/3s-ui/internal/store"
)

// newPanelUpdate 组装面板的版本检查与自更新（6.5）：发行版从 GitHub 取（与核心的安装同一个客户端），
// 成功换上新二进制后走与导入备份相同的重启（restart）。
func newPanelUpdate(db *store.DB, dataDir string, build Build, restart func(), log *slog.Logger) (*selfupdate.Service, error) {
	svc, err := selfupdate.NewService(selfupdate.Config{
		DataDir: dataDir, Version: build.Version, Deploy: build.Deploy, DB: db, Settings: store.NewSettings(db),
		Source: core.NewGitHub(), Restart: restart, BackupPending: func() bool { return backup.Pending(dataDir) }, Log: log,
	})
	if err != nil {
		return nil, fmt.Errorf("panel update: %w", err)
	}
	return svc, nil
}
