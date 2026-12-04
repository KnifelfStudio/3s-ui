package inbound

import (
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"fmt"
)

// Reality 的密钥是 X25519，按 sing-box 的约定用不带填充的 URL-safe base64 表示。
var keyEncoding = base64.RawURLEncoding

// newRealityPrivateKey 生成一把新的 Reality 私钥。
func newRealityPrivateKey() (string, error) {
	k, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return "", fmt.Errorf("generate reality key: %w", err)
	}
	return keyEncoding.EncodeToString(k.Bytes()), nil
}

// realityPublicKey 由私钥推出公钥；私钥不是合法的 X25519 密钥时返回错误。
func realityPublicKey(private string) (string, error) {
	raw, err := keyEncoding.DecodeString(private)
	if err != nil {
		return "", err
	}
	k, err := ecdh.X25519().NewPrivateKey(raw)
	if err != nil {
		return "", err
	}
	return keyEncoding.EncodeToString(k.PublicKey().Bytes()), nil
}

// randomHex 返回 n 个随机字节的十六进制表示（长度 2n）。
func randomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("random bytes: %w", err)
	}
	return hex.EncodeToString(b), nil
}
