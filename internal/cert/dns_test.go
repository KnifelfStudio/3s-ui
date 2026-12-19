package cert

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/KnifelfStudio/cantabox/internal/secret"
	"github.com/libdns/libdns"
)

// fakeDNS 是不联网的 DNS 提供商。
type fakeDNS struct{ creds map[string]string }

func (fakeDNS) AppendRecords(context.Context, string, []libdns.Record) ([]libdns.Record, error) {
	return nil, errors.New("fakeDNS: not for real use")
}
func (fakeDNS) DeleteRecords(context.Context, string, []libdns.Record) ([]libdns.Record, error) {
	return nil, errors.New("fakeDNS: not for real use")
}

// twoFieldSpec 有一个必填的密码字段和一个可选字段，用来覆盖 merge 的各种情况。
var twoFieldSpec = DNSProviderSpec{
	ID: "fake", Name: "Fake",
	Fields: []DNSField{{ID: "token", Label: "Token", Secret: true, Required: true}, {ID: "note", Label: "Note"}},
	New:    func(c map[string]string) (DNSProvider, error) { return fakeDNS{c}, nil },
}

func TestRegistry(t *testing.T) {
	list := DNSProviders()
	if len(list) == 0 {
		t.Fatal("no providers registered")
	}
	var cf *DNSProviderSpec
	for i, p := range list {
		if p.ID == "cloudflare" {
			cf = &list[i]
		}
		if i > 0 && list[i-1].ID >= p.ID {
			t.Errorf("providers not sorted by id: %s before %s", list[i-1].ID, p.ID)
		}
	}
	if cf == nil {
		t.Fatal("cloudflare not registered")
	}
	if len(cf.Fields) != 1 || cf.Fields[0] != (DNSField{ID: "api_token", Label: "API Token", Secret: true, Required: true}) {
		t.Errorf("cloudflare fields = %+v", cf.Fields)
	}
	if p, err := cf.New(map[string]string{"api_token": "x"}); err != nil || p == nil {
		t.Errorf("cloudflare New = %v, %v", p, err)
	}
	// 修改返回值不影响注册表。
	list[0].ID = "mutated"
	if DNSProviders()[0].ID == "mutated" {
		t.Error("DNSProviders returned the registry slice itself")
	}

	for name, spec := range map[string]DNSProviderSpec{
		"重复":    registeredSpec(),
		"缺 id":  {Name: "x", Fields: twoFieldSpec.Fields, New: twoFieldSpec.New},
		"缺构造函数": {ID: "x", Name: "x", Fields: twoFieldSpec.Fields},
		"没有字段":  {ID: "x", Name: "x", New: twoFieldSpec.New},
		"字段缺标签": {ID: "x", Name: "x", Fields: []DNSField{{ID: "a"}}, New: twoFieldSpec.New},
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%s: registerDNSProvider did not panic", name)
				}
			}()
			registerDNSProvider(spec)
		}()
	}
}

func registeredSpec() DNSProviderSpec { return DNSProviders()[0] }

