package auth

import "time"

// TOTPCodeAt 让 auth_test 包里的测试算出某个时刻的验证码，不必把它导出给生产代码。
func TOTPCodeAt(secretB32 string, at time.Time) string {
	secret, err := totpEncoding.DecodeString(secretB32)
	if err != nil {
		panic(err)
	}
	return hotp(secret, uint64(at.Unix()/totpPeriod), totpDigits)
}
