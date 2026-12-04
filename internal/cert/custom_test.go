package cert

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// 测试用的证书都在这里现场生成：一个 ECDSA 根 CA 签出叶子证书。

func newKey(t *testing.T, kind string) crypto.Signer {
	t.Helper()
	var (
		k   crypto.Signer
		err error
	)
	switch kind {
	case "rsa":
		k, err = rsa.GenerateKey(rand.Reader, 2048)
	case "ecdsa":
		k, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	case "ed25519":
		_, k, err = ed25519.GenerateKey(rand.Reader)
	}
	if err != nil || k == nil {
		t.Fatalf("generate %s key: %v", kind, err)
	}
	return k
}

type testCA struct {
	cert *x509.Certificate
	key  crypto.Signer
}

func newCA(t *testing.T) testCA {
	t.Helper()
	key := newKey(t, "ecdsa")
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Test Root"},
		NotBefore: testNow.Add(-time.Hour), NotAfter: testNow.Add(10 * 365 * 24 * time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, key.Public(), key)
	if err != nil {
		t.Fatal(err)
	}
	c, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return testCA{cert: c, key: key}
}

type leafOpts struct {
	names               []string
	cn                  string
	notBefore, notAfter time.Time
}

// leaf 用 ca 给 key 签一张叶子证书。有效期缺省是 testNow 前后各一段。
func (ca testCA) leaf(t *testing.T, key crypto.Signer, o leafOpts) *x509.Certificate {
	t.Helper()
	if o.notBefore.IsZero() {
		o.notBefore = testNow.Add(-time.Hour)
	}
	if o.notAfter.IsZero() {
		o.notAfter = testNow.Add(90 * 24 * time.Hour)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: o.cn}, DNSNames: o.names,
		NotBefore: o.notBefore, NotAfter: o.notAfter, KeyUsage: x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca.cert, key.Public(), ca.key)
	if err != nil {
		t.Fatal(err)
	}
	c, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func certsPEM(cs ...*x509.Certificate) string {
	var b strings.Builder
	for _, c := range cs {
		b.Write(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: c.Raw}))
	}
	return b.String()
}

// keyPEM 按格式编码私钥：pkcs8、pkcs1（RSA）或 sec1（EC，前面带一个 EC PARAMETERS 块，openssl ecparam -genkey 就是这样输出的）。
func keyPEM(t *testing.T, k crypto.Signer, format string) string {
	t.Helper()
	switch format {
	case "pkcs1":
		return string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(k.(*rsa.PrivateKey))}))
	case "sec1":
		der, err := x509.MarshalECPrivateKey(k.(*ecdsa.PrivateKey))
		if err != nil {
			t.Fatal(err)
		}
		params := pem.EncodeToMemory(&pem.Block{Type: "EC PARAMETERS", Bytes: []byte{0x06, 0x08, 0x2a, 0x86, 0x48, 0xce, 0x3d, 0x03, 0x01, 0x07}})
		return string(params) + string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der}))
	}
	der, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
}

// keySecret 是私钥 PEM 里一段 base64：任何错误信息与日志里都不能出现它。
func keySecret(k string) string {
	lines := strings.Split(k, "\n")
	for _, l := range lines {
		if len(l) >= 40 && !strings.HasPrefix(l, "-----") {
			return l[8:40]
		}
	}
	return k
}

