package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// TOTP 参数取验证器 App（Google Authenticator、1Password、Authy 等）通用的默认值：
// SHA-1、6 位、30 秒一步。改任何一项都会让一部分 App 扫码后算出不同的验证码。
// SHA-1 在这里用作 HMAC 的底层哈希，不受其碰撞攻击影响。
//
// 自己实现而不引入第三方库：算法本身只有 HOTP 的十几行，依赖标准库的 crypto/hmac，
// 并且有 RFC 4226/6238 的官方测试向量兜底。
const (
	totpIssuer      = "CantaBox"
	totpDigits      = 6
	totpPeriod      = 30 // 秒
	totpSkew        = 1  // 接受当前时间步前后各 1 步，容忍手机与服务器之间的时钟误差
	totpSecretBytes = 20 // RFC 4226 建议 160 位
)

// 验证器 App 要求不带填充的 base32。
var totpEncoding = base32.StdEncoding.WithPadding(base32.NoPadding)

func newTOTPSecret() (string, error) {
	b := make([]byte, totpSecretBytes)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate totp secret: %w", err)
	}
	return totpEncoding.EncodeToString(b), nil
}

// totpURI 是验证器 App 扫码导入用的 otpauth:// 链接。issuer 同时出现在标签和参数里，
// 这是 Key URI 格式的推荐写法（旧版 App 只认标签）。
func totpURI(secret, account string) string {
	q := url.Values{
		"secret":    {secret},
		"issuer":    {totpIssuer},
		"algorithm": {"SHA1"},
		"digits":    {fmt.Sprint(totpDigits)},
		"period":    {fmt.Sprint(totpPeriod)},
	}
	// PathEscape 而不是 url.URL.Path：用户名里若有 "/"，后者不会转义，会把标签截成两段。
	return "otpauth://totp/" + url.PathEscape(totpIssuer+":"+account) + "?" + q.Encode()
}

// hotp 是 RFC 4226 的 HOTP（HMAC-SHA1 + 动态截断），digits 最大 9。
func hotp(secret []byte, counter uint64, digits int) string {
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], counter)
	mac := hmac.New(sha1.New, secret)
	mac.Write(msg[:])
	sum := mac.Sum(nil)

	off := sum[len(sum)-1] & 0x0f
	bin := binary.BigEndian.Uint32(sum[off:off+4]) & 0x7fffffff
	mod := uint32(1)
	for range digits {
		mod *= 10
	}
	return fmt.Sprintf("%0*d", digits, bin%mod)
}

// matchTOTP 判断 code 是否是 now 前后 totpSkew 步内某一步的验证码，并且该步晚于 lastStep（已用过的步一律拒绝，
// 防止验证码被截获后在 30–90 秒内重放）。返回匹配的时间步。
//
// 偏差窗口内的每一步都要比较，不因为先匹配上就提前返回，避免响应时间泄露"匹配的是哪一步"。
// secret 解码失败（库里的值被破坏）返回错误，区别于"验证码不对"。
func matchTOTP(secretB32, code string, now time.Time, lastStep int64) (step int64, ok bool, err error) {
	secret, err := totpEncoding.DecodeString(secretB32)
	if err != nil {
		return 0, false, fmt.Errorf("decode totp secret: %w", err)
	}
	code = strings.Join(strings.Fields(code), "") // 验证器 App 常把 123456 显示成 "123 456"

	cur := now.Unix() / totpPeriod
	for s := cur - totpSkew; s <= cur+totpSkew; s++ {
		if subtle.ConstantTimeCompare([]byte(hotp(secret, uint64(s), totpDigits)), []byte(code)) == 1 && s > lastStep {
			step, ok = s, true
		}
	}
	return step, ok, nil
}
