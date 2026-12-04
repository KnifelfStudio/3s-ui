// Package user 管理使用代理的用户：账号、配额与到期设置，以及他们在各入站下的凭据。
// 这里只表达"谁能用哪些入站、凭据是什么"，凭据怎样写进 sing-box 配置由 core.Builder 决定。
package user

import (
	"errors"
	"time"
)

// User 是一个用户。
//
// Suspended 是存库的：配额判定（Enforce）算出的暂停原因，与管理员的 Enabled 开关无关，条件消失时自动恢复。
// Used 与 State 不存库：Service 在返回用户时按当前时间与流量算出（Evaluate），store 读出来时是零值。
type User struct {
	ID         int64
	Name       string
	Enabled    bool
	QuotaBytes int64      // 每个周期的流量配额，0 表示不限
	ExpiresAt  *time.Time // nil 表示永不过期
	ResetDay   int        // 每月几号重置流量：0 表示不重置，1–31
	SubToken   string     // 订阅地址里的令牌；创建时生成，之后只有 subscription 的重置会换掉它
	InboundIDs []int64    // 已绑定的入站，按 id 升序
	CreatedAt  time.Time

	Suspended Suspension
	Used      int64 // 本周期已用（上行 + 下行）
	State     State
}

// Input 是创建和编辑用户时提交的内容。ID、启用状态、订阅令牌和创建时间由 Service 决定。
type Input struct {
	Name       string
	QuotaBytes int64
	ExpiresAt  *time.Time
	ResetDay   int
	InboundIDs []int64
	// DefaultPassword 是手填的统一密码：这次新绑定的、用密码登录的入站都用它，空串表示各自随机生成。
	DefaultPassword string
	// Credentials 是对单个入站手填的 UUID 或密码，优先于 DefaultPassword；对已绑定的入站表示替换（客户端要更新），
	// 没有列出的已绑定入站保持原凭据。
	Credentials []CredentialInput
}

// CredentialInput 是对一个入站手填的凭据，空串表示没填。
type CredentialInput struct {
	InboundID int64
	UUID      string
	Password  string
}

// Credential 是用户在一个入站下的登录凭据。各协议用到的字段不同（见 NewCredential），不用的为空串。
type Credential struct {
	UUID     string
	Password string
}

// Binding 是一条"用户在入站下的凭据"。
type Binding struct {
	UserID int64
	// UserName 是用户的名称，也是用户在 sing-box 配置里的用户名（见 normalize 对名称字符的限制）。
	UserName  string
	InboundID int64
	Credential
}

// InputError 表示请求的内容不合法，Msg 可以直接给用户看。httpapi 映射成 400。
type InputError struct{ Msg string }

func (e *InputError) Error() string { return e.Msg }

func invalid(msg string) error { return &InputError{Msg: msg} }

// ConflictError 表示与已有用户冲突（名称重复）。httpapi 映射成 409。
type ConflictError struct{ Msg string }

func (e *ConflictError) Error() string { return e.Msg }

// ErrNotFound 表示没有这个用户。
var ErrNotFound = errors.New("user not found")