func TestSpecMerge(t *testing.T) {
	tests := []struct {
		name    string
		old, in map[string]string
		want    map[string]string
		wantErr string
	}{
		{name: "首次保存", in: map[string]string{"token": "abc"}, want: map[string]string{"token": "abc", "note": ""}},
		{name: "首次保存缺必填", in: map[string]string{"note": "n"}, wantErr: "token is required"},
		{name: "首次保存必填为空串", in: map[string]string{"token": ""}, wantErr: "token is required"},
		{name: "空串保持原值", old: map[string]string{"token": "old"}, in: map[string]string{"token": "", "note": "n"}, want: map[string]string{"token": "old", "note": "n"}},
		{name: "整个 body 为空保持原值", old: map[string]string{"token": "old"}, want: map[string]string{"token": "old", "note": ""}},
		{name: "更换", old: map[string]string{"token": "old", "note": "n"}, in: map[string]string{"token": "new"}, want: map[string]string{"token": "new", "note": "n"}},
		{name: "首尾空白被去掉", in: map[string]string{"token": "  abc\n"}, want: map[string]string{"token": "abc", "note": ""}},
		{name: "只有空白算保持原值", old: map[string]string{"token": "old"}, in: map[string]string{"token": "  "}, want: map[string]string{"token": "old", "note": ""}},
		{name: "未知字段", in: map[string]string{"token": "a", "zone_token": "b"}, wantErr: "unknown field"},
		{name: "中间有空格", in: map[string]string{"token": "a b"}, wantErr: "without spaces"},
		{name: "中间有换行", in: map[string]string{"token": "a\nb"}, wantErr: "without spaces"},
		{name: "控制字符", in: map[string]string{"token": "a\x00b"}, wantErr: "without spaces"},
		{name: "太长", in: map[string]string{"token": strings.Repeat("a", maxCredentialLen+1)}, wantErr: "at most"},
		{name: "旧值里已有的字段不会被未提交的清掉", old: map[string]string{"token": "old", "note": "keep"}, in: map[string]string{}, want: map[string]string{"token": "old", "note": "keep"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := twoFieldSpec.merge(tt.old, tt.in)
			if tt.wantErr != "" {
				var ie *InputError
				if !errors.As(err, &ie) || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want InputError containing %q", err, tt.wantErr)
				}
				// 错误信息不回显凭据的值。
				for _, v := range tt.in {
					if len(v) > 3 && strings.Contains(err.Error(), v) {
						t.Errorf("error %q echoes a submitted value", err)
					}
				}
				return
			}
			if err != nil || fmt.Sprint(got) != fmt.Sprint(tt.want) {
				t.Errorf("merge = %v, %v; want %v", got, err, tt.want)
			}
		})
	}
}

const testToken = "cf-TOKEN-1234567890-abcdef"

func dnsReady(t *testing.T) *fixture {
	t.Helper()
	fx := newFixture(t, &readyConf)
	if err := fx.svc.SetDNSProvider(context.Background(), "cloudflare", map[string]string{"api_token": testToken}); err != nil {
		t.Fatal(err)
	}
	return fx
}

func TestSetDNSProvider(t *testing.T) {
	ctx := context.Background()
	fx := newFixture(t, &readyConf)

	st, err := fx.svc.DNSProviders(ctx)
	if err != nil || len(st) != 1 || st[0].Spec.ID != "cloudflare" || st[0].Configured || st[0].Set["api_token"] {
		t.Fatalf("initial = %+v, %v", st, err)
	}

	var ie *InputError
	if err := fx.svc.SetDNSProvider(ctx, "cloudflare", nil); !errors.As(err, &ie) {
		t.Errorf("first save without token: err = %v, want InputError", err)
	}
	if err := fx.svc.SetDNSProvider(ctx, "cloudflare", map[string]string{"api_token": "a b"}); !errors.As(err, &ie) {
		t.Errorf("token with a space: err = %v, want InputError", err)
	}
	if err := fx.svc.SetDNSProvider(ctx, "cloudflare", map[string]string{"nope": "x"}); !errors.As(err, &ie) {
		t.Errorf("unknown field: err = %v, want InputError", err)
	}
	if err := fx.svc.SetDNSProvider(ctx, "route53", map[string]string{"api_token": "x"}); !errors.Is(err, ErrUnknownProvider) {
		t.Errorf("unknown provider: err = %v, want ErrUnknownProvider", err)
	}
	if len(fx.store.creds) != 0 || len(fx.be.configured) != 0 {
		t.Fatalf("a rejected save stored or applied something: %v, %d", fx.store.creds, len(fx.be.configured))
	}

	if err := fx.svc.SetDNSProvider(ctx, "cloudflare", map[string]string{"api_token": testToken}); err != nil {
		t.Fatal(err)
	}
	// 库里只有密文：不含明文，也不含字段名。
	sealed := fx.store.creds["cloudflare"]
	if len(sealed) == 0 || bytes.Contains(sealed, []byte(testToken)) || bytes.Contains(sealed, []byte("api_token")) {
		t.Errorf("stored value is not an opaque ciphertext: %q", sealed)
	}
	// 证书库拿到了这家提供商；日志里没有 Token。
	if got := fx.be.dns[len(fx.be.dns)-1]; got["cloudflare"] == nil || len(got) != 1 {
		t.Errorf("backend providers = %v", got)
	}
	if strings.Contains(fx.logs.String(), testToken) {
		t.Error("the token is in the log")
	}
	st, _ = fx.svc.DNSProviders(ctx)
	if !st[0].Configured || !st[0].Set["api_token"] {
		t.Errorf("after save = %+v", st[0])
	}
	if strings.Contains(fmt.Sprintf("%+v", st), testToken) {
		t.Error("the status carries the token")
	}

	// 空串保持原值：密文可以变（新 nonce），解出来仍是原来的 Token。
	if err := fx.svc.SetDNSProvider(ctx, "cloudflare", map[string]string{"api_token": ""}); err != nil {
		t.Fatal(err)
	}
	creds, ok, _ := fx.svc.credentials(ctx, st[0].Spec)
	if !ok || creds["api_token"] != testToken {
		t.Errorf("empty value did not keep the token: %v", creds)
	}
	// 显式给出新值才更换。
	if err := fx.svc.SetDNSProvider(ctx, "cloudflare", map[string]string{"api_token": "new-token"}); err != nil {
		t.Fatal(err)
	}
	if creds, _, _ = fx.svc.credentials(ctx, st[0].Spec); creds["api_token"] != "new-token" {
		t.Errorf("token not replaced: %v", creds)
	}
}

