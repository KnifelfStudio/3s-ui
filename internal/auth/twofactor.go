package auth

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
)

// 两步验证相关的错误，由 httpapi 映射成状态码。
var (
	// ErrTOTPRequired：用户名和密码都对，但开启了两步验证而请求没带验证码。
	ErrTOTPRequired = errors.New("two-factor code required")
	// ErrInvalidCode：确认开启两步验证时验证码不对。
	ErrInvalidCode = errors.New("invalid two-factor code")
)

// TwoFactorSetup 是开启两步验证第一步的结果：交给验证器 App 的密钥及其 otpauth:// 链接。
type TwoFactorSetup struct {
	Secret string
	URI    string
}

// LogValue 让密钥即使被误传给日志也不会带出来（与 Credentials 同理）。
func (t TwoFactorSetup) LogValue() slog.Value { return slog.StringValue("[redacted]") }

// TwoFactorEnabled 报告两步验证是否已开启（只生成了密钥、还没确认的不算）。
func (s *Service) TwoFactorEnabled(ctx context.Context) (bool, error) {
	admin, err := s.loadAdmin(ctx)
	if err != nil {
		return false, err
	}
	return admin.TOTP.Enabled, nil
}

// SetupTwoFactor 是开启的第一步：生成新密钥并存为"待确认"。在 ConfirmTwoFactor 成功之前，
// 登录和其他一切行为都不变；重复调用会换一个新密钥，之前扫的作废。
// 已开启时拒绝，必须先停用：否则一次误操作就会换掉正在用的密钥。
func (s *Service) SetupTwoFactor(ctx context.Context) (TwoFactorSetup, error) {
	admin, err := s.loadAdmin(ctx)
	if err != nil {
		return TwoFactorSetup{}, err
	}
	if admin.TOTP.Enabled {
		return TwoFactorSetup{}, &InputError{Msg: "two-factor authentication is already enabled"}
	}
	secret, err := newTOTPSecret()
	if err != nil {
		return TwoFactorSetup{}, err
	}
	if err := s.admins.SetTOTP(ctx, TOTP{Secret: secret}); err != nil {
		return TwoFactorSetup{}, fmt.Errorf("store pending totp secret: %w", err)
	}
	return TwoFactorSetup{Secret: secret, URI: totpURI(secret, admin.Username)}, nil
}

// ConfirmTwoFactor 是开启的第二步：验证码对得上待确认的密钥才真正开启。
// 这证明用户的验证器确实拿到了密钥；否则一次手滑就会把自己锁在门外。
// 确认用的验证码所在的时间步同时记为已使用，不能马上再拿它登录。
func (s *Service) ConfirmTwoFactor(ctx context.Context, code string) error {
	admin, err := s.loadAdmin(ctx)
	if err != nil {
		return err
	}
	if admin.TOTP.Enabled {
		return &InputError{Msg: "two-factor authentication is already enabled"}
	}
	if admin.TOTP.Secret == "" {
		return &InputError{Msg: "no pending two-factor setup, request a new secret first"}
	}
	step, ok, err := matchTOTP(admin.TOTP.Secret, code, s.now(), 0)
	if err != nil {
		return err
	}
	if !ok {
		return ErrInvalidCode
	}
	if err := s.admins.SetTOTP(ctx, TOTP{Secret: admin.TOTP.Secret, Enabled: true, LastStep: step}); err != nil {
		return fmt.Errorf("enable totp: %w", err)
	}
	s.log.Info("two-factor authentication enabled")
	return nil
}

// DisableTwoFactor 关闭两步验证。
func (s *Service) DisableTwoFactor(ctx context.Context) error {
	admin, err := s.loadAdmin(ctx)
	if err != nil {
		return err
	}
	if !admin.TOTP.Enabled {
		return &InputError{Msg: "two-factor authentication is not enabled"}
	}
	if err := s.admins.SetTOTP(ctx, TOTP{}); err != nil {
		return fmt.Errorf("disable totp: %w", err)
	}
	s.log.Info("two-factor authentication disabled")
	return nil
}

func (s *Service) loadAdmin(ctx context.Context) (Admin, error) {
	admin, ok, err := s.admins.Get(ctx)
	if err != nil {
		return Admin{}, fmt.Errorf("load admin: %w", err)
	}
	if !ok {
		return Admin{}, errors.New("no admin account")
	}
	return admin, nil
}
