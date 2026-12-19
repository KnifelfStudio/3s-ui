package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"

	"github.com/KnifelfStudio/cantabox/internal/core"
	"github.com/KnifelfStudio/cantabox/internal/store"
)

// ensureClashAPI 确定核心 Clash API（在线连接，6.2）的本机端口与密钥并存进 settings，之后一直沿用（理由同 ensureStatsPort，
// 运行期间端口被占的上限也一样）。reserved 是不能用的端口（面板自己的几个端口）。
func ensureClashAPI(ctx context.Context, db *store.DB, reserved ...int) (int, error) {
	p, err := ensurePort(ctx, db, core.SettingClashAPIPort, freeOn("127.0.0.1"), reserved...)
	if err != nil {
		return 0, fmt.Errorf("clash api port: %w", err)
	}
	kv := store.NewSettings(db)
	if _, err := kv.Get(ctx, core.SettingClashAPISecret); !errors.Is(err, store.ErrNotFound) {
		return p, err
	}
	// 接口只在本机，但能断开连接、切换分组：密钥挡住本机的其他进程（它们读不到数据目录里的库与配置）。
	var b [16]byte
	_, _ = rand.Read(b[:]) // crypto/rand 在受支持的平台上不会失败
	if err := kv.Set(ctx, core.SettingClashAPISecret, hex.EncodeToString(b[:])); err != nil {
		return 0, fmt.Errorf("clash api secret: %w", err)
	}
	return p, nil
}