func TestParseCustom(t *testing.T) {
	ca := newCA(t)
	other := newCA(t)
	rsaKey, ecKey, edKey := newKey(t, "rsa"), newKey(t, "ecdsa"), newKey(t, "ed25519")
	ecLeaf := ca.leaf(t, ecKey, leafOpts{names: []string{"A.Example.com", "b.example.com"}})
	ecKeyPEM := keyPEM(t, ecKey, "pkcs8")
	encrypted := string(pem.EncodeToMemory(&pem.Block{Type: "ENCRYPTED PRIVATE KEY", Bytes: []byte("ciphertext")}))
	legacyEncrypted := string(pem.EncodeToMemory(&pem.Block{
		Type: "RSA PRIVATE KEY", Headers: map[string]string{"Proc-Type": "4,ENCRYPTED", "DEK-Info": "AES-256-CBC,00112233445566778899AABBCCDDEEFF"}, Bytes: []byte("ciphertext"),
	}))

	ok := []struct {
		name, cert, key string
		names           []string
	}{
		{"ECDSA PKCS#8 + 根 CA", certsPEM(ecLeaf, ca.cert), ecKeyPEM, []string{"a.example.com", "b.example.com"}},
		{"只有叶子", certsPEM(ecLeaf), ecKeyPEM, []string{"a.example.com", "b.example.com"}},
		{"EC SEC 1，前面带 EC PARAMETERS", certsPEM(ecLeaf), keyPEM(t, ecKey, "sec1"), []string{"a.example.com", "b.example.com"}},
		{"RSA PKCS#1", certsPEM(ca.leaf(t, rsaKey, leafOpts{names: []string{"rsa.example.com"}})), keyPEM(t, rsaKey, "pkcs1"), []string{"rsa.example.com"}},
		{"RSA PKCS#8", certsPEM(ca.leaf(t, rsaKey, leafOpts{names: []string{"rsa.example.com"}})), keyPEM(t, rsaKey, "pkcs8"), []string{"rsa.example.com"}},
		{"Ed25519", certsPEM(ca.leaf(t, edKey, leafOpts{names: []string{"ed.example.com"}})), keyPEM(t, edKey, "pkcs8"), []string{"ed.example.com"}},
		{"泛域名", certsPEM(ca.leaf(t, ecKey, leafOpts{names: []string{"*.example.com", "example.com"}})), ecKeyPEM, []string{"*.example.com", "example.com"}},
		{"不合规的 SAN 跳过、重复的去掉", certsPEM(ca.leaf(t, ecKey, leafOpts{names: []string{"localhost", "c.example.com", "C.example.com"}})), ecKeyPEM, []string{"c.example.com"}},
		{"PEM 之外的文字忽略", "subject=CN = a\n" + certsPEM(ecLeaf) + "trailing\n", "comment\n" + ecKeyPEM, []string{"a.example.com", "b.example.com"}},
	}
	for _, tc := range ok {
		t.Run(tc.name, func(t *testing.T) {
			p, err := parseCustom(tc.cert, tc.key, testNow)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(p.names, tc.names) {
				t.Errorf("names = %v, want %v", p.names, tc.names)
			}
			// 落盘的内容只有证书块与那一个私钥块，标准库能当作一对加载。
			if strings.Contains(string(p.certPEM), "trailing") || strings.Contains(string(p.keyPEM), "comment") || strings.Contains(string(p.keyPEM), "EC PARAMETERS") {
				t.Errorf("text outside the PEM blocks was kept:\n%s\n%s", p.certPEM, p.keyPEM)
			}
			if _, err := tls.X509KeyPair(p.certPEM, p.keyPEM); err != nil { // sing-box 与面板 HTTPS 都经 crypto/tls 加载
				t.Errorf("stored pair does not load: %v", err)
			}
		})
	}

	wrongKey := newKey(t, "ecdsa")
	bad := []struct {
		name, cert, key, want string
	}{
		{"私钥不配对", certsPEM(ecLeaf), keyPEM(t, wrongKey, "pkcs8"), "does not match"},
		{"叶子不在前", certsPEM(ca.cert, ecLeaf), ecKeyPEM, "must come first"},
		{"链的顺序不对", certsPEM(ecLeaf, other.cert), ecKeyPEM, "not signed by the one after it"},
		{"已过期", certsPEM(ca.leaf(t, ecKey, leafOpts{names: []string{"a.example.com"}, notBefore: testNow.Add(-48 * time.Hour), notAfter: testNow.Add(-time.Hour)})), ecKeyPEM, "expired"},
		{"恰好到期", certsPEM(ca.leaf(t, ecKey, leafOpts{names: []string{"a.example.com"}, notAfter: testNow})), ecKeyPEM, "expired"},
		{"还没生效", certsPEM(ca.leaf(t, ecKey, leafOpts{names: []string{"a.example.com"}, notBefore: testNow.Add(time.Hour)})), ecKeyPEM, "not valid yet"},
		{"没有 SAN（只有通用名）", certsPEM(ca.leaf(t, ecKey, leafOpts{cn: "a.example.com"})), ecKeyPEM, "no usable DNS names"},
		{"SAN 都不合规", certsPEM(ca.leaf(t, ecKey, leafOpts{names: []string{"localhost"}})), ecKeyPEM, "no usable DNS names"},
		{"私钥带口令（PKCS#8）", certsPEM(ecLeaf), encrypted, "encrypted"},
		{"私钥带口令（传统 PEM 头）", certsPEM(ecLeaf), legacyEncrypted, "encrypted"},
		{"证书框是垃圾", "hello world", ecKeyPEM, "no PEM certificate"},
		{"私钥框是垃圾", certsPEM(ecLeaf), "hello world", "no PEM private key"},
		{"证书块内容坏了", string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: []byte("junk")})), ecKeyPEM, "cannot be parsed"},
		{"私钥块内容坏了", certsPEM(ecLeaf), string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: []byte("junk")})), "cannot be parsed"},
		{"证书框里有私钥", certsPEM(ecLeaf) + ecKeyPEM, ecKeyPEM, "contains a private key"},
		{"私钥框里是证书", certsPEM(ecLeaf), certsPEM(ecLeaf), "contains a certificate"},
		{"两把私钥", certsPEM(ecLeaf), ecKeyPEM + ecKeyPEM, "more than one private key"},
		{"其他类型的块", certsPEM(ecLeaf) + string(pem.EncodeToMemory(&pem.Block{Type: "X509 CRL", Bytes: []byte{1}})), ecKeyPEM, "only contain CERTIFICATE"},
		{"链太长", certsPEM(ecLeaf, ca.cert, ca.cert, ca.cert, ca.cert, ca.cert, ca.cert, ca.cert, ca.cert), ecKeyPEM, "more than 8"},
		{"证书超大", strings.Repeat("A", maxPEMBytes+1), ecKeyPEM, "too large"},
		{"私钥超大", certsPEM(ecLeaf), strings.Repeat("A", maxPEMBytes+1), "too large"},
	}
	secret := keySecret(ecKeyPEM)
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseCustom(tc.cert, tc.key, testNow)
			var ie *InputError
			if !errors.As(err, &ie) || !strings.Contains(ie.Msg, tc.want) {
				t.Fatalf("err = %v, want InputError containing %q", err, tc.want)
			}
			if strings.Contains(ie.Msg, secret) || strings.Contains(ie.Msg, "BEGIN") && strings.Contains(ie.Msg, "\n") {
				t.Errorf("error echoes the input: %q", ie.Msg)
			}
		})
	}
}