// 主密钥文件丢了或换了：库里的凭据打不开，按"没配置"处理，管理员可以重新填，列表不报 500。
func TestDNSCredentialsUndecryptable(t *testing.T) {
	ctx := context.Background()
	fx := dnsReady(t)
	other, _ := secret.New(bytes.Repeat([]byte{9}, secret.KeySize))
	fx.svc.cfg.Secrets = other

	st, err := fx.svc.DNSProviders(ctx)
	if err != nil || st[0].Configured {
		t.Fatalf("DNSProviders = %+v, %v; want unconfigured without error", st, err)
	}
	if _, err := fx.svc.Create(ctx, NewCert{Domain: "a.example.com", Challenge: ChallengeDNS01}); !errors.Is(err, ErrDNSProviderNotConfigured) {
		t.Errorf("Create err = %v, want ErrDNSProviderNotConfigured", err)
	}
	if err := fx.svc.SetDNSProvider(ctx, "cloudflare", map[string]string{"api_token": "fresh"}); err != nil {
		t.Errorf("re-entering the token failed: %v", err)
	}
	if st, _ = fx.svc.DNSProviders(ctx); !st[0].Configured {
		t.Error("not configured after re-entering the token")
	}
	if !strings.Contains(fx.logs.String(), "cannot be decrypted") {
		t.Error("no warning about undecryptable credentials")
	}
}

// 密文绑定提供商：把一家的密文挪到另一家的键下打不开。
func TestDNSCredentialsBoundToProvider(t *testing.T) {
	ctx := context.Background()
	fx := dnsReady(t)
	fx.svc.cfg.DNSProviders = append(fx.svc.cfg.DNSProviders, twoFieldSpec)
	fx.store.creds["fake"] = fx.store.creds["cloudflare"]
	st, err := fx.svc.DNSProviders(ctx)
	if err != nil || !st[0].Configured || st[1].Configured {
		t.Errorf("statuses = %+v, %v", st, err)
	}
}

