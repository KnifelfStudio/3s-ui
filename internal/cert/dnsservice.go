package cert

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/KnifelfStudio/cantabox/internal/secret"
)

// DNS 提供商凭据的存取：全局一份（多张证书共用，证书只引用提供商 id），加密后存库，明文只在内存里短暂出现。
// 凭据绝不经 API 返回，列表只告诉前端每项"是否已设置"。

// DNSProviderStatus 是一家提供商的声明加上当前是否已配置。
type DNSProviderStatus struct {
	Spec       DNSProviderSpec
	Configured bool
	// Set 记录每个字段是否有值；只有"有没有"，没有值本身。
	Set map[string]bool
}

func (s *Service) spec(id string) (DNSProviderSpec, bool) {
	i := slices.IndexFunc(s.cfg.DNSProviders, func(p DNSProviderSpec) bool { return p.ID == id })
	if i < 0 {
		return DNSProviderSpec{}, false
	}
	return s.cfg.DNSProviders[i], true
}

// DNSCredentialKey 是 settings 表里存提供商 id 加密凭据的键。
func DNSCredentialKey(id string) string { return "cert.dns." + id }

func credentialsAAD(id string) []byte { return []byte("cert.dns:" + id) }

// credentials 读出并解密 spec 的凭据；没配置（或不完整）时 ok 为 false。
// 解不开（主密钥文件丢了或换了）按"没配置"处理并记一条警告：让管理员能重新填，而不是整个证书页报 500。
func (s *Service) credentials(ctx context.Context, spec DNSProviderSpec) (creds map[string]string, ok bool, err error) {
	sealed, found, err := s.cfg.Store.DNSCredentials(ctx, spec.ID)
	if err != nil || !found {
		return nil, false, err
	}
	plain, err := s.cfg.Secrets.Open(sealed, credentialsAAD(spec.ID))
	if err != nil {
		if errors.Is(err, secret.ErrOpen) {
			s.cfg.Log.Warn("stored DNS provider credentials cannot be decrypted, enter them again", "provider", spec.ID)
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("open %s credentials: %w", spec.ID, err)
	}
	if err := json.Unmarshal(plain, &creds); err != nil {
		return nil, false, fmt.Errorf("decode %s credentials: %w", spec.ID, err)
	}
	return creds, spec.complete(creds), nil
}

// configure 把 ACME 设置与全部已配置的提供商交给证书库。
func (s *Service) configure(ctx context.Context, settings Settings) error {
	dns := map[string]DNSProvider{}
	for _, spec := range s.cfg.DNSProviders {
		creds, ok, err := s.credentials(ctx, spec)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		p, err := spec.New(creds)
		if err != nil {
			return fmt.Errorf("build %s provider: %w", spec.ID, err)
		}
		dns[spec.ID] = p
	}
	if err := s.cfg.Backend.Configure(settings, dns); err != nil {
		return fmt.Errorf("apply ACME settings: %w", err)
	}
	return nil
}

// DNSProviders 列出可用的提供商及其配置情况。
func (s *Service) DNSProviders(ctx context.Context) ([]DNSProviderStatus, error) {
	out := make([]DNSProviderStatus, 0, len(s.cfg.DNSProviders))
	for _, spec := range s.cfg.DNSProviders {
		creds, ok, err := s.credentials(ctx, spec)
		if err != nil {
			return nil, err
		}
		st := DNSProviderStatus{Spec: spec, Configured: ok, Set: map[string]bool{}}
		for _, f := range spec.Fields {
			st.Set[f.ID] = creds[f.ID] != ""
		}
		out = append(out, st)
	}
	return out, nil
}

// SetDNSProvider 保存提供商的凭据：in 里的空字符串保持原值，非空才更换；首次保存时必填项都要有。
// 不联网验证（凭据对不对在签发时才会暴露）。保存后立刻让证书库采用，并让还没签出证书的 DNS-01 证书
// 用新凭据重试（否则它们要等 certmagic 退避到下一次才用得上改好的 Token）。
func (s *Service) SetDNSProvider(ctx context.Context, id string, in map[string]string) error {
	spec, ok := s.spec(id)
	if !ok {
		return ErrUnknownProvider
	}
	old, _, err := s.credentials(ctx, spec)
	if err != nil {
		return err
	}
	creds, err := spec.merge(old, in)
	if err != nil {
		return err
	}
	plain, err := json.Marshal(creds)
	if err != nil {
		return fmt.Errorf("encode credentials: %w", err)
	}
	sealed, err := s.cfg.Secrets.Seal(plain, credentialsAAD(id))
	if err != nil {
		return fmt.Errorf("seal credentials: %w", err)
	}
	if err := s.cfg.Store.SaveDNSCredentials(ctx, id, sealed); err != nil {
		return err
	}
	settings, err := s.Settings(ctx)
	if err != nil {
		return err
	}
	if err := s.configure(ctx, settings); err != nil {
		return err
	}
	certs, err := s.cfg.Store.List(ctx)
	if err != nil {
		return err
	}
	for _, c := range certs {
		if c.Challenge == ChallengeDNS01 && c.Provider == id && c.Status != StatusIssued {
			if err := s.cfg.Backend.Manage(c); err != nil {
				s.cfg.Log.Error("restart certificate management", "domain", c.Domain, "err", err)
			}
		}
	}
	return nil
}

// DeleteDNSProvider 清除提供商的凭据。还有 DNS-01 证书引用它时拒绝：续签会悄悄失败，直到证书过期才被发现。
func (s *Service) DeleteDNSProvider(ctx context.Context, id string) error {
	if _, ok := s.spec(id); !ok {
		return ErrUnknownProvider
	}
	certs, err := s.cfg.Store.List(ctx)
	if err != nil {
		return err
	}
	n := 0
	for _, c := range certs {
		if c.Challenge == ChallengeDNS01 && c.Provider == id {
			n++
		}
	}
	if n > 0 {
		return &ConflictError{Msg: fmt.Sprintf("%d certificate(s) still use this DNS provider, delete them first", n)}
	}
	if err := s.cfg.Store.DeleteDNSCredentials(ctx, id); err != nil {
		return err
	}
	settings, err := s.Settings(ctx)
	if err != nil {
		return err
	}
	return s.configure(ctx, settings)
}
