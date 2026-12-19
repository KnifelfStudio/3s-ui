package httpapi

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/cert"
	"github.com/KnifelfStudio/cantabox/internal/inbound"
	"github.com/KnifelfStudio/cantabox/internal/store"
)

// fakeCertBackend 实现 cert.Backend，不联网、不落盘。
type fakeCertBackend struct {
	managed, removed []string
	managedCerts     []cert.Cert
	providers        map[string]cert.DNSProvider // 最近一次 Configure 收到的
}

func (b *fakeCertBackend) Configure(_ cert.Settings, dns map[string]cert.DNSProvider) error {
	b.providers = dns
	return nil
}
func (b *fakeCertBackend) Manage(c cert.Cert) error {
	b.managed = append(b.managed, c.Domain)
	b.managedCerts = append(b.managedCerts, c)
	return nil
}
func (b *fakeCertBackend) Remove(d string) error { b.removed = append(b.removed, d); return nil }

// Renew 在 Service 起的协程里调用，不记录（会与测试的读取竞争）；续签的流程在 cert 包里测。
func (b *fakeCertBackend) Renew(cert.Cert) error { return nil }
func (b *fakeCertBackend) Locate(string) (cert.Files, bool, error) {
	return cert.Files{}, false, nil
}
func (b *fakeCertBackend) Events() <-chan cert.Event { return nil }
func (b *fakeCertBackend) Close()                    {}

const readyCertSettings = `{"email":"me@example.com","ca":"letsencrypt","agreed":true,"http_port":18080}`

// 读证书令牌也可以；申请、删除与 ACME 设置只认登录会话；没有身份一律 401。
func TestCertRoutesAuth(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)
	_, token := hn.createToken(t, cookie, "ops")
	writes := []struct{ method, path, body string }{
		{"POST", "/certs", `{"domain":"a.example.com"}`},
		{"POST", "/certs/upload", `{"certificate":"x","private_key":"y"}`},
		{"PUT", "/certs/1", `{"certificate":"x","private_key":"y"}`},
		{"POST", "/certs/1/renew", "{}"},
		{"DELETE", "/certs/1", "{}"},
		{"GET", "/cert-settings", ""},
		{"PUT", "/cert-settings", readyCertSettings},
		{"PUT", "/dns-providers/cloudflare", `{"credentials":{"api_token":"tok"}}`},
		{"DELETE", "/dns-providers/cloudflare", "{}"},
	}
	reads := []string{"/certs", "/certs/1", "/dns-providers"}
	all := slices.Clone(writes)
	for _, r := range reads {
		all = append(all, struct{ method, path, body string }{"GET", r, ""})
	}
	for _, ep := range all {
		if rec := hn.do(ep.method, apiPath+ep.path, ep.body); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s without auth = %d, want 401", ep.method, ep.path, rec.Code)
		}
	}
	for _, ep := range writes {
		rec := hn.do(ep.method, apiPath+ep.path, ep.body, withBearer(token))
		if rec.Code != http.StatusForbidden || errorCode(t, rec) != "session_required" {
			t.Errorf("%s %s with a token = %d %s, want 403 session_required", ep.method, ep.path, rec.Code, rec.Body)
		}
	}
	if len(hn.certs.managed) != 0 {
		t.Errorf("a token started managing a certificate: %v", hn.certs.managed)
	}
	if rec := hn.do("GET", apiPath+reads[0], "", withBearer(token)); rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Errorf("GET /certs with a token = %d %s", rec.Code, rec.Body)
	}
	if rec := hn.do("GET", apiPath+reads[1], "", withBearer(token)); rec.Code != http.StatusNotFound || errorCode(t, rec) != "cert_not_found" {
		t.Errorf("GET /certs/1 with a token = %d %s, want 404 cert_not_found", rec.Code, rec.Body)
	}
}