// uploadOne 经 fx 上传一张覆盖 names 的新证书，返回记录与私钥 PEM。
func uploadOne(t *testing.T, fx *fixture, names ...string) (Cert, string) {
	t.Helper()
	ca := newCA(t)
	key := newKey(t, "ecdsa")
	k := keyPEM(t, key, "pkcs8")
	c, err := fx.svc.Upload(context.Background(), certsPEM(ca.leaf(t, key, leafOpts{names: names}), ca.cert), k)
	if err != nil {
		t.Fatal(err)
	}
	return c, k
}

func TestUpload(t *testing.T) {
	ctx := context.Background()
	fx := newFixture(t, nil) // 上传与 ACME 设置无关
	c, k := uploadOne(t, fx, "a.example.com", "*.a.example.com")

	dir := filepath.Join(fx.svc.dir, "custom", "1")
	want := Cert{
		ID: 1, Domain: "a.example.com", Source: SourceCustom, Names: []string{"a.example.com", "*.a.example.com"}, Status: StatusIssued,
		NotAfter: testNow.Add(90 * 24 * time.Hour).Truncate(time.Second), CertFile: filepath.Join(dir, "fullchain.pem"), KeyFile: filepath.Join(dir, "privkey.pem"),
		LastResult: ResultOK, LastResultAt: testNow, CreatedAt: testNow,
	}
	if !reflect.DeepEqual(c, want) {
		t.Fatalf("Upload = %+v\nwant     %+v", c, want)
	}
	if got, _ := fx.svc.Get(ctx, c.ID); !reflect.DeepEqual(got, want) {
		t.Errorf("stored = %+v", got)
	}
	if !filepath.IsAbs(c.CertFile) {
		t.Errorf("paths must be absolute (they go into the sing-box config): %s", c.CertFile)
	}
	// 目录 0700、文件 0600；没有残留的临时文件；内容就是一对能加载的证书与私钥。
	for path, mode := range map[string]os.FileMode{dir: 0o700 | os.ModeDir, filepath.Dir(dir): 0o700 | os.ModeDir, c.CertFile: 0o600, c.KeyFile: 0o600} {
		if info, err := os.Stat(path); err != nil || info.Mode() != mode {
			t.Errorf("%s: mode %v, %v; want %v", path, info.Mode(), err, mode)
		}
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 2 {
		t.Errorf("dir has %d entries, want just the two files", len(entries))
	}
	certRaw, _ := os.ReadFile(c.CertFile)
	keyRaw, _ := os.ReadFile(c.KeyFile)
	if _, err := tls.X509KeyPair(certRaw, keyRaw); err != nil {
		t.Errorf("stored files do not load: %v", err)
	}
	// 不交给 certmagic。
	if len(fx.be.managed) != 0 {
		t.Errorf("an uploaded certificate was managed: %v", fx.be.managed)
	}

	// 域名唯一，与 ACME 证书共用：同域名（不论来源）409，文件与记录都不动。
	var ce *ConflictError
	if _, err := fx.svc.Upload(ctx, certsPEM(newCA(t).leaf(t, newKey(t, "rsa"), leafOpts{names: []string{"a.example.com"}})), k); err == nil {
		t.Error("a mismatched pair was accepted")
	}
	ca := newCA(t)
	key := newKey(t, "ecdsa")
	if _, err := fx.svc.Upload(ctx, certsPEM(ca.leaf(t, key, leafOpts{names: []string{"a.example.com"}})), keyPEM(t, key, "pkcs8")); !errors.As(err, &ce) {
		t.Errorf("duplicate upload err = %v, want ConflictError", err)
	}
	fx.store.certs = append(fx.store.certs, Cert{ID: 50, Domain: "acme.example.com", Source: SourceACME, Status: StatusIssued})
	if _, err := fx.svc.Upload(ctx, certsPEM(ca.leaf(t, key, leafOpts{names: []string{"acme.example.com"}})), keyPEM(t, key, "pkcs8")); !errors.As(err, &ce) {
		t.Errorf("upload over an ACME certificate err = %v, want ConflictError", err)
	}
	if n := len(fx.store.certs); n != 2 {
		t.Errorf("records = %d, want 2", n)
	}
	if _, err := os.Stat(filepath.Join(fx.svc.dir, "custom", "2")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a rejected upload left files behind: %v", err)
	}
	// 私钥不进日志。
	if strings.Contains(fx.logs.String(), keySecret(k)) {
		t.Errorf("the private key reached the log:\n%s", fx.logs)
	}
}

func TestReplace(t *testing.T) {
	ctx := context.Background()
	fx := newFixture(t, nil)
	c, _ := uploadOne(t, fx, "a.example.com")
	before, err := os.Stat(c.CertFile)
	if err != nil {
		t.Fatal(err)
	}

	ca := newCA(t)
	key := newKey(t, "rsa")
	k := keyPEM(t, key, "pkcs1")
	var ie *InputError
	// 新证书要覆盖原来的域名。
	if _, err := fx.svc.Replace(ctx, c.ID, certsPEM(ca.leaf(t, key, leafOpts{names: []string{"b.example.com"}})), k); !errors.As(err, &ie) || !strings.Contains(ie.Msg, "does not cover a.example.com") {
		t.Errorf("replace with another domain err = %v", err)
	}
	// 校验失败不动文件。
	if _, err := fx.svc.Replace(ctx, c.ID, "junk", k); !errors.As(err, &ie) {
		t.Errorf("replace with junk err = %v", err)
	}
	if after, _ := os.Stat(c.CertFile); !os.SameFile(before, after) {
		t.Error("a rejected replacement changed the files")
	}
	if ids, _ := fx.seen.got(); len(ids) != 0 {
		t.Errorf("observer notified of a rejected replacement: %v", ids)
	}

	// 覆盖原域名的新证书（SAN 顺序不同也行）：路径不变、文件被原子替换（新的 inode）、到期时间更新、通知 Observer。
	newAfter := testNow.Add(200 * 24 * time.Hour).Truncate(time.Second)
	got, err := fx.svc.Replace(ctx, c.ID, certsPEM(ca.leaf(t, key, leafOpts{names: []string{"www.example.com", "a.example.com"}, notAfter: newAfter}), ca.cert), k)
	if err != nil {
		t.Fatal(err)
	}
	if got.Domain != "a.example.com" || got.CertFile != c.CertFile || got.KeyFile != c.KeyFile || !got.NotAfter.Equal(newAfter) ||
		!reflect.DeepEqual(got.Names, []string{"www.example.com", "a.example.com"}) || got.Status != StatusIssued || got.LastResult != ResultOK {
		t.Errorf("replaced = %+v", got)
	}
	after, err := os.Stat(c.CertFile)
	if err != nil {
		t.Fatal(err)
	}
	if os.SameFile(before, after) {
		t.Error("certificate file was rewritten in place, not replaced atomically")
	}
	if after.Mode() != 0o600 {
		t.Errorf("mode after replace = %v", after.Mode())
	}
	if raw, _ := os.ReadFile(c.KeyFile); !strings.Contains(string(raw), "RSA PRIVATE KEY") {
		t.Errorf("key file was not replaced: %s", raw)
	}
	if ids, statuses := fx.seen.got(); !reflect.DeepEqual(ids, []int64{c.ID}) || statuses[0] != StatusIssued {
		t.Errorf("observer got %v %v, want one notification after the state was saved", ids, statuses)
	}

	// ACME 证书不能替换；不存在的 404。
	acme, err := fx.store.Create(ctx, Cert{Domain: "acme.example.com", Source: SourceACME, Status: StatusIssued})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fx.svc.Replace(ctx, acme.ID, "", ""); !errors.As(err, &ie) || !strings.Contains(ie.Msg, "renew") {
		t.Errorf("replace an ACME certificate err = %v", err)
	}
	if _, err := fx.svc.Replace(ctx, 999, "", ""); !errors.Is(err, ErrNotFound) {
		t.Errorf("replace a missing certificate err = %v", err)
	}
}

func TestDeleteCustom(t *testing.T) {
	ctx := context.Background()
	fx := newFixture(t, nil)
	a, _ := uploadOne(t, fx, "a.example.com")
	b, _ := uploadOne(t, fx, "b.example.com")
	// 别的东西也在证书目录里（certmagic 的存储）：删除只动自己的 custom/<id>/。
	acmeFile := filepath.Join(fx.svc.dir, "certificates", "ca", "a.example.com", "a.example.com.crt")
	if err := os.MkdirAll(filepath.Dir(acmeFile), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(acmeFile, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 被入站引用时与 ACME 证书一样不能删。
	fx.store.using = map[int64][]string{a.ID: {"main"}}
	var ce *ConflictError
	if err := fx.svc.Delete(ctx, a.ID); !errors.As(err, &ce) {
		t.Errorf("delete a used certificate err = %v", err)
	}
	fx.store.using = nil

	if err := fx.svc.Delete(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Dir(a.CertFile)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("custom dir of a still exists: %v", err)
	}
	for _, p := range []string{b.CertFile, b.KeyFile, acmeFile} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s was removed: %v", p, err)
		}
	}
	if len(fx.be.removed) != 0 {
		t.Errorf("certmagic was asked to remove %v", fx.be.removed)
	}
	if _, err := fx.svc.Get(ctx, a.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("record still there: %v", err)
	}
}

// 启动恢复托管时跳过上传的证书；迟到的同名 ACME 事件也不改它。
func TestRunSkipsCustom(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	fx := newFixture(t, &readyConf)
	c, _ := uploadOne(t, fx, "a.example.com")
	fx.store.certs = append(fx.store.certs, Cert{ID: 9, Domain: "b.example.com", Source: SourceACME, Status: StatusPending})

	done := make(chan struct{})
	go func() { defer close(done); fx.svc.Run(ctx) }()
	fx.be.events <- Event{Kind: EventFailed, Domain: "a.example.com", Err: "late"}
	fx.be.events <- Event{Kind: EventObtaining, Domain: "b.example.com"}
	waitFor(t, func() bool { b, _ := fx.svc.Get(context.Background(), 9); return b.Status == StatusIssuing })
	fx.be.mu.Lock()
	managed := append([]string(nil), fx.be.managed...)
	fx.be.mu.Unlock()
	if !reflect.DeepEqual(managed, []string{"b.example.com"}) {
		t.Errorf("managed = %v, want only the ACME certificate", managed)
	}
	if got, _ := fx.svc.Get(context.Background(), c.ID); got.Status != StatusIssued || got.LastError != "" {
		t.Errorf("a late ACME event changed the uploaded certificate: %+v", got)
	}
	cancel()
	<-done
}

func TestRenew(t *testing.T) {
	ctx := context.Background()
	oldFiles := Files{CertFile: "/c/a.crt", KeyFile: "/c/a.key", NotAfter: testNow.Add(10 * 24 * time.Hour)}
	newFiles := Files{CertFile: "/c/a.crt", KeyFile: "/c/a.key", NotAfter: testNow.Add(90 * 24 * time.Hour)}
	issued := Cert{ID: 1, Domain: "a.example.com", Source: SourceACME, Challenge: ChallengeHTTP01, Status: StatusIssued,
		CertFile: oldFiles.CertFile, KeyFile: oldFiles.KeyFile, NotAfter: oldFiles.NotAfter, LastResult: ResultOK, LastResultAt: testNow.Add(-time.Hour)}

	// start 起一个带着 issued 证书、正在 Run 的 Service。
	start := func(t *testing.T, conf *Settings) (*fixture, func()) {
		t.Helper()
		fx := newFixture(t, conf)
		fx.store.certs = []Cert{issued}
		fx.store.nextID = 1
		runCtx, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() { defer close(done); fx.svc.Run(runCtx) }()
		return fx, func() { cancel(); <-done }
	}

	t.Run("成功：续签中可见、防重入，结果由事件写回", func(t *testing.T) {
		fx, stop := start(t, &readyConf)
		defer stop()
		gate := make(chan struct{})
		fx.be.mu.Lock()
		fx.be.renewGate = gate
		fx.be.renewEmit = []Event{{Kind: EventObtaining, Domain: "a.example.com", Renewal: true}, {Kind: EventObtained, Domain: "a.example.com", Renewal: true}}
		fx.be.files["a.example.com"] = newFiles
		fx.be.mu.Unlock()

		c, err := fx.svc.Renew(ctx, 1)
		if err != nil || !c.Renewing || c.Status != StatusIssued {
			t.Fatalf("Renew = %+v, %v", c, err)
		}
		var ce *ConflictError
		if _, err := fx.svc.Renew(ctx, 1); !errors.As(err, &ce) {
			t.Errorf("second Renew err = %v, want ConflictError", err)
		}
		if list, _ := fx.svc.List(ctx); len(list) != 1 || !list[0].Renewing {
			t.Errorf("List while renewing = %+v", list)
		}
		close(gate)
		// Renewing 一变回 false，结果就已经在库里了（事件先于收尾写回），前端轮询不会错过。
		waitFor(t, func() bool { c, _ := fx.svc.Get(ctx, 1); return !c.Renewing })
		got, _ := fx.svc.Get(ctx, 1)
		if got.Status != StatusIssued || !got.NotAfter.Equal(newFiles.NotAfter) || got.LastResult != ResultOK || !got.LastResultAt.Equal(testNow) {
			t.Errorf("after renewal = %+v", got)
		}
		if ids, _ := fx.seen.got(); !reflect.DeepEqual(ids, []int64{1}) {
			t.Errorf("observer got %v", ids)
		}
		fx.be.mu.Lock()
		if len(fx.be.renewedAs) != 1 || fx.be.renewedAs[0].Challenge != ChallengeHTTP01 {
			t.Errorf("backend Renew calls = %+v", fx.be.renewedAs)
		}
		fx.be.mu.Unlock()
		// 结束后可以再续签。
		if _, err := fx.svc.Renew(ctx, 1); err != nil {
			t.Errorf("Renew after the first finished: %v", err)
		}
	})

	t.Run("失败：没有事件时记下返回的错误，证书仍是 issued", func(t *testing.T) {
		fx, stop := start(t, &readyConf)
		defer stop()
		fx.be.mu.Lock()
		fx.be.renewErr = errors.New("unable to acquire lock: context deadline exceeded")
		fx.be.mu.Unlock()
		if _, err := fx.svc.Renew(ctx, 1); err != nil {
			t.Fatal(err)
		}
		waitFor(t, func() bool { c, _ := fx.svc.Get(ctx, 1); return !c.Renewing })
		got, _ := fx.svc.Get(ctx, 1)
		if got.Status != StatusIssued || got.LastResult != ResultError || !strings.Contains(got.LastError, "unable to acquire lock") || !got.NotAfter.Equal(oldFiles.NotAfter) {
			t.Errorf("after failed renewal = %+v", got)
		}
		if ids, _ := fx.seen.got(); len(ids) != 0 {
			t.Errorf("observer notified of a failure: %v", ids)
		}
	})

	t.Run("首次申请失败的证书：立刻重新托管，回到 pending", func(t *testing.T) {
		fx := newFixture(t, &readyConf)
		fx.store.certs = []Cert{{ID: 1, Domain: "a.example.com", Source: SourceACME, Challenge: ChallengeHTTP01, Status: StatusFailed, LastResult: ResultError, LastError: "timeout"}}
		c, err := fx.svc.Renew(ctx, 1)
		if err != nil || c.Status != StatusPending || c.Renewing {
			t.Fatalf("Renew = %+v, %v", c, err)
		}
		if got, _ := fx.svc.Get(ctx, 1); got.Status != StatusPending || got.LastError != "timeout" {
			t.Errorf("stored = %+v", got)
		}
		if !reflect.DeepEqual(fx.be.managed, []string{"a.example.com"}) || len(fx.be.renewedAs) != 0 {
			t.Errorf("managed %v, renewed %v", fx.be.managed, fx.be.renewedAs)
		}
		var ce *ConflictError
		if _, err := fx.svc.Renew(ctx, 1); !errors.As(err, &ce) {
			t.Errorf("Renew while pending err = %v, want ConflictError", err)
		}
	})

	t.Run("拒绝的情形", func(t *testing.T) {
		fx := newFixture(t, &readyConf)
		up, _ := uploadOne(t, fx, "u.example.com")
		fx.store.certs = append(fx.store.certs,
			Cert{ID: 10, Domain: "p.example.com", Source: SourceACME, Status: StatusPending},
			Cert{ID: 11, Domain: "i.example.com", Source: SourceACME, Status: StatusIssuing},
			Cert{ID: 12, Domain: "*.d.example.com", Source: SourceACME, Challenge: ChallengeDNS01, Provider: "cloudflare", Status: StatusIssued},
		)
		var (
			ie *InputError
			ce *ConflictError
		)
		if _, err := fx.svc.Renew(ctx, up.ID); !errors.As(err, &ie) || !strings.Contains(ie.Msg, "replace") {
			t.Errorf("renew an uploaded certificate err = %v", err)
		}
		for _, id := range []int64{10, 11} {
			if _, err := fx.svc.Renew(ctx, id); !errors.As(err, &ce) {
				t.Errorf("renew %d err = %v, want ConflictError", id, err)
			}
		}
		if _, err := fx.svc.Renew(ctx, 12); !errors.Is(err, ErrDNSProviderNotConfigured) {
			t.Errorf("renew DNS-01 without credentials err = %v", err)
		}
		if _, err := fx.svc.Renew(ctx, 999); !errors.Is(err, ErrNotFound) {
			t.Errorf("renew missing err = %v", err)
		}
		fx2 := newFixture(t, nil)
		fx2.store.certs = []Cert{issued}
		if _, err := fx2.svc.Renew(ctx, 1); !errors.Is(err, ErrACMENotConfigured) {
			t.Errorf("renew without ACME settings err = %v", err)
		}
		if len(fx.be.renewedAs)+len(fx2.be.renewedAs)+len(fx.be.managed) != 0 {
			t.Errorf("a rejected renewal reached the backend")
		}
	})
}
