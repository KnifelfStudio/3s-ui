// Package secret 加密面板要存进数据库的第三方凭据（如 DNS 提供商的 API Token）。
// 威胁模型：数据库文件被单独拿走（备份泄露、误传）时拿不到凭据；主密钥文件与数据库在同一个数据目录里，
// 所以这防不了能读整个数据目录的人，只是不让凭据以明文躺在库里。
package secret

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
)

// KeySize 是主密钥的字节数（AES-256）。
const KeySize = 32

// Box 用 AES-256-GCM 加解密。零值不可用，用 New 构造。
type Box struct {
	aead cipher.AEAD
}

// New 用 key（必须是 KeySize 字节）建一个 Box。
func New(key []byte) (*Box, error) {
	if len(key) != KeySize {
		return nil, fmt.Errorf("secret: key must be %d bytes, got %d", KeySize, len(key))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("secret: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("secret: %w", err)
	}
	return &Box{aead: aead}, nil
}

// Seal 加密 plaintext，返回 nonce||密文。每次用新的随机 nonce，所以同一明文两次的结果不同。
// aad 是不加密但参与认证的上下文（如"这是哪个提供商的凭据"）：把一行的密文挪到另一行会打不开。
func (b *Box) Seal(plaintext, aad []byte) ([]byte, error) {
	nonce := make([]byte, b.aead.NonceSize(), b.aead.NonceSize()+len(plaintext)+b.aead.Overhead())
	if _, err := rand.Read(nonce); err != nil {
		return nil, fmt.Errorf("secret: nonce: %w", err)
	}
	return b.aead.Seal(nonce, nonce, plaintext, aad), nil
}

// ErrOpen 表示密文打不开：被篡改、密钥不对或 aad 不符。刻意不区分原因。
var ErrOpen = errors.New("secret: cannot decrypt (data corrupted, or the key file does not match)")

// Open 解密 Seal 的输出。
func (b *Box) Open(sealed, aad []byte) ([]byte, error) {
	n := b.aead.NonceSize()
	if len(sealed) < n+b.aead.Overhead() {
		return nil, ErrOpen
	}
	plain, err := b.aead.Open(nil, sealed[:n], sealed[n:], aad)
	if err != nil {
		return nil, ErrOpen
	}
	return plain, nil
}

// LoadOrCreateKey 读取 path 里的主密钥；文件不存在时生成随机密钥写进去（0600，O_EXCL：不会覆盖别人刚写的）。
// 文件长度不对一律报错而不是重新生成：悄悄换密钥会让库里已有的凭据全部作废。
// 备份与迁移数据目录时必须连这个文件一起带走。
func LoadOrCreateKey(path string) ([]byte, error) {
	key, err := os.ReadFile(path)
	if err == nil {
		if len(key) != KeySize {
			return nil, fmt.Errorf("secret: key file %s must be exactly %d bytes (got %d); restore it from backup", path, KeySize, len(key))
		}
		return key, nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("secret: read key file: %w", err)
	}
	key = make([]byte, KeySize)
	if _, err := rand.Read(key); err != nil {
		return nil, fmt.Errorf("secret: generate key: %w", err)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return LoadOrCreateKey(path) // 另一个进程抢先创建了
	}
	if err != nil {
		return nil, fmt.Errorf("secret: create key file: %w", err)
	}
	if _, err := f.Write(key); err != nil {
		f.Close()
		os.Remove(path) // 半截的密钥文件下次启动会被当成损坏
		return nil, fmt.Errorf("secret: write key file: %w", err)
	}
	if err := f.Close(); err != nil {
		os.Remove(path)
		return nil, fmt.Errorf("secret: write key file: %w", err)
	}
	return key, nil
}