func TestCreateChallenge(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name       string
		configured bool
		in         NewCert
		wantErr    string // 空表示成功
		wantKind   string // "input" | "conflict" | "notconfigured"
		want       Cert   // 成功时比较 Domain、Challenge、Provider
	}{
		{name: "缺省是 http-01", configured: true, in: NewCert{Domain: "a.example.com"}, want: Cert{Domain: "a.example.com", Challenge: ChallengeHTTP01}},
		{name: "显式 http-01", in: NewCert{Domain: "a.example.com", Challenge: "http-01"}, want: Cert{Domain: "a.example.com", Challenge: ChallengeHTTP01}},
		{name: "dns-01 缺省取已配置的提供商", configured: true, in: NewCert{Domain: "a.example.com", Challenge: "dns-01"}, want: Cert{Domain: "a.example.com", Challenge: ChallengeDNS01, Provider: "cloudflare"}},
		{name: "dns-01 显式提供商", configured: true, in: NewCert{Domain: "a.example.com", Challenge: "dns-01", Provider: "cloudflare"}, want: Cert{Domain: "a.example.com", Challenge: ChallengeDNS01, Provider: "cloudflare"}},
		{name: "泛域名 + dns-01", configured: true, in: NewCert{Domain: "*.Example.com", Challenge: "dns-01"}, want: Cert{Domain: "*.example.com", Challenge: ChallengeDNS01, Provider: "cloudflare"}},
		{name: "泛域名缺省验证方式被拒", configured: true, in: NewCert{Domain: "*.example.com"}, wantKind: "input", wantErr: "wildcard certificates can only be validated with DNS-01"},
		{name: "泛域名 + http-01 被拒", configured: true, in: NewCert{Domain: "*.example.com", Challenge: "http-01"}, wantKind: "input", wantErr: "wildcard"},
		{name: "泛域名位置不对", configured: true, in: NewCert{Domain: "a.*.example.com", Challenge: "dns-01"}, wantKind: "input", wantErr: "leftmost"},
		{name: "未知验证方式", configured: true, in: NewCert{Domain: "a.example.com", Challenge: "tls-alpn-01"}, wantKind: "input", wantErr: "unknown validation method"},
		{name: "http-01 带提供商被拒", configured: true, in: NewCert{Domain: "a.example.com", Provider: "cloudflare"}, wantKind: "input", wantErr: "only applies to DNS-01"},
		{name: "未知提供商", configured: true, in: NewCert{Domain: "a.example.com", Challenge: "dns-01", Provider: "route53"}, wantKind: "input", wantErr: "unknown DNS provider"},
		{name: "dns-01 没配置凭据", in: NewCert{Domain: "a.example.com", Challenge: "dns-01"}, wantKind: "notconfigured"},
		{name: "dns-01 指定的提供商没配置凭据", in: NewCert{Domain: "a.example.com", Challenge: "dns-01", Provider: "cloudflare"}, wantKind: "notconfigured"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fx := newFixture(t, &readyConf)
			if tt.configured {
				if err := fx.svc.SetDNSProvider(ctx, "cloudflare", map[string]string{"api_token": testToken}); err != nil {
					t.Fatal(err)
				}
			}
			c, err := fx.svc.Create(ctx, tt.in)
			switch tt.wantKind {
			case "":
				if err != nil {
					t.Fatal(err)
				}
				if c.Domain != tt.want.Domain || c.Challenge != tt.want.Challenge || c.Provider != tt.want.Provider || c.Status != StatusPending {
					t.Errorf("created = %+v, want %+v", c, tt.want)
				}
				// 交给后端托管的就是这个验证方式与提供商。
				if m := fx.be.managedAs; len(m) != 1 || m[0].Challenge != tt.want.Challenge || m[0].Provider != tt.want.Provider {
					t.Errorf("managed = %+v", m)
				}
				stored, _ := fx.svc.Get(ctx, c.ID)
				if stored.Challenge != tt.want.Challenge || stored.Provider != tt.want.Provider {
					t.Errorf("stored = %+v", stored)
				}
				return
			case "input":
				var ie *InputError
				if !errors.As(err, &ie) || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want InputError containing %q", err, tt.wantErr)
				}
			case "notconfigured":
				if !errors.Is(err, ErrDNSProviderNotConfigured) {
					t.Fatalf("err = %v, want ErrDNSProviderNotConfigured", err)
				}
			}
			if len(fx.store.certs) != 0 || len(fx.be.managed) != 0 {
				t.Errorf("a rejected request created %+v / managed %v", fx.store.certs, fx.be.managed)
			}
		})
	}
}

