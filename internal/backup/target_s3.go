package backup

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

// S3 兼容存储（AWS S3、Cloudflare R2、Backblaze B2、MinIO……）只用到 PUT、ListObjectsV2、DELETE 三个请求，
// 所以手写 Signature Version 4 签名（signV4，用 AWS 文档的示例向量测试），不引入整套 aws-sdk。
func init() {
	registerTarget(TargetSpec{
		ID:     "s3",
		Name:   "S3 兼容存储",
		Remote: true,
		Fields: []TargetField{
			{ID: "endpoint", Label: "Endpoint", Required: true, Hint: "https://s3.us-east-1.amazonaws.com"},
			{ID: "region", Label: "Region", Hint: "us-east-1（Cloudflare R2 填 auto）"},
			{ID: "bucket", Label: "Bucket", Required: true},
			{ID: "prefix", Label: "目录前缀", Hint: "cantabox/"},
			{ID: "access_key_id", Label: "Access Key ID", Required: true},
			{ID: "secret_access_key", Label: "Secret Access Key", Secret: true, Required: true},
			// path：<endpoint>/<bucket>/<key>，MinIO 等自建服务的缺省；virtual-host：<bucket>.<endpoint 的主机>/<key>，AWS 推荐。
			{ID: "addressing", Label: "寻址方式", Options: []string{"path", "virtual-host"}},
		},
		New: newS3Target,
	})
}

var (
	bucketRe    = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)
	regionRe    = regexp.MustCompile(`^[a-z0-9-]{1,32}$`)
	prefixSegRe = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
	s3CodeRe    = regexp.MustCompile(`^[A-Za-z0-9.]{1,64}$`)
)

func newS3Target(v map[string]string) (Target, error) {
	u, err := remoteURL(v["endpoint"])
	if err != nil {
		return nil, err
	}
	if u.Path != "" && u.Path != "/" {
		return nil, &InputError{Msg: "the endpoint must not contain a path; put the folder in prefix"}
	}
	u.Path, u.RawPath = "", ""
	if !bucketRe.MatchString(v["bucket"]) {
		return nil, &InputError{Msg: "bucket must be 3-63 characters of lowercase letters, digits, dots and hyphens"}
	}
	region := v["region"]
	if region == "" {
		region = "us-east-1"
	}
	if !regionRe.MatchString(region) {
		return nil, &InputError{Msg: "region must be lowercase letters, digits and hyphens, like us-east-1"}
	}
	// 前缀的字符集收窄到不需要转义的范围：签名里的路径与实际发出的路径就不会因为转义规则不同而对不上。
	prefix := strings.Trim(v["prefix"], "/")
	if prefix != "" {
		for _, seg := range strings.Split(prefix, "/") {
			if !prefixSegRe.MatchString(seg) || seg == "." || seg == ".." {
				return nil, &InputError{Msg: "prefix must be folder names of letters, digits, dots, hyphens and underscores separated by /"}
			}
		}
		prefix += "/"
	}
	return &s3Target{
		endpoint: u, bucket: v["bucket"], prefix: prefix, region: region,
		keyID: v["access_key_id"], secret: v["secret_access_key"], virtual: v["addressing"] == "virtual-host",
		client: newRemoteClient(), now: time.Now,
	}, nil
}

type s3Target struct {
	endpoint              *url.URL // 只有 scheme 与 host
	bucket, prefix        string   // prefix 为空或以 / 结尾
	region, keyID, secret string
	virtual               bool
	client                *http.Client
	now                   func() time.Time
}

// url 是对象 key 的地址；key 为空时是存储桶本身（列目录用）。
func (t *s3Target) url(key string) *url.URL {
	u := *t.endpoint
	switch {
	case t.virtual:
		u.Host = t.bucket + "." + u.Host
		u.Path = "/" + key
	case key == "":
		u.Path = "/" + t.bucket
	default:
		u.Path = "/" + t.bucket + "/" + key
	}
	return &u
}

func (t *s3Target) do(ctx context.Context, method string, u *url.URL, body io.Reader, size int64, payloadHash string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, u.String(), body)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.ContentLength = size
	}
	req.Header.Set("X-Amz-Content-Sha256", payloadHash)
	signV4(req, payloadHash, t.keyID, t.secret, t.region, "s3", t.now())
	resp, err := t.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("S3 %s: %w", method, err)
	}
	return resp, nil
}

// s3Error 带上 S3 的错误码（如 SignatureDoesNotMatch、NoSuchBucket），不带其余的响应内容。
func s3Error(op string, resp *http.Response) error {
	var e struct {
		Code string `xml:"Code"`
	}
	_ = xml.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&e)
	if s3CodeRe.MatchString(e.Code) {
		return fmt.Errorf("S3 %s: %s (%s)", op, resp.Status, e.Code)
	}
	return fmt.Errorf("S3 %s: %s", op, resp.Status)
}

func (t *s3Target) Put(ctx context.Context, name string, r io.ReadSeeker, size int64) error {
	// 签名要内容的 SHA-256：先读一遍算哈希，再从头上传（比 UNSIGNED-PAYLOAD 兼容面更广，也让服务端校验内容）。
	h := sha256.New()
	if _, err := io.Copy(h, io.LimitReader(r, size)); err != nil {
		return fmt.Errorf("hash backup: %w", err)
	}
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return err
	}
	resp, err := t.do(ctx, http.MethodPut, t.url(t.prefix+name), uploadBody(r, size), size, hex.EncodeToString(h.Sum(nil)))
	if err != nil {
		return err
	}
	defer drain(resp)
	if resp.StatusCode/100 != 2 {
		return s3Error("PUT", resp)
	}
	return nil
}

