package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"golang.org/x/crypto/argon2"
)

// argonParams 是写进哈希里的 argon2id 参数。
type argonParams struct {
	memory  uint32 // KiB
	time    uint32
	threads uint8
}

// OWASP 推荐的 argon2id 最低配置（19 MiB、2 次迭代、1 线程）。内存取得不大，
// 是因为未登录的 /login 请求就会触发一次哈希，并发请求的内存开销要可控。
// 参数随哈希存储，将来调高默认值不会让旧哈希失效。
var defaultParams = argonParams{memory: 19 * 1024, time: 2, threads: 1}

const (
	saltLen = 16
	keyLen  = 32

	// 解析哈希时的上限，防止库里一条被破坏的记录让验证申请 GB 级内存。
	maxMemoryKiB = 1 << 20
	maxTime      = 64
	minSaltLen   = 8
	minKeyLen    = 16
)

var errInvalidHash = errors.New("invalid password hash")

// HashPassword 返回 PHC 格式的 argon2id 哈希：$argon2id$v=19$m=…,t=…,p=…$盐$密钥。
func HashPassword(password string) (string, error) {
	return hashPassword(password, defaultParams)
}

func hashPassword(password string, p argonParams) (string, error) {
	salt := make([]byte, saltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("generate salt: %w", err)
	}
	key := argon2.IDKey([]byte(password), salt, p.time, p.memory, p.threads, keyLen)
	enc := base64.RawStdEncoding
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, p.memory, p.time, p.threads, enc.EncodeToString(salt), enc.EncodeToString(key)), nil
}

// VerifyPassword 校验 password 是否匹配 encoded。哈希格式不合法时返回错误（区别于"密码不对"）。
func VerifyPassword(encoded, password string) (bool, error) {
	p, salt, want, err := decodeHash(encoded)
	if err != nil {
		return false, err
	}
	got := argon2.IDKey([]byte(password), salt, p.time, p.memory, p.threads, uint32(len(want)))
	return subtle.ConstantTimeCompare(got, want) == 1, nil
}

func decodeHash(encoded string) (p argonParams, salt, key []byte, err error) {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" {
		return p, nil, nil, fmt.Errorf("%w: not an argon2id PHC string", errInvalidHash)
	}
	if v, ok := strings.CutPrefix(parts[2], "v="); !ok || v != strconv.Itoa(argon2.Version) {
		return p, nil, nil, fmt.Errorf("%w: unsupported version %q", errInvalidHash, parts[2])
	}
	if p, err = parseParams(parts[3]); err != nil {
		return p, nil, nil, fmt.Errorf("%w: %w", errInvalidHash, err)
	}
	enc := base64.RawStdEncoding
	if salt, err = enc.DecodeString(parts[4]); err != nil || len(salt) < minSaltLen {
		return p, nil, nil, fmt.Errorf("%w: bad salt", errInvalidHash)
	}
	if key, err = enc.DecodeString(parts[5]); err != nil || len(key) < minKeyLen {
		return p, nil, nil, fmt.Errorf("%w: bad key", errInvalidHash)
	}
	return p, salt, key, nil
}

// parseParams 严格解析 "m=…,t=…,p=…"（三项必须齐全且不多）。
func parseParams(s string) (argonParams, error) {
	vals := map[string]uint64{}
	for _, kv := range strings.Split(s, ",") {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || (k != "m" && k != "t" && k != "p") {
			return argonParams{}, fmt.Errorf("bad parameter %q", kv)
		}
		n, err := strconv.ParseUint(v, 10, 32)
		if err != nil {
			return argonParams{}, fmt.Errorf("bad parameter %q", kv)
		}
		vals[k] = n
	}
	m, t, th := vals["m"], vals["t"], vals["p"]
	if len(vals) != 3 || t < 1 || t > maxTime || th < 1 || th > 255 || m < 8*th || m > maxMemoryKiB {
		return argonParams{}, fmt.Errorf("parameters out of range: %q", s)
	}
	return argonParams{memory: uint32(m), time: uint32(t), threads: uint8(th)}, nil
}