func TestCertSettingsRoutes(t *testing.T) {
	hn := newHarness(t)
	opt := withCookie(hn.mustLogin(t))

	rec := hn.do("GET", apiPath+"/cert-settings", "", opt)
	if rec.Code != http.StatusOK {
		t.Fatalf("get = %d %s", rec.Code, rec.Body)
	}
	got := decodeBody[certSettingsResponse](t, rec)
	if got.Email != "" || got.CA != "letsencrypt" || got.Agreed || got.HTTPPort != cert.DefaultHTTPPort || len(got.CAs) != 2 || got.CAs[0].TermsURL == "" {
		t.Errorf("defaults = %+v", got)
	}

	for _, c := range []struct {
		body, code string
		status     int
	}{
		{`{"email":"nope"}`, "invalid_input", http.StatusBadRequest},
		{`{"ca":"evilca"}`, "invalid_input", http.StatusBadRequest},
		{`{"http_port":70000}`, "invalid_input", http.StatusBadRequest},
		{`{"email":"a@b.co","extra":1}`, "bad_request", http.StatusBadRequest},
	} {
		rec := hn.do("PUT", apiPath+"/cert-settings", c.body, opt)
		if rec.Code != c.status || errorCode(t, rec) != c.code {
			t.Errorf("PUT %s = %d %s, want %d %s", c.body, rec.Code, rec.Body, c.status, c.code)
		}
	}
	rec = hn.do("PUT", apiPath+"/cert-settings", `{"email":"me@example.com","agreed":true}`, opt)
	if rec.Code != http.StatusOK {
		t.Fatalf("put = %d %s", rec.Code, rec.Body)
	}
	got = decodeBody[certSettingsResponse](t, rec)
	if got.Email != "me@example.com" || !got.Agreed || got.CA != "letsencrypt" || got.HTTPPort != cert.DefaultHTTPPort {
		t.Errorf("saved = %+v", got)
	}
	if again := decodeBody[certSettingsResponse](t, hn.do("GET", apiPath+"/cert-settings", "", opt)); again.Email != got.Email || !again.Agreed {
		t.Errorf("not persisted: %+v", again)
	}
}