// *.a.com 与 a.com 是两张不同的证书，不算重复；同一个泛域名再申请才是 409。
func TestWildcardIsNotDuplicateOfRoot(t *testing.T) {
	ctx := context.Background()
	fx := dnsReady(t)
	if _, err := fx.svc.Create(ctx, NewCert{Domain: "example.com"}); err != nil {
		t.Fatal(err)
	}
	if _, err := fx.svc.Create(ctx, NewCert{Domain: "*.example.com", Challenge: ChallengeDNS01}); err != nil {
		t.Fatalf("wildcard next to its root: %v", err)
	}
	var ce *ConflictError
	if _, err := fx.svc.Create(ctx, NewCert{Domain: "*.EXAMPLE.com", Challenge: ChallengeDNS01}); !errors.As(err, &ce) {
		t.Errorf("duplicate wildcard err = %v, want ConflictError", err)
	}
}

// ACME 没就绪时先报 acme_not_configured，不会因为提供商而改口。
func TestCreateChecksACMEBeforeProvider(t *testing.T) {
	fx := newFixture(t, nil)
	if _, err := fx.svc.Create(context.Background(), NewCert{Domain: "a.example.com", Challenge: ChallengeDNS01}); !errors.Is(err, ErrACMENotConfigured) {
		t.Errorf("err = %v, want ErrACMENotConfigured", err)
	}
}

func TestDeleteDNSProvider(t *testing.T) {
	ctx := context.Background()
	fx := dnsReady(t)
	c, err := fx.svc.Create(ctx, NewCert{Domain: "*.example.com", Challenge: ChallengeDNS01})
	if err != nil {
		t.Fatal(err)
	}
	var ce *ConflictError
	if err := fx.svc.DeleteDNSProvider(ctx, "cloudflare"); !errors.As(err, &ce) {
		t.Fatalf("delete while referenced: err = %v, want ConflictError", err)
	}
	if len(fx.store.creds) != 1 {
		t.Error("credentials were deleted despite the conflict")
	}
	// http-01 证书不引用提供商，不挡删除。
	if err := fx.svc.Delete(ctx, c.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := fx.svc.Create(ctx, NewCert{Domain: "a.example.com"}); err != nil {
		t.Fatal(err)
	}
	if err := fx.svc.DeleteDNSProvider(ctx, "route53"); !errors.Is(err, ErrUnknownProvider) {
		t.Errorf("unknown provider: err = %v", err)
	}
	if err := fx.svc.DeleteDNSProvider(ctx, "cloudflare"); err != nil {
		t.Fatal(err)
	}
	if len(fx.store.creds) != 0 {
		t.Error("credentials still stored")
	}
	if last := fx.be.dns[len(fx.be.dns)-1]; len(last) != 0 {
		t.Errorf("backend still has providers: %v", last)
	}
	// 已经没有也不是错误。
	if err := fx.svc.DeleteDNSProvider(ctx, "cloudflare"); err != nil {
		t.Errorf("second delete: %v", err)
	}
}

// 更新凭据后，还没签出证书的 DNS-01 证书用新凭据重试；已签发的、别家的、HTTP-01 的不动。
func TestSetDNSProviderRestartsPending(t *testing.T) {
	ctx := context.Background()
	fx := dnsReady(t)
	fx.store.certs = []Cert{
		{ID: 1, Domain: "a.example.com", Challenge: ChallengeDNS01, Provider: "cloudflare", Status: StatusFailed},
		{ID: 2, Domain: "b.example.com", Challenge: ChallengeDNS01, Provider: "cloudflare", Status: StatusIssued},
		{ID: 3, Domain: "c.example.com", Challenge: ChallengeHTTP01, Status: StatusFailed},
		{ID: 4, Domain: "d.example.com", Challenge: ChallengeDNS01, Provider: "other", Status: StatusFailed},
		{ID: 5, Domain: "*.example.com", Challenge: ChallengeDNS01, Provider: "cloudflare", Status: StatusPending},
	}
	fx.be.managed, fx.be.managedAs = nil, nil
	if err := fx.svc.SetDNSProvider(ctx, "cloudflare", map[string]string{"api_token": "fixed-token"}); err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(fx.be.managed); got != "[a.example.com *.example.com]" {
		t.Errorf("restarted = %s", got)
	}
}
