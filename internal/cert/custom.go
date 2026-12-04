package cert

import (
	"context"
	"crypto"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// 管理员上传的自有证书（3.5）。它们不交给 certmagic：面板不续签，只校验、落盘、记录，
// 文件放在 <证书目录>/custom/<id>/，入站与面板 HTTPS 像 ACME 证书一样按 id 引用它。

const (
	// maxPEMBytes 限制每一段 PEM 的大小：一条完整的证书链加私钥只有几 KB。
	maxPEMBytes = 64 << 10
	// maxChainCerts 是证书链里最多几张证书（叶子 + 中间证书，可能带根）。
	maxChainCerts = 8
)

// customPair 是校验过的一对证书链与私钥。
type customPair struct {
	names    []string // 证书覆盖的域名（规范化、去重，按证书里的顺序）
	notAfter time.Time
	// 重新编码过的 PEM：链里只有 CERTIFICATE 块，私钥只有那一个块、没有头部；输入里 PEM 之外的文字不会落盘。
	certPEM, keyPEM []byte
}

// parseCustom 校验上传的证书链与私钥：PEM 能解析、私钥没加密且与叶子证书配对、叶子在前且每张都由下一张签发、
// 叶子在 now 时有效、证书里有可用的域名。私钥只写不读，所以错误信息只说原因的类别，从不带输入的片段。
func parseCustom(certPEM, keyPEM string, now time.Time) (customPair, error) {
	if len(certPEM) > maxPEMBytes || len(keyPEM) > maxPEMBytes {
		return customPair{}, invalid("the certificate or the private key is too large")
	}
	chain, err := parseChain([]byte(certPEM))
	if err != nil {
		return customPair{}, err
	}
	key, keyBlock, err := parseKey([]byte(keyPEM))
	if err != nil {
		return customPair{}, err
	}
	leaf := chain[0]
	if !keyMatches(key, leaf) {
		if slices.ContainsFunc(chain[1:], func(c *x509.Certificate) bool { return keyMatches(key, c) }) {
			return customPair{}, invalid("the certificate matching the private key must come first in the chain, followed by its issuers")
		}
		return customPair{}, invalid("the private key does not match the certificate")
	}
	for i := 0; i+1 < len(chain); i++ {
		if chain[i].CheckSignatureFrom(chain[i+1]) != nil {
			return customPair{}, invalid("certificate %d in the chain is not signed by the one after it; order the chain from the leaf up to the root", i+1)
		}
	}
	switch {
	case now.Before(leaf.NotBefore):
		return customPair{}, invalid("the certificate is not valid yet (valid from %s)", leaf.NotBefore.UTC().Format(time.RFC3339))
	case !now.Before(leaf.NotAfter):
		return customPair{}, invalid("the certificate expired at %s", leaf.NotAfter.UTC().Format(time.RFC3339))
	}
	// 只认 SAN：客户端早就不看通用名（Go 1.15 起、浏览器更早）。不合规的 SAN 跳过，剩下的才算数。
	var names []string
	for _, n := range leaf.DNSNames {
		if d, err := NormalizeDomain(n); err == nil && !slices.Contains(names, d) {
			names = append(names, d)
		}
	}
	if len(names) == 0 {
		return customPair{}, invalid("the certificate has no usable DNS names in its subject alternative names (the common name alone is not accepted)")
	}
	var out []byte
	for _, c := range chain {
		out = append(out, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: c.Raw})...)
	}
	return customPair{
		names: names, notAfter: leaf.NotAfter.UTC(), certPEM: out,
		keyPEM: pem.EncodeToMemory(&pem.Block{Type: keyBlock.Type, Bytes: keyBlock.Bytes}),
	}, nil
}

// parseChain 读出证书字段里的全部证书，叶子在前。
func parseChain(data []byte) ([]*x509.Certificate, error) {
	var chain []*x509.Certificate
	for {
		var b *pem.Block
		if b, data = pem.Decode(data); b == nil {
			break
		}
		if strings.Contains(b.Type, "PRIVATE KEY") {
			return nil, invalid("the certificate field contains a private key; paste it into the private key field")
		}
		if b.Type != "CERTIFICATE" {
			return nil, invalid("the certificate field may only contain CERTIFICATE blocks")
		}
		if len(chain) == maxChainCerts {
			return nil, invalid("the certificate chain has more than %d certificates", maxChainCerts)
		}
		c, err := x509.ParseCertificate(b.Bytes)
		if err != nil {
			return nil, invalid("certificate %d in the chain cannot be parsed", len(chain)+1)
		}
		chain = append(chain, c)
	}
	if len(chain) == 0 {
		return nil, invalid("no PEM certificate found (expected -----BEGIN CERTIFICATE-----)")
	}
	return chain, nil
}