// maxListPages 是 ListObjectsV2 翻页的上限（每页至多 1000 个），防止对端一直说"还有"。
const maxListPages = 100

func (t *s3Target) List(ctx context.Context) ([]string, error) {
	var names []string
	token := ""
	for range maxListPages {
		q := url.Values{"list-type": {"2"}, "prefix": {t.prefix}, "delimiter": {"/"}}
		if token != "" {
			q.Set("continuation-token", token)
		}
		u := t.url("")
		u.RawQuery = canonicalQuery(q) // 发出去的与签名里的逐字节相同
		resp, err := t.do(ctx, http.MethodGet, u, nil, 0, emptySHA256)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode != http.StatusOK {
			err := s3Error("list", resp)
			drain(resp)
			return nil, err
		}
		var page struct {
			Contents []struct {
				Key string `xml:"Key"`
			} `xml:"Contents"`
			IsTruncated           bool   `xml:"IsTruncated"`
			NextContinuationToken string `xml:"NextContinuationToken"`
		}
		err = xml.NewDecoder(io.LimitReader(resp.Body, maxListBytes)).Decode(&page)
		drain(resp)
		if err != nil {
			return nil, fmt.Errorf("S3 list: bad response: %w", err)
		}
		for _, c := range page.Contents {
			if name, ok := strings.CutPrefix(c.Key, t.prefix); ok && name != "" && !strings.Contains(name, "/") {
				names = append(names, name)
			}
		}
		if !page.IsTruncated || page.NextContinuationToken == "" {
			return names, nil
		}
		token = page.NextContinuationToken
	}
	return nil, fmt.Errorf("S3 list: more than %d pages", maxListPages)
}

func (t *s3Target) Delete(ctx context.Context, name string) error {
	resp, err := t.do(ctx, http.MethodDelete, t.url(t.prefix+name), nil, 0, emptySHA256)
	if err != nil {
		return err
	}
	defer drain(resp)
	if resp.StatusCode/100 != 2 && resp.StatusCode != http.StatusNotFound {
		return s3Error("DELETE", resp)
	}
	return nil
}

const emptySHA256 = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"

// signV4 按 AWS Signature Version 4 给 req 签名（设置 X-Amz-Date 与 Authorization）。签的是 host 与 req.Header 里的全部头：
// 调用方只放要签的头，http 包在发送时才加的（User-Agent、Content-Length 等）不在其中，也不需要签。
func signV4(req *http.Request, payloadHash, keyID, secret, region, service string, now time.Time) {
	stamp := now.UTC().Format("20060102T150405Z")
	day := stamp[:8]
	req.Header.Set("X-Amz-Date", stamp)

	host := req.Host
	if host == "" {
		host = req.URL.Host
	}
	headers := map[string]string{"host": host}
	for k, vs := range req.Header {
		trimmed := make([]string, len(vs))
		for i, v := range vs {
			trimmed[i] = strings.Join(strings.Fields(v), " ")
		}
		headers[strings.ToLower(k)] = strings.Join(trimmed, ",")
	}
	names := slices.Sorted(maps.Keys(headers))
	var canon strings.Builder
	for _, n := range names {
		canon.WriteString(n + ":" + headers[n] + "\n")
	}
	signed := strings.Join(names, ";")
	path := req.URL.Path
	if path == "" {
		path = "/"
	}
	creq := strings.Join([]string{req.Method, uriEncode(path, false), canonicalQuery(req.URL.Query()), canon.String(), signed, payloadHash}, "\n")
	scope := day + "/" + region + "/" + service + "/aws4_request"
	sum := sha256.Sum256([]byte(creq))
	toSign := "AWS4-HMAC-SHA256\n" + stamp + "\n" + scope + "\n" + hex.EncodeToString(sum[:])

	key := []byte("AWS4" + secret)
	for _, part := range []string{day, region, service, "aws4_request"} {
		key = hmacSHA256(key, part)
	}
	req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+keyID+"/"+scope+", SignedHeaders="+signed+", Signature="+hex.EncodeToString(hmacSHA256(key, toSign)))
}

func hmacSHA256(key []byte, data string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(data))
	return m.Sum(nil)
}

// uriEncode 是 SigV4 的转义：除 A-Z a-z 0-9 - _ . ~ 之外的字节一律 %XX（大写），路径里的 / 保留。
func uriEncode(s string, encodeSlash bool) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if 'A' <= c && c <= 'Z' || 'a' <= c && c <= 'z' || '0' <= c && c <= '9' || c == '-' || c == '_' || c == '.' || c == '~' || c == '/' && !encodeSlash {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

// canonicalQuery 按键（同键按值）排序，键值都用 uriEncode 转义，没有值的也写 "="。
func canonicalQuery(q url.Values) string {
	var pairs []string
	for _, k := range slices.Sorted(maps.Keys(q)) {
		vs := slices.Clone(q[k])
		slices.Sort(vs)
		for _, v := range vs {
			pairs = append(pairs, uriEncode(k, true)+"="+uriEncode(v, true))
		}
	}
	return strings.Join(pairs, "&")
}
