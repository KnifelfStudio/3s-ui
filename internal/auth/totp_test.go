package auth

import (
	"encoding/base32"
	"net/url"
	"strings"
	"testing"
	"time"
)

// rfcSecret 是 RFC 4226/6238 附录里所有测试向量共用的密钥（ASCII "12345678901234567890"）。
var rfcSecret = []byte("12345678901234567890")

// RFC 4226 附录 D：HOTP（HMAC-SHA1，6 位），计数器 0..9。
func TestHOTPRFC4226Vectors(t *testing.T) {
	want := []string{"755224", "287082", "359152", "969429", "338314", "254676", "287922", "162583", "399871", "520489"}
	for counter, code := range want {
		if got := hotp(rfcSecret, uint64(counter), 6); got != code {
			t.Errorf("hotp(counter=%d) = %s, want %s", counter, got, code)
		}
	}
}

// RFC 6238 附录 B：SHA-1 的 8 位测试向量。这里同时验证时间到时间步的换算。
func TestTOTPRFC6238Vectors(t *testing.T) {
	tests := []struct {
		unix int64
		want string
	}{
		{59, "94287082"},
		{1111111109, "07081804"},
		{1111111111, "14050471"},
		{1234567890, "89005924"},
		{2000000000, "69279037"},
		{20000000000, "65353130"},
	}
	for _, tt := range tests {
		step := uint64(tt.unix / totpPeriod)
		if got := hotp(rfcSecret, step, 8); got != tt.want {
			t.Errorf("T=%d: 8-digit code = %s, want %s", tt.unix, got, tt.want)
		}
		// 面板用 6 位：就是同一个值的末 6 位。
		if got, want := hotp(rfcSecret, step, 6), tt.want[2:]; got != want {
			t.Errorf("T=%d: 6-digit code = %s, want %s", tt.unix, got, want)
		}
	}
}

func rfcSecretB32() string {
	return base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(rfcSecret)
}

// 时钟偏差窗口：当前步 ±1 可以通过，±2 不行；边界两侧各测一次。
func TestMatchTOTPSkewWindow(t *testing.T) {
	const cur = int64(1_000_000) // 当前时间步
	now := time.Unix(cur*totpPeriod+15, 0)
	codeAt := func(step int64) string { return hotp(rfcSecret, uint64(step), totpDigits) }

	tests := []struct {
		name     string
		code     string
		wantStep int64
		wantOK   bool
	}{
		{"current step", codeAt(cur), cur, true},
		{"previous step", codeAt(cur - 1), cur - 1, true},
		{"next step", codeAt(cur + 1), cur + 1, true},
		{"two steps behind", codeAt(cur - 2), 0, false},
		{"two steps ahead", codeAt(cur + 2), 0, false},
		{"spaces as shown by authenticator apps", codeAt(cur)[:3] + " " + codeAt(cur)[3:], cur, true},
		{"surrounding whitespace", " " + codeAt(cur) + "\n", cur, true},
		{"empty", "", 0, false},
		{"too short", codeAt(cur)[:5], 0, false},
		{"too long", codeAt(cur) + "0", 0, false},
		{"not digits", "abcdef", 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			step, ok, err := matchTOTP(rfcSecretB32(), tt.code, now, 0)
			if err != nil {
				t.Fatal(err)
			}
			if ok != tt.wantOK || step != tt.wantStep {
				t.Errorf("matchTOTP = (%d, %v), want (%d, %v)", step, ok, tt.wantStep, tt.wantOK)
			}
		})
	}
}

// 重放：已经接受过的时间步以及更早的步都不能再用，即使仍在偏差窗口内。
func TestMatchTOTPRejectsReplay(t *testing.T) {
	const cur = int64(1_000_000)
	now := time.Unix(cur*totpPeriod, 0)
	codeAt := func(step int64) string { return hotp(rfcSecret, uint64(step), totpDigits) }

	tests := []struct {
		name     string
		lastStep int64
		code     string
		wantOK   bool
	}{
		{"fresh step after an older one", cur - 1, codeAt(cur), true},
		{"same step as the last accepted", cur, codeAt(cur), false},
		{"older step inside the window", cur, codeAt(cur - 1), false},
		{"a later step in the window is still fine", cur, codeAt(cur + 1), true},
		{"future step already used", cur + 1, codeAt(cur + 1), false},
		{"future step used, current is now older", cur + 1, codeAt(cur), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, ok, err := matchTOTP(rfcSecretB32(), tt.code, now, tt.lastStep)
			if err != nil || ok != tt.wantOK {
				t.Errorf("matchTOTP = (_, %v, %v), want ok=%v", ok, err, tt.wantOK)
			}
		})
	}
}

func TestMatchTOTPBadSecret(t *testing.T) {
	if _, _, err := matchTOTP("not base32!", "123456", time.Unix(59, 0), 0); err == nil {
		t.Error("a secret that is not base32 must be an error, not a silent mismatch")
	}
}

func TestNewTOTPSecret(t *testing.T) {
	a, err := newTOTPSecret()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := newTOTPSecret()
	if a == b {
		t.Error("two secrets are identical")
	}
	raw, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(a)
	if err != nil || len(raw) != totpSecretBytes {
		t.Errorf("secret %q decodes to %d bytes (err %v), want %d", a, len(raw), err, totpSecretBytes)
	}
	if strings.ContainsAny(a, "=0189") {
		t.Errorf("secret %q contains characters outside the unpadded base32 alphabet", a)
	}
}

func TestTOTPURI(t *testing.T) {
	got := totpURI("JBSWY3DPEHPK3PXP", "a b@c")
	u, err := url.Parse(got)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if u.Scheme != "otpauth" || u.Host != "totp" {
		t.Errorf("uri = %s, want otpauth://totp/...", got)
	}
	if label, _ := url.PathUnescape(strings.TrimPrefix(u.EscapedPath(), "/")); label != "cantabox:a b@c" {
		t.Errorf("label = %q, want issuer:account", label)
	}
	for k, want := range map[string]string{
		"secret": "JBSWY3DPEHPK3PXP", "issuer": "cantabox", "algorithm": "SHA1", "digits": "6", "period": "30",
	} {
		if q.Get(k) != want {
			t.Errorf("%s = %q, want %q (uri %s)", k, q.Get(k), want, got)
		}
	}
}

// 用户名里的特殊字符必须被转义，否则标签会被截断或破坏 URI。
func TestTOTPURIEscapesAccount(t *testing.T) {
	for _, account := range []string{"admin", "a/b", "a?b#c", "名字", "a:b"} {
		u, err := url.Parse(totpURI("SECRET", account))
		if err != nil {
			t.Fatalf("%q: %v", account, err)
		}
		label, _ := url.PathUnescape(strings.TrimPrefix(u.EscapedPath(), "/"))
		if want := "cantabox:" + account; label != want || u.Query().Get("secret") != "SECRET" {
			t.Errorf("account %q: label = %q (query %v), want %q", account, label, u.Query(), want)
		}
	}
}