// parseKey 读出私钥字段里唯一的私钥（PKCS#8、PKCS#1 RSA 或 SEC 1 EC）。前面的 EC PARAMETERS 之类的块忽略。
func parseKey(data []byte) (crypto.Signer, *pem.Block, error) {
	var (
		found    *pem.Block
		sawCerts bool
	)
	for {
		var b *pem.Block
		if b, data = pem.Decode(data); b == nil {
			break
		}
		switch {
		case b.Type == "CERTIFICATE":
			sawCerts = true
		case b.Type == "ENCRYPTED PRIVATE KEY" || strings.Contains(b.Headers["Proc-Type"], "ENCRYPTED"):
			return nil, nil, invalid("the private key is encrypted; remove the passphrase first (for example: openssl pkey -in key.pem -out key-plain.pem)")
		case strings.HasSuffix(b.Type, "PRIVATE KEY"):
			if found != nil {
				return nil, nil, invalid("the private key field contains more than one private key")
			}
			found = b
		}
	}
	if found == nil {
		if sawCerts {
			return nil, nil, invalid("the private key field contains a certificate, not a private key")
		}
		return nil, nil, invalid("no PEM private key found (expected -----BEGIN PRIVATE KEY-----)")
	}
	var (
		key any
		err error
	)
	switch found.Type {
	case "PRIVATE KEY":
		key, err = x509.ParsePKCS8PrivateKey(found.Bytes)
	case "RSA PRIVATE KEY":
		key, err = x509.ParsePKCS1PrivateKey(found.Bytes)
	case "EC PRIVATE KEY":
		key, err = x509.ParseECPrivateKey(found.Bytes)
	default:
		return nil, nil, invalid("unsupported private key type; use an RSA, ECDSA or Ed25519 key in PEM")
	}
	if err != nil {
		return nil, nil, invalid("the private key cannot be parsed")
	}
	signer, ok := key.(crypto.Signer)
	if !ok {
		return nil, nil, invalid("unsupported private key type; use an RSA, ECDSA or Ed25519 key in PEM")
	}
	return signer, found, nil
}

// keyMatches 报告私钥是否是证书公钥的那一半（标准库的公钥类型都有 Equal）。
func keyMatches(key crypto.Signer, c *x509.Certificate) bool {
	pub, ok := key.Public().(interface{ Equal(crypto.PublicKey) bool })
	return ok && pub.Equal(c.PublicKey)
}

// customDir 是证书 id 的文件目录。只用数字 id 拼路径，从不用用户输入或库里记的路径，删除时也就删不到别处。
func (s *Service) customDir(id int64) string {
	return filepath.Join(s.dir, "custom", strconv.FormatInt(id, 10))
}

// writeCustom 把 p 写进 dir（0700），文件 0600。每个文件都是同目录的临时文件写好再改名：sing-box 与面板 HTTPS
// 读到的要么是旧文件、要么是完整的新文件。先私钥后证书，与 certmagic 的顺序一样。
// ponytail: 两次改名之间崩溃会留下不配对的一对文件；再上传一次即可，要根除得换目录再切符号链接，而 sing-box 监视的是目录本身。
func writeCustom(dir string, p customPair) (Files, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return Files{}, err
	}
	f := Files{CertFile: filepath.Join(dir, "fullchain.pem"), KeyFile: filepath.Join(dir, "privkey.pem"), NotAfter: p.notAfter}
	if err := writeFileAtomic(f.KeyFile, p.keyPEM); err != nil {
		return Files{}, err
	}
	if err := writeFileAtomic(f.CertFile, p.certPEM); err != nil {
		return Files{}, err
	}
	d, err := os.Open(dir)
	if err != nil {
		return Files{}, err
	}
	defer d.Close()
	return f, d.Sync() // 让两次改名本身也落盘
}

func writeFileAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".upload-*") // CreateTemp 建的文件就是 0600
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // 改名成功后它已不存在，这里只清理失败的情况
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// Upload 保存管理员上传的证书链与私钥，返回状态已是 issued 的证书。域名取自证书（第一个可用的 SAN），
// 与全部证书（含 ACME 证书）共用唯一性。私钥只写不读：任何返回值、日志与错误里都没有它。
func (s *Service) Upload(ctx context.Context, certPEM, keyPEM string) (Cert, error) {
	p, err := parseCustom(certPEM, keyPEM, s.cfg.Now())
	if err != nil {
		return Cert{}, err
	}
	s.customMu.Lock()
	defer s.customMu.Unlock()
	d := p.names[0]
	if _, err := s.cfg.Store.ByDomain(ctx, d); err == nil {
		return Cert{}, &ConflictError{Msg: fmt.Sprintf("a certificate for %q already exists; delete it first, or replace it if it is an uploaded one", d)}
	} else if !errors.Is(err, ErrNotFound) {
		return Cert{}, err
	}
	// 先登记拿到 id（目录名），写好文件再改成 issued：中途失败不留下指向不存在文件的 issued 记录。
	c, err := s.cfg.Store.Create(ctx, Cert{Domain: d, Source: SourceCustom, Names: p.names, Status: StatusPending, CreatedAt: s.cfg.Now().UTC()})
	if err != nil {
		return Cert{}, err
	}
	c, err = s.saveCustom(ctx, c, p)
	if err != nil {
		ctx := context.WithoutCancel(ctx)
		if derr := s.cfg.Store.Delete(ctx, c.ID); derr != nil {
			s.cfg.Log.Error("roll back certificate record", "domain", d, "err", derr)
		}
		if rerr := os.RemoveAll(s.customDir(c.ID)); rerr != nil {
			s.cfg.Log.Error("roll back certificate files", "domain", d, "err", rerr)
		}
		return Cert{}, err
	}
	return c, nil
}

// Replace 用新的证书链与私钥替换上传的证书 id（证书快到期时换上新签的）。新证书必须覆盖原来的域名；
// 文件原子替换、路径不变，所以入站（sing-box 监视证书目录）与面板 HTTPS（每次握手检查文件）不用重启就用上新证书；
// 之后照样通知 Observer，让先前因证书不可用而被略去的入站回来。ACME 证书不能替换：它们由面板续签。
func (s *Service) Replace(ctx context.Context, id int64, certPEM, keyPEM string) (Cert, error) {
	s.customMu.Lock()
	defer s.customMu.Unlock()
	c, err := s.cfg.Store.Get(ctx, id)
	if err != nil {
		return Cert{}, err
	}
	if c.Source != SourceCustom {
		return Cert{}, invalid("only uploaded certificates can be replaced; ACME certificates are renewed by the panel, use renew instead")
	}
	p, err := parseCustom(certPEM, keyPEM, s.cfg.Now())
	if err != nil {
		return Cert{}, err
	}
	if !slices.Contains(p.names, c.Domain) {
		return Cert{}, invalid("the new certificate does not cover %s; upload it as a separate certificate instead", c.Domain)
	}
	c, err = s.saveCustom(ctx, c, p)
	if err != nil {
		return Cert{}, err
	}
	if s.cfg.Observer != nil {
		s.cfg.Observer.CertObtained(c.ID)
	}
	return c, nil
}

// saveCustom 写文件并把记录改成 issued（到期时间取证书，最近一次结果是这次上传）。
func (s *Service) saveCustom(ctx context.Context, c Cert, p customPair) (Cert, error) {
	files, err := writeCustom(s.customDir(c.ID), p)
	if err != nil {
		return c, fmt.Errorf("save certificate files: %w", err)
	}
	c.Names, c.Status = p.names, StatusIssued
	c.CertFile, c.KeyFile, c.NotAfter = files.CertFile, files.KeyFile, files.NotAfter
	c.LastResult, c.LastError, c.LastResultAt = ResultOK, "", s.cfg.Now().UTC()
	if err := s.cfg.Store.UpdateState(ctx, c); err != nil {
		return c, err
	}
	return c, nil
}
