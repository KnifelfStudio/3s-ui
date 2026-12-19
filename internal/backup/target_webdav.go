package backup

import (
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
)

func init() {
	registerTarget(TargetSpec{
		ID:     "webdav",
		Name:   "WebDAV",
		Remote: true,
		Fields: []TargetField{
			{ID: "url", Label: "文件夹地址", Required: true, Hint: "https://dav.example.com/backups/cantabox/"},
			{ID: "username", Label: "用户名"},
			{ID: "password", Label: "密码", Secret: true},
		},
		New: func(v map[string]string) (Target, error) {
			u, err := remoteURL(v["url"])
			if err != nil {
				return nil, err
			}
			if !strings.HasSuffix(u.Path, "/") {
				u.Path += "/"
				u.RawPath = ""
			}
			return &webdavTarget{base: u, user: v["username"], pass: v["password"], client: newRemoteClient()}, nil
		},
	})
}

// webdavTarget 用标准的 PUT、PROPFIND（Depth: 1）、DELETE 操作一个文件夹，Basic 认证。文件夹要事先建好：
// 自动 MKCOL 多半只是把"地址填错了"变成"在别处建了个文件夹"。
type webdavTarget struct {
	base       *url.URL // 以 / 结尾
	user, pass string
	client     *http.Client
}

func (t *webdavTarget) do(ctx context.Context, method, target string, body io.Reader, size int64, header http.Header) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.ContentLength = size
	}
	for k, v := range header {
		req.Header[k] = v
	}
	if t.user != "" || t.pass != "" {
		req.SetBasicAuth(t.user, t.pass)
	}
	resp, err := t.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("WebDAV %s: %w", method, err)
	}
	return resp, nil
}

// davError 只给状态码与常见原因，不带响应体：有的服务器会把请求头回显在错误页里。
func davError(method string, resp *http.Response) error {
	hint := ""
	switch resp.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		hint = " (check the username and password)"
	case http.StatusNotFound, http.StatusConflict:
		hint = " (does the folder exist?)"
	case http.StatusMovedPermanently, http.StatusFound, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		hint = " (redirects are not followed, use the final address)"
	}
	return fmt.Errorf("WebDAV %s: %s%s", method, resp.Status, hint)
}

func (t *webdavTarget) Put(ctx context.Context, name string, r io.ReadSeeker, size int64) error {
	resp, err := t.do(ctx, http.MethodPut, t.base.JoinPath(name).String(), uploadBody(r, size), size, nil)
	if err != nil {
		return err
	}
	defer drain(resp)
	if resp.StatusCode/100 != 2 {
		return davError("PUT", resp)
	}
	return nil
}

const propfindBody = `<?xml version="1.0" encoding="utf-8"?><d:propfind xmlns:d="DAV:"><d:prop><d:resourcetype/></d:prop></d:propfind>`

func (t *webdavTarget) List(ctx context.Context) ([]string, error) {
	header := http.Header{"Depth": {"1"}, "Content-Type": {"application/xml; charset=utf-8"}}
	resp, err := t.do(ctx, "PROPFIND", t.base.String(), strings.NewReader(propfindBody), int64(len(propfindBody)), header)
	if err != nil {
		return nil, err
	}
	defer drain(resp)
	if resp.StatusCode != http.StatusMultiStatus {
		return nil, davError("PROPFIND", resp)
	}
	// 不写命名空间的标签匹配任意命名空间里的同名元素：服务器给 DAV: 用什么前缀都行。
	var ms struct {
		Responses []struct {
			Href       string     `xml:"href"`
			Collection []struct{} `xml:"propstat>prop>resourcetype>collection"`
		} `xml:"response"`
	}
	if err := xml.NewDecoder(io.LimitReader(resp.Body, maxListBytes)).Decode(&ms); err != nil {
		return nil, fmt.Errorf("WebDAV PROPFIND: bad response: %w", err)
	}
	self := path.Clean(t.base.Path)
	var names []string
	for _, r := range ms.Responses {
		// href 是绝对 URL 或绝对路径，按 URL 转义；文件夹自己也在里面。
		u, err := url.Parse(strings.TrimSpace(r.Href))
		if err != nil || len(r.Collection) > 0 {
			continue
		}
		p := path.Clean(u.Path)
		if p == self || path.Dir(p) != self {
			continue
		}
		names = append(names, path.Base(p))
	}
	return names, nil
}

func (t *webdavTarget) Delete(ctx context.Context, name string) error {
	resp, err := t.do(ctx, http.MethodDelete, t.base.JoinPath(name).String(), nil, 0, nil)
	if err != nil {
		return err
	}
	defer drain(resp)
	if resp.StatusCode/100 != 2 && resp.StatusCode != http.StatusNotFound {
		return davError("DELETE", resp)
	}
	return nil
}
