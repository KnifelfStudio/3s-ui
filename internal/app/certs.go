package app

import (
	"context"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/cert"
	"github.com/KnifelfStudio/cantabox/internal/faillog"
	"github.com/KnifelfStudio/cantabox/internal/inbound"
	"github.com/KnifelfStudio/cantabox/internal/secret"
	"github.com/KnifelfStudio/cantabox/internal/store"
)

// certHTTPPort 是 HTTP-01 验证的监听端口。入站不能用它：验证期间 certmagic 要临时监听，被占用就签发失败。
// 面板启动时读一次；之后在设置里改了端口，要重启面板后入站的保留端口才更新。
func certHTTPPort(ctx context.Context, db *store.DB) (int, error) {
	s, ok, err := store.NewCerts(db).Settings(ctx)
	if err != nil {
		return 0, fmt.Errorf("cert settings: %w", err)
	}
	if !ok {
		return cert.DefaultSettings().HTTPPort, nil
	}
	return s.HTTPPort, nil
}

// checkCertHTTPPort 确认 HTTP-01 验证能改用 port：不是面板（含已保存、重启后才生效的端口）、核心接口或入站的端口。
// 验证期间 certmagic 要临时监听它，被占用签发就会失败。
func checkCertHTTPPort(ctx context.Context, db *store.DB, port int, reserved []int) error {
	taken := slices.Clone(reserved)
	saved, err := savedPanelPort(ctx, db)
	if err != nil {
		return err
	}
	taken = append(taken, saved...)
	inbounds, err := store.NewInbounds(db).List(ctx)
	if err != nil {
		return err
	}
	for _, in := range inbounds {
		taken = append(taken, in.Port)
	}
	if slices.Contains(taken, port) {
		return fmt.Errorf("port %d is already used by the panel or an inbound", port)
	}
	return nil
}

// secretKeyFile 是加密第三方凭据（DNS 提供商的 API Token、定时备份的口令与目标凭据）的主密钥文件名，在数据目录里，首次启动时生成。
// 备份与迁移数据目录时必须连它一起带走，否则库里的凭据全部作废（要重新填）。
const secretKeyFile = "secret.key"

// newSecretBox 读（首次启动时生成）主密钥，返回加解密存库凭据的 Box：DNS 提供商的凭据、定时备份的口令与目标凭据共用它。
func newSecretBox(dataDir string) (*secret.Box, error) {
	key, err := secret.LoadOrCreateKey(filepath.Join(dataDir, secretKeyFile))
	if err != nil {
		return nil, err
	}
	return secret.New(key)
}

// newCertService 组装证书模块：证书落盘在数据目录的 certs/（只有面板进程能读，不经任何 HTTP 路由），上传的证书在它的 custom/ 下。
// 返回的 Magic 在 Service.Run 退出时会被关闭；调用方也 defer 一次 Close（幂等），让 Run 没来得及启动的出错路径不留下续签协程。
// alert 收到签发或续签失败与恢复（告警用，3.6），可以为 nil。
// reserved 是面板自己占着的端口（面板、统计、Clash API）：HTTP-01 端口不能与它们或入站重合，nil 表示不检查（测试）。
func newCertService(db *store.DB, dataDir string, box *secret.Box, obs cert.Observer, alert func(cert.Cert, bool), reserved []int, log *slog.Logger) (*cert.Service, *cert.Magic, error) {
	dir := filepath.Join(dataDir, "certs")
	magic, err := cert.NewMagic(dir, log)
	if err != nil {
		return nil, nil, fmt.Errorf("cert storage: %w", err)
	}
	cfg := cert.Config{Store: store.NewCerts(db), Backend: magic, Secrets: box, Dir: dir, Observer: obs, Alert: alert, Log: log}
	if reserved != nil {
		cfg.CheckHTTPPort = func(ctx context.Context, port int) error { return checkCertHTTPPort(ctx, db, port, reserved) }
	}
	svc, err := cert.NewService(cfg)
	if err != nil {
		magic.Close()
		return nil, nil, fmt.Errorf("cert service: %w", err)
	}
	return svc, magic, nil
}

// certApplyDelay 是合并签发通知的等待时间：同一时间成功的几张证书（启动时按磁盘补记、恢复备份后的补签）只 Apply 一次。
const certApplyDelay = 5 * time.Second

// certLink 把证书签发成功接到 sing-box 上（3.3），实现 cert.Observer；cert 与 core、inbound 互不引用，只在这里相遇。
//
// 续签本身不需要它：sing-box 1.14 监听 certificate_path/key_path 所在的目录，文件被替换（certmagic 写临时文件再改名）后
// 自己重新加载、不断开连接；续签后路径不变，配置逐字节相同，Apply 也不会重启核心。需要它的是配置真的会变的情形：
// 入站引用的证书此前不可用而被 Builder 略去（文件丢了之后重新签发、启动时按磁盘补记），或者换 CA 后路径变了。
// Apply 按库里的状态整体生成配置、没变就什么也不做，所以对每次成功都检查是安全的；只在确有启用的入站引用这张证书时才 Apply，
// 几张证书同时成功只 Apply 一次。
type certLink struct {
	db    *store.DB
	core  applier
	delay time.Duration
	log   *slog.Logger

	mu      sync.Mutex
	pending map[int64]bool // 等着处理的证书 id
	kick    chan struct{}  // 有新的 pending；容量 1，多次通知合并成一个信号
}

func newCertLink(db *store.DB, core applier, log *slog.Logger) *certLink {
	return &certLink{db: db, core: core, delay: certApplyDelay, log: log, pending: map[int64]bool{}, kick: make(chan struct{}, 1)}
}

// CertObtained 记下证书并唤醒 Run，立即返回：调用它的是 cert.Service 消费事件的协程。
func (l *certLink) CertObtained(id int64) {
	l.mu.Lock()
	l.pending[id] = true
	l.mu.Unlock()
	select {
	case l.kick <- struct{}{}:
	default:
	}
}

// Run 处理签发成功的通知，直到 ctx 取消。失败只记日志（同一原因一次）、不重试，也不影响证书的状态：
// 运行中的配置会在下一次任何来源的 Apply 或面板重启时按库重新生成，届时自然包含这个入站。
func (l *certLink) Run(ctx context.Context) {
	fail := faillog.New(l.log, "apply sing-box config after a certificate was issued", "applied sing-box config after a certificate was issued")
	for {
		select {
		case <-ctx.Done():
			return
		case <-l.kick:
		}
		select { // 等一会儿，把这段时间里成功的其他证书一起处理
		case <-ctx.Done():
			return
		case <-time.After(l.delay):
		}
		l.mu.Lock()
		ids := l.pending
		l.pending = map[int64]bool{}
		l.mu.Unlock()
		if applied, err := l.apply(ctx, ids); applied || err != nil {
			fail.Report(err)
		}
	}
}

// apply 在一个写事务里看有没有启用的入站引用 ids 里的证书，有才 Apply（顺序：写锁 → Manager 的串行锁）。
func (l *certLink) apply(ctx context.Context, ids map[int64]bool) (applied bool, err error) {
	err = l.db.WithTx(ctx, func(q store.Querier) error {
		all, err := store.NewInbounds(q).List(ctx)
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(all, func(in inbound.Inbound) bool { return in.Enabled && ids[in.TLS.CertID] }) {
			return nil
		}
		applied = true
		return applyTo(l.core, q)(ctx)
	})
	return applied, err
}
