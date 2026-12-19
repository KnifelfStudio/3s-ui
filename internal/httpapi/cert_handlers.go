package httpapi

import (
	"context"
	"net/http"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/auth"
	"github.com/KnifelfStudio/cantabox/internal/cert"
)

// CertService 是证书路由需要的能力，由 *cert.Service 实现。
type CertService interface {
	List(ctx context.Context) ([]cert.Cert, error)
	Get(ctx context.Context, id int64) (cert.Cert, error)
	Create(ctx context.Context, n cert.NewCert) (cert.Cert, error)
	Upload(ctx context.Context, certPEM, keyPEM string) (cert.Cert, error)
	Replace(ctx context.Context, id int64, certPEM, keyPEM string) (cert.Cert, error)
	Renew(ctx context.Context, id int64) (cert.Cert, error)
	Delete(ctx context.Context, id int64) error
	DNSProviders(ctx context.Context) ([]cert.DNSProviderStatus, error)
	SetDNSProvider(ctx context.Context, id string, credentials map[string]string) error
	DeleteDNSProvider(ctx context.Context, id string) error
	Settings(ctx context.Context) (cert.Settings, error)
	UpdateSettings(ctx context.Context, s cert.Settings) (cert.Settings, error)
}

// certResponse 是 API 返回的证书。只有域名、状态、到期、最近一次结果，以及证书与私钥的**文件路径**
// （可直接填进入站的证书路径）；私钥内容绝不经过 API。
type certResponse struct {
	ID int64 `json:"id"`
	// Domain 是域名；泛域名写成 *.example.com，与 example.com 是两张不同的证书。
	Domain string `json:"domain"`
	// Source 是 acme（面板申请与续签）或 custom（上传的，面板不续签，到期前要替换）。
	Source string `json:"source"`
	// Names 是证书覆盖的全部域名，domain 在其中；ACME 证书只有 domain 一个。
	Names []string `json:"names"`
	// Challenge 是验证方式 http-01 / dns-01；Provider 是 dns-01 用的 DNS 提供商 id，http-01 时为空串。上传的证书两者都是空串。
	Challenge string `json:"challenge"`
	Provider  string `json:"provider"`
	// Status 是 pending（已登记）/ issuing（首次申请中）/ issued（有可用证书）/ failed（首次申请失败，certmagic 会按退避策略重试）。
	// 已有证书的续签失败保持 issued，原因看 last_error。
	Status string `json:"status"`
	// NotAfter 是到期时间，还没签发过为 null。
	NotAfter *time.Time `json:"not_after"`
	// CertFile 与 KeyFile 是签发成功后才有的绝对路径，没有时为空串。
	CertFile string `json:"cert_file"`
	KeyFile  string `json:"key_file"`
	// LastResult 是最近一次签发/续签的结果：ok、error，还没有过结果为空串；失败原因在 LastError。
	LastResult   string     `json:"last_result"`
	LastError    string     `json:"last_error"`
	LastResultAt *time.Time `json:"last_result_at"`
	CreatedAt    time.Time  `json:"created_at"`
	// Renewing 表示手动续签还在进行中（结果出来后写进 last_result）。
	Renewing bool `json:"renewing"`
}

