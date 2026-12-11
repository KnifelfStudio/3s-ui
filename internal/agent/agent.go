// Package agent 是诊断助手的 AI 对话：AI 设置、OpenAI 兼容的客户端、只读工具与调用循环。
// 发给模型的一切都从这里出去：工具结果按允许清单逐字段构造，日志与错误原文先打码。
// 数据经 Panel 接口取得（由 app 装配）；这个包不修改面板的任何配置，模型唯一能写的是记忆（memory.go）。
package agent

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/netip"
	"sync"
	"time"
)

// Private 是打码要认得的东西：哪些要换掉（用户名），哪些不换（管理员自己的域名与本机地址）。
type Private struct {
	Users map[int64]string // 用户 id → 名称
	Hosts []string         // 管理员自己的域名（面板基础域名、节点地址、证书域名），可以是 *.x
	Local []netip.Addr     // 本机地址
}

// Store 是读写设置所需的最小能力，*store.Settings 满足。
type Store interface {
	Get(ctx context.Context, key string) (string, error)
	Set(ctx context.Context, key, value string) error
}

// Sealer 加解密 API Key，由 *secret.Box 实现。
type Sealer interface {
	Seal(plaintext, aad []byte) ([]byte, error)
	Open(sealed, aad []byte) ([]byte, error)
}

// Config 是 Service 的依赖。
type Config struct {
	Store   Store
	Secrets Sealer
	Panel   Panel        // 工具查的数据
	HTTP    *http.Client // 调模型接口用，缺省超时 120 秒
	Now     func() time.Time
	Log     *slog.Logger // 缺省丢弃
	// Guide 是使用指南，DiagCopy 是体检原因码的文案表（前端那份），都原样放进系统提示词。
	Guide, DiagCopy string
}

// Service 保存 AI 设置与记忆，回答对话。它不留对话状态。
type Service struct {
	cfg   Config
	mu    sync.Mutex // 记忆的读改写
	tried time.Time  // 上次尝试整理记忆的时间
}

func New(cfg Config) (*Service, error) {
	if cfg.Store == nil || cfg.Secrets == nil || cfg.Panel == nil {
		return nil, errors.New("agent: Store, Secrets and Panel are required")
	}
	if cfg.HTTP == nil {
		cfg.HTTP = &http.Client{Timeout: 120 * time.Second}
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Log == nil {
		cfg.Log = slog.New(slog.DiscardHandler)
	}
	return &Service{cfg: cfg}, nil
}

// InputError 表示提交的内容不合法，Msg 可以直接给用户看。
type InputError struct{ Msg string }

func (e *InputError) Error() string { return e.Msg }