func TestCertCRUDRoutes(t *testing.T) {
	hn := newHarness(t)
	opt := withCookie(hn.mustLogin(t))

	// 没填 ACME 邮箱、没同意条款：申请被明确拒绝。
	rec := hn.do("POST", apiPath+"/certs", `{"domain":"a.example.com"}`, opt)
	if rec.Code != http.StatusBadRequest || errorCode(t, rec) != "acme_not_configured" {
		t.Fatalf("create before settings = %d %s", rec.Code, rec.Body)
	}
	if rec := hn.do("PUT", apiPath+"/cert-settings", readyCertSettings, opt); rec.Code != http.StatusOK {
		t.Fatal(rec.Body)
	}

	for _, c := range []struct {
		body, code string
		status     int
	}{
		{`{"domain":"*.example.com"}`, "invalid_input", http.StatusBadRequest},                       // 泛域名缺省 http-01
		{`{"domain":"*.example.com","challenge":"http-01"}`, "invalid_input", http.StatusBadRequest}, // 泛域名只能 dns-01
		{`{"domain":"a.*.example.com","challenge":"dns-01"}`, "invalid_input", http.StatusBadRequest},
		{`{"domain":"a.example.com","challenge":"tls-alpn-01"}`, "invalid_input", http.StatusBadRequest},
		{`{"domain":"a.example.com","provider":"cloudflare"}`, "invalid_input", http.StatusBadRequest},
		{`{"domain":"a.example.com","challenge":"dns-01","provider":"route53"}`, "invalid_input", http.StatusBadRequest},
		{`{"domain":"a.example.com","challenge":"dns-01"}`, "dns_provider_not_configured", http.StatusBadRequest},
		{`{"domain":"1.2.3.4"}`, "invalid_input", http.StatusBadRequest},
		{`{"domain":"../etc"}`, "invalid_input", http.StatusBadRequest},
		{`{"domain":""}`, "invalid_input", http.StatusBadRequest},
		{`{"domain":"a.example.com","extra":1}`, "bad_request", http.StatusBadRequest},
	} {
		rec := hn.do("POST", apiPath+"/certs", c.body, opt)
		if rec.Code != c.status || errorCode(t, rec) != c.code {
			t.Errorf("POST %s = %d %s, want %d %s", c.body, rec.Code, rec.Body, c.status, c.code)
		}
	}
	if len(hn.certs.managed) != 0 {
		t.Fatalf("rejected requests started managing %v", hn.certs.managed)
	}

	rec = hn.do("POST", apiPath+"/certs", `{"domain":"A.Example.com"}`, opt)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", rec.Code, rec.Body)
	}
	created := decodeBody[certResponse](t, rec)
	if created.ID < 1 || created.Domain != "a.example.com" || created.Challenge != "http-01" || created.Provider != "" || created.Status != "pending" || created.NotAfter != nil || created.LastResultAt != nil ||
		created.CertFile != "" || created.LastResult != "" {
		t.Errorf("created = %+v", created)
	}
	if len(hn.certs.managed) != 1 || hn.certs.managed[0] != "a.example.com" {
		t.Errorf("managed = %v", hn.certs.managed)
	}
	// 未签发的证书在 JSON 里是 null，不是零值时间。
	if body := rec.Body.String(); !strings.Contains(body, `"not_after":null`) || !strings.Contains(body, `"last_result_at":null`) {
		t.Errorf("body = %s", body)
	}

	if rec := hn.do("POST", apiPath+"/certs", `{"domain":"a.example.com"}`, opt); rec.Code != http.StatusConflict || errorCode(t, rec) != "conflict" {
		t.Errorf("duplicate = %d %s", rec.Code, rec.Body)
	}
	id := "/certs/" + strconv.FormatInt(created.ID, 10)
	if rec := hn.do("GET", apiPath+id, "", opt); rec.Code != http.StatusOK || decodeBody[certResponse](t, rec).Domain != "a.example.com" {
		t.Errorf("get = %d %s", rec.Code, rec.Body)
	}
	if list := decodeBody[[]certResponse](t, hn.do("GET", apiPath+"/certs", "", opt)); len(list) != 1 {
		t.Errorf("list = %+v", list)
	}
	if rec := hn.do("GET", apiPath+"/certs/abc", "", opt); rec.Code != http.StatusNotFound || errorCode(t, rec) != "cert_not_found" {
		t.Errorf("get abc = %d %s", rec.Code, rec.Body)
	}

	// 有入站绑定着（哪怕是停用的）就不能删：409，记录与文件都留着；解除绑定之后才能删。
	in, err := store.NewInbounds(hn.db).Create(context.Background(), inbound.Inbound{
		Name: "panel", Protocol: inbound.Trojan, Port: 20001, TLS: inbound.TLS{Mode: inbound.TLSCert, CertID: created.ID},
	})
	if err != nil {
		t.Fatal(err)
	}
	if rec := hn.do("DELETE", apiPath+id, "{}", opt); rec.Code != http.StatusConflict || errorCode(t, rec) != "conflict" || !strings.Contains(rec.Body.String(), "panel") {
		t.Errorf("delete a used certificate = %d %s, want 409 conflict naming the inbound", rec.Code, rec.Body)
	}
	if len(hn.certs.removed) != 0 {
		t.Errorf("files of a used certificate were removed: %v", hn.certs.removed)
	}
	if err := store.NewInbounds(hn.db).Delete(context.Background(), in.ID); err != nil {
		t.Fatal(err)
	}
	if rec := hn.do("DELETE", apiPath+id, "{}", opt); rec.Code != http.StatusNoContent {
		t.Fatalf("delete = %d %s", rec.Code, rec.Body)
	}
	if len(hn.certs.removed) != 1 || hn.certs.removed[0] != "a.example.com" {
		t.Errorf("removed = %v", hn.certs.removed)
	}
	if rec := hn.do("GET", apiPath+id, "", opt); rec.Code != http.StatusNotFound {
		t.Errorf("get after delete = %d", rec.Code)
	}
	if rec := hn.do("DELETE", apiPath+id, "{}", opt); rec.Code != http.StatusNotFound || errorCode(t, rec) != "cert_not_found" {
		t.Errorf("delete again = %d %s", rec.Code, rec.Body)
	}
}