func optTime(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

func toCertResponse(c cert.Cert) certResponse {
	return certResponse{
		ID: c.ID, Domain: c.Domain, Source: string(c.Source), Names: c.Names,
		Challenge: string(c.Challenge), Provider: c.Provider, Status: string(c.Status), NotAfter: optTime(c.NotAfter),
		CertFile: c.CertFile, KeyFile: c.KeyFile,
		LastResult: string(c.LastResult), LastError: c.LastError, LastResultAt: optTime(c.LastResultAt), CreatedAt: c.CreatedAt,
		Renewing: c.Renewing,
	}
}

type createCertRequest struct {
	Domain string `json:"domain"`
	// Challenge 缺省 http-01；泛域名必须是 dns-01。
	Challenge string `json:"challenge"`
	// Provider 只用于 dns-01，缺省取第一家已配置的提供商。
	Provider string `json:"provider"`
}

func (s *server) handleListCerts(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	list, err := s.cfg.Certs.List(r.Context())
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	out := make([]certResponse, 0, len(list)) // 空列表要编码成 []，不是 null
	for _, c := range list {
		out = append(out, toCertResponse(c))
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *server) handleGetCert(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	id, ok := s.pathID(w, r, cert.ErrNotFound)
	if !ok {
		return
	}
	c, err := s.cfg.Certs.Get(r.Context(), id)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toCertResponse(c))
}

// handleCreateCert 登记域名并立即返回 201（状态 pending），签发在后台进行，结果之后从列表里看。
func (s *server) handleCreateCert(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	var req createCertRequest
	if err := decodeJSON(w, r, &req); err != nil {
		s.writeError(w, r, err)
		return
	}
	c, err := s.cfg.Certs.Create(r.Context(), cert.NewCert{Domain: req.Domain, Challenge: cert.Challenge(req.Challenge), Provider: req.Provider})
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, toCertResponse(c))
}

// uploadCertRequest 是上传或替换的证书：PEM 原文。私钥只写不读，响应里只有它落盘的路径。
// 请求体受 decodeJSON 的 64 KiB 限制，一条完整的证书链加私钥只有几 KB。
type uploadCertRequest struct {
	Certificate string `json:"certificate"` // 证书链，叶子在前
	PrivateKey  string `json:"private_key"`
}

// handleUploadCert 保存上传的证书，域名取自证书，201 返回状态已是 issued 的证书。
func (s *server) handleUploadCert(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	var req uploadCertRequest
	if err := decodeJSON(w, r, &req); err != nil {
		s.writeError(w, r, err)
		return
	}
	c, err := s.cfg.Certs.Upload(r.Context(), req.Certificate, req.PrivateKey)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, toCertResponse(c))
}

// handleReplaceCert 用新的 PEM 替换上传的证书（新证书要覆盖原来的域名），路径不变，引用它的入站与面板 HTTPS 随即用上新证书。
func (s *server) handleReplaceCert(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	id, ok := s.pathID(w, r, cert.ErrNotFound)
	if !ok {
		return
	}
	var req uploadCertRequest
	if err := decodeJSON(w, r, &req); err != nil {
		s.writeError(w, r, err)
		return
	}
	c, err := s.cfg.Certs.Replace(r.Context(), id, req.Certificate, req.PrivateKey)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toCertResponse(c))
}

// handleRenewCert 让 ACME 证书立即续签，202：续签在后台进行，结果之后从列表里看（renewing 变回 false，last_result 更新）。
func (s *server) handleRenewCert(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	id, ok := s.pathID(w, r, cert.ErrNotFound)
	if !ok {
		return
	}
	c, err := s.cfg.Certs.Renew(r.Context(), id)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusAccepted, toCertResponse(c))
}

func (s *server) handleDeleteCert(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	id, ok := s.pathID(w, r, cert.ErrNotFound)
	if !ok {
		return
	}
	if err := s.cfg.Certs.Delete(r.Context(), id); err != nil {
		s.writeError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type caResponse struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	TermsURL string `json:"terms_url"`
}

type certSettingsResponse struct {
	Email string `json:"email"`
	CA    string `json:"ca"`
	// Agreed 是用户已同意所选 CA 的服务条款（terms_url）；没同意不能申请证书。
	Agreed bool `json:"agreed"`
	// HTTPPort 是 HTTP-01 验证在本机监听的端口，缺省 80；前面有端口转发时填转发的目标端口。
	HTTPPort int `json:"http_port"`
	// CAs 是可选的 CA，表单据此渲染。
	CAs []caResponse `json:"cas"`
}

func toCertSettingsResponse(v cert.Settings) certSettingsResponse {
	cas := cert.CAs()
	out := certSettingsResponse{Email: v.Email, CA: string(v.CA), Agreed: v.Agreed, HTTPPort: v.HTTPPort, CAs: make([]caResponse, 0, len(cas))}
	for _, c := range cas {
		out.CAs = append(out.CAs, caResponse{ID: string(c.ID), Name: c.Name, TermsURL: c.TermsURL})
	}
	return out
}

// certSettingsRequest 是整体替换，不是补丁：漏写的字段按空/缺省处理。
type certSettingsRequest struct {
	Email    string `json:"email"`
	CA       string `json:"ca"`
	Agreed   bool   `json:"agreed"`
	HTTPPort int    `json:"http_port"`
}

func (s *server) handleGetCertSettings(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	v, err := s.cfg.Certs.Settings(r.Context())
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toCertSettingsResponse(v))
}