const testDNSToken = "cf-SECRET-token-0123456789"

func TestDNSProviderRoutes(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)
	opt := withCookie(cookie)
	_, token := hn.createToken(t, cookie, "ops")
	if rec := hn.do("PUT", apiPath+"/cert-settings", readyCertSettings, opt); rec.Code != http.StatusOK {
		t.Fatal(rec.Body)
	}
	// 响应体里绝不能出现 Token（也不能出现密文）：每一步都查。
	noSecret := func(step string, rec *httptest.ResponseRecorder) {
		t.Helper()
		if strings.Contains(rec.Body.String(), "SECRET") {
			t.Errorf("%s: response contains the token: %s", step, rec.Body)
		}
	}

	// 未配置：列出提供商与字段定义，供前端渲染表单；令牌也能读。
	rec := hn.do("GET", apiPath+"/dns-providers", "", withBearer(token))
	list := decodeBody[[]dnsProviderResponse](t, rec)
	if rec.Code != http.StatusOK || len(list) != 1 {
		t.Fatalf("list = %d %s", rec.Code, rec.Body)
	}
	want := dnsProviderResponse{ID: "cloudflare", Name: "Cloudflare", Configured: false,
		Fields: []dnsFieldResponse{{ID: "api_token", Label: "API Token", Secret: true, Required: true, Set: false}}}
	if !reflect.DeepEqual(list[0], want) {
		t.Errorf("list[0] = %+v, want %+v", list[0], want)
	}

	// 首次保存缺必填、字段名不对、Token 里有空白：400；未知提供商：404。
	for _, c := range []struct {
		path, body, code string
		status           int
	}{
		{"/dns-providers/cloudflare", `{"credentials":{}}`, "invalid_input", http.StatusBadRequest},
		{"/dns-providers/cloudflare", `{}`, "invalid_input", http.StatusBadRequest},
		{"/dns-providers/cloudflare", `{"credentials":{"api_token":""}}`, "invalid_input", http.StatusBadRequest},
		{"/dns-providers/cloudflare", `{"credentials":{"zone_token":"x"}}`, "invalid_input", http.StatusBadRequest},
		{"/dns-providers/cloudflare", `{"credentials":{"api_token":"a b"}}`, "invalid_input", http.StatusBadRequest},
		{"/dns-providers/cloudflare", `{"token":"x"}`, "bad_request", http.StatusBadRequest},
		{"/dns-providers/route53", `{"credentials":{"api_token":"x"}}`, "dns_provider_not_found", http.StatusNotFound},
	} {
		rec := hn.do("PUT", apiPath+c.path, c.body, opt)
		if rec.Code != c.status || errorCode(t, rec) != c.code {
			t.Errorf("PUT %s %s = %d %s, want %d %s", c.path, c.body, rec.Code, rec.Body, c.status, c.code)
		}
	}
	if hn.certs.providers["cloudflare"] != nil {
		t.Fatal("a rejected save configured the backend")
	}

	// 保存：返回新状态（已设置），后端拿到提供商。
	rec = hn.do("PUT", apiPath+"/dns-providers/cloudflare", `{"credentials":{"api_token":"`+testDNSToken+`"}}`, opt)
	if rec.Code != http.StatusOK {
		t.Fatalf("save = %d %s", rec.Code, rec.Body)
	}
	noSecret("save", rec)
	if got := decodeBody[dnsProviderResponse](t, rec); !got.Configured || !got.Fields[0].Set {
		t.Errorf("after save = %+v", got)
	}
	if hn.certs.providers["cloudflare"] == nil {
		t.Error("backend was not given the provider")
	}
	rec = hn.do("GET", apiPath+"/dns-providers", "", opt)
	noSecret("list after save", rec)
	if got := decodeBody[[]dnsProviderResponse](t, rec); !got[0].Configured || !got[0].Fields[0].Set {
		t.Errorf("list after save = %+v", got)
	}

	// 空串保持原值：仍是已配置；显式给出新值才更换。
	if rec := hn.do("PUT", apiPath+"/dns-providers/cloudflare", `{"credentials":{"api_token":""}}`, opt); rec.Code != http.StatusOK || !decodeBody[dnsProviderResponse](t, rec).Configured {
		t.Errorf("save with empty value = %d %s", rec.Code, rec.Body)
	}
	if rec := hn.do("PUT", apiPath+"/dns-providers/cloudflare", `{"credentials":{"api_token":"`+testDNSToken+`-2"}}`, opt); rec.Code != http.StatusOK {
		t.Errorf("replace = %d %s", rec.Code, rec.Body)
	} else {
		noSecret("replace", rec)
	}

	// 申请 DNS-01 证书（含泛域名）：验证方式与提供商落进记录并交给后端。
	rec = hn.do("POST", apiPath+"/certs", `{"domain":"*.Example.com","challenge":"dns-01"}`, opt)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create wildcard = %d %s", rec.Code, rec.Body)
	}
	noSecret("create cert", rec)
	created := decodeBody[certResponse](t, rec)
	if created.Domain != "*.example.com" || created.Challenge != "dns-01" || created.Provider != "cloudflare" {
		t.Errorf("created = %+v", created)
	}
	if n := len(hn.certs.managedCerts); n != 1 || hn.certs.managedCerts[0].Challenge != cert.ChallengeDNS01 || hn.certs.managedCerts[0].Provider != "cloudflare" {
		t.Errorf("managed = %+v", hn.certs.managedCerts)
	}
	// 泛域名与它的根域名是两张证书。
	if rec := hn.do("POST", apiPath+"/certs", `{"domain":"example.com"}`, opt); rec.Code != http.StatusCreated {
		t.Errorf("create root next to wildcard = %d %s", rec.Code, rec.Body)
	}
	if rec := hn.do("POST", apiPath+"/certs", `{"domain":"*.example.com","challenge":"dns-01"}`, opt); rec.Code != http.StatusConflict || errorCode(t, rec) != "conflict" {
		t.Errorf("duplicate wildcard = %d %s", rec.Code, rec.Body)
	}

	// 还有证书引用时不能清除凭据。
	if rec := hn.do("DELETE", apiPath+"/dns-providers/cloudflare", "{}", opt); rec.Code != http.StatusConflict || errorCode(t, rec) != "conflict" {
		t.Errorf("delete while referenced = %d %s", rec.Code, rec.Body)
	}
	if rec := hn.do("DELETE", apiPath+"/certs/"+strconv.FormatInt(created.ID, 10), "{}", opt); rec.Code != http.StatusNoContent {
		t.Fatalf("delete cert = %d %s", rec.Code, rec.Body)
	}
	if rec := hn.do("DELETE", apiPath+"/dns-providers/route53", "{}", opt); rec.Code != http.StatusNotFound || errorCode(t, rec) != "dns_provider_not_found" {
		t.Errorf("delete unknown = %d %s", rec.Code, rec.Body)
	}
	if rec := hn.do("DELETE", apiPath+"/dns-providers/cloudflare", "{}", opt); rec.Code != http.StatusNoContent {
		t.Fatalf("delete = %d %s", rec.Code, rec.Body)
	}
	if got := decodeBody[[]dnsProviderResponse](t, hn.do("GET", apiPath+"/dns-providers", "", opt)); got[0].Configured || got[0].Fields[0].Set {
		t.Errorf("after delete = %+v", got[0])
	}
	// 凭据清除之后再申请 dns-01：dns_provider_not_configured。
	if rec := hn.do("POST", apiPath+"/certs", `{"domain":"*.other.com","challenge":"dns-01"}`, opt); rec.Code != http.StatusBadRequest || errorCode(t, rec) != "dns_provider_not_configured" {
		t.Errorf("create without credentials = %d %s", rec.Code, rec.Body)
	}
}