func (s *server) handleUpdateCertSettings(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	var req certSettingsRequest
	if err := decodeJSON(w, r, &req); err != nil {
		s.writeError(w, r, err)
		return
	}
	saved, err := s.cfg.Certs.UpdateSettings(r.Context(), cert.Settings{Email: req.Email, CA: cert.CA(req.CA), Agreed: req.Agreed, HTTPPort: req.HTTPPort})
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toCertSettingsResponse(saved))
}

// dnsFieldResponse 描述提供商的一项凭据。Set 只表示"已设置"：凭据的值（以及密文）绝不经 API 返回，
// 前端在已设置时显示"已设置，留空保持不变"。
type dnsFieldResponse struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	Secret   bool   `json:"secret"`
	Required bool   `json:"required"`
	Set      bool   `json:"set"`
}

type dnsProviderResponse struct {
	ID         string             `json:"id"`
	Name       string             `json:"name"`
	Configured bool               `json:"configured"`
	Fields     []dnsFieldResponse `json:"fields"`
}

func toDNSProviderResponse(p cert.DNSProviderStatus) dnsProviderResponse {
	out := dnsProviderResponse{ID: p.Spec.ID, Name: p.Spec.Name, Configured: p.Configured, Fields: make([]dnsFieldResponse, 0, len(p.Spec.Fields))}
	for _, f := range p.Spec.Fields {
		out.Fields = append(out.Fields, dnsFieldResponse{ID: f.ID, Label: f.Label, Secret: f.Secret, Required: f.Required, Set: p.Set[f.ID]})
	}
	return out
}

func (s *server) handleListDNSProviders(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	list, err := s.cfg.Certs.DNSProviders(r.Context())
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	out := make([]dnsProviderResponse, 0, len(list))
	for _, p := range list {
		out = append(out, toDNSProviderResponse(p))
	}
	writeJSON(w, http.StatusOK, out)
}

// dnsProviderRequest 的 credentials 按提供商的字段定义给出；空字符串表示保持原值，非空才更换。
type dnsProviderRequest struct {
	Credentials map[string]string `json:"credentials"`
}

// handleSetDNSProvider 保存凭据并返回提供商的新状态（同列表里的一项，不含凭据）。
// 不联网验证 Token：对不对要到签发时才知道，错误出现在证书的 last_error 里。
func (s *server) handleSetDNSProvider(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	var req dnsProviderRequest
	if err := decodeJSON(w, r, &req); err != nil {
		s.writeError(w, r, err)
		return
	}
	id := r.PathValue("id")
	if err := s.cfg.Certs.SetDNSProvider(r.Context(), id, req.Credentials); err != nil {
		s.writeError(w, r, err)
		return
	}
	list, err := s.cfg.Certs.DNSProviders(r.Context())
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	for _, p := range list {
		if p.Spec.ID == id {
			writeJSON(w, http.StatusOK, toDNSProviderResponse(p))
			return
		}
	}
	s.writeError(w, r, cert.ErrUnknownProvider)
}

func (s *server) handleDeleteDNSProvider(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	if err := s.cfg.Certs.DeleteDNSProvider(r.Context(), r.PathValue("id")); err != nil {
		s.writeError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