// selfSigned 现场生成一张覆盖 names 的自签证书，返回上传请求的 body 与私钥 PEM 里的一段（用来检查响应里没有私钥）。
func selfSigned(t *testing.T, names ...string) (body, secret string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(now.UnixNano()), DNSNames: names, NotBefore: now.Add(-time.Hour), NotAfter: now.Add(30 * 24 * time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, key.Public(), key)
	if err != nil {
		t.Fatal(err)
	}
	kder, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	certPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	keyPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: kder}))
	raw, err := json.Marshal(map[string]string{"certificate": certPEM, "private_key": keyPEM})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw), strings.Split(keyPEM, "\n")[1][8:40]
}

// 上传、替换、续签的路由：状态码、错误码，响应里没有私钥。规则本身在 cert 包里测。
func TestCertUploadRenewRoutes(t *testing.T) {
	hn := newHarness(t)
	opt := withCookie(hn.mustLogin(t))
	body, secret := selfSigned(t, "Up.Example.com", "*.up.example.com")
	noKey := func(step string, rec *httptest.ResponseRecorder) {
		t.Helper()
		if strings.Contains(rec.Body.String(), secret) || strings.Contains(rec.Body.String(), "PRIVATE KEY") {
			t.Errorf("%s: response contains the private key: %s", step, rec.Body)
		}
	}

	rec := hn.do("POST", apiPath+"/certs/upload", body, opt)
	noKey("upload", rec)
	if rec.Code != http.StatusCreated {
		t.Fatalf("upload = %d %s", rec.Code, rec.Body)
	}
	up := decodeBody[certResponse](t, rec)
	if up.Domain != "up.example.com" || up.Source != "custom" || !slices.Equal(up.Names, []string{"up.example.com", "*.up.example.com"}) ||
		up.Status != "issued" || up.Challenge != "" || up.NotAfter == nil || !strings.HasSuffix(up.CertFile, "/fullchain.pem") || up.Renewing {
		t.Errorf("uploaded = %+v", up)
	}
	if len(hn.certs.managed) != 0 {
		t.Errorf("an uploaded certificate was managed: %v", hn.certs.managed)
	}
	upPath := apiPath + "/certs/" + strconv.FormatInt(up.ID, 10)

	other, _ := selfSigned(t, "other.example.com")
	mismatched := strings.Replace(body, body[strings.Index(body, `"private_key"`):], other[strings.Index(other, `"private_key"`):], 1)
	for _, c := range []struct {
		method, path, body, code string
		status                   int
	}{
		{"POST", "/certs/upload", mismatched, "invalid_input", http.StatusBadRequest},
		{"POST", "/certs/upload", `{"certificate":"junk","private_key":"junk"}`, "invalid_input", http.StatusBadRequest},
		{"POST", "/certs/upload", `{"certificate":"x","private_key":"y","domain":"a.example.com"}`, "bad_request", http.StatusBadRequest},
		{"POST", "/certs/upload", body, "conflict", http.StatusConflict},
		{"POST", "/certs/upload", `{"certificate":"` + strings.Repeat("A", 70<<10) + `","private_key":""}`, "too_large", http.StatusRequestEntityTooLarge},
		{"PUT", upPath[len(apiPath):], other, "invalid_input", http.StatusBadRequest}, // 新证书不覆盖原域名
		{"PUT", "/certs/999", body, "cert_not_found", http.StatusNotFound},
		{"POST", upPath[len(apiPath):] + "/renew", "{}", "invalid_input", http.StatusBadRequest}, // 上传的证书用替换
		{"POST", "/certs/999/renew", "{}", "cert_not_found", http.StatusNotFound},
	} {
		rec := hn.do(c.method, apiPath+c.path, c.body, opt)
		noKey(c.method+" "+c.path, rec)
		if rec.Code != c.status || errorCode(t, rec) != c.code {
			t.Errorf("%s %s = %d %s, want %d %s", c.method, c.path, rec.Code, rec.Body, c.status, c.code)
		}
	}

	again, _ := selfSigned(t, "up.example.com")
	rec = hn.do("PUT", upPath, again, opt)
	noKey("replace", rec)
	if rec.Code != http.StatusOK {
		t.Fatalf("replace = %d %s", rec.Code, rec.Body)
	}
	if got := decodeBody[certResponse](t, rec); got.ID != up.ID || got.CertFile != up.CertFile || !slices.Equal(got.Names, []string{"up.example.com"}) {
		t.Errorf("replaced = %+v", got)
	}

	// ACME 证书：没设置好时 acme_not_configured；能续签时 202 且 renewing；进行中再点 409（这里没跑 Service.Run，续签不会收尾）。
	certs := store.NewCerts(hn.db)
	acme, err := certs.Create(context.Background(), cert.Cert{Domain: "acme.example.com", Challenge: cert.ChallengeHTTP01, Status: cert.StatusIssued, CertFile: "/c/a.crt", KeyFile: "/c/a.key", CreatedAt: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	pending, err := certs.Create(context.Background(), cert.Cert{Domain: "pending.example.com", Challenge: cert.ChallengeHTTP01, Status: cert.StatusPending, CreatedAt: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	renew := func(id int64) *httptest.ResponseRecorder {
		return hn.do("POST", apiPath+"/certs/"+strconv.FormatInt(id, 10)+"/renew", "{}", opt)
	}
	if rec := renew(acme.ID); rec.Code != http.StatusBadRequest || errorCode(t, rec) != "acme_not_configured" {
		t.Errorf("renew before ACME settings = %d %s", rec.Code, rec.Body)
	}
	if rec := hn.do("PUT", apiPath+"/cert-settings", readyCertSettings, opt); rec.Code != http.StatusOK {
		t.Fatal(rec.Body)
	}
	if rec := hn.do("PUT", apiPath+"/certs/"+strconv.FormatInt(acme.ID, 10), again, opt); rec.Code != http.StatusBadRequest || errorCode(t, rec) != "invalid_input" {
		t.Errorf("replace an ACME certificate = %d %s", rec.Code, rec.Body)
	}
	rec = renew(acme.ID)
	if rec.Code != http.StatusAccepted || !decodeBody[certResponse](t, rec).Renewing {
		t.Fatalf("renew = %d %s", rec.Code, rec.Body)
	}
	if rec := renew(acme.ID); rec.Code != http.StatusConflict || errorCode(t, rec) != "conflict" {
		t.Errorf("renew while renewing = %d %s", rec.Code, rec.Body)
	}
	if rec := renew(pending.ID); rec.Code != http.StatusConflict || errorCode(t, rec) != "conflict" {
		t.Errorf("renew while issuing = %d %s", rec.Code, rec.Body)
	}
	list := decodeBody[[]certResponse](t, hn.do("GET", apiPath+"/certs", "", opt))
	for _, c := range list {
		if c.Renewing != (c.ID == acme.ID) {
			t.Errorf("list: %s renewing = %v", c.Domain, c.Renewing)
		}
	}

	if rec := hn.do("DELETE", upPath, "{}", opt); rec.Code != http.StatusNoContent {
		t.Fatalf("delete = %d %s", rec.Code, rec.Body)
	}
	if len(hn.certs.removed) != 0 {
		t.Errorf("certmagic was asked to remove an uploaded certificate: %v", hn.certs.removed)
	}
}
