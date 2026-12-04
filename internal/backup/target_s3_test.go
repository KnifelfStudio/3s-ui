package backup

import (
	"context"
	"encoding/xml"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// 签名用 AWS 文档里公开的示例向量核对：IAM 的 GET（Signature Version 4 的通用示例，签了 content-type）
// 与 S3 的 GET Object（S3 的 Authorization 头示例，签了 range 与 x-amz-content-sha256）。
func TestSignV4Vectors(t *testing.T) {
	tests := []struct {
		name, method, url string
		header            map[string]string
		payload           string
		keyID, secret     string
		region, service   string
		at                time.Time
		signed, signature string
	}{
		{
			name: "iam ListUsers", method: "GET", url: "https://iam.amazonaws.com/?Action=ListUsers&Version=2010-05-08",
			header:  map[string]string{"Content-Type": "application/x-www-form-urlencoded; charset=utf-8"},
			payload: emptySHA256, keyID: "AKIDEXAMPLE", secret: "wJalrXUtnFEMI/K7MDENG+bPxRfiCYEXAMPLEKEY",
			region: "us-east-1", service: "iam", at: time.Date(2015, 8, 30, 12, 36, 0, 0, time.UTC),
			signed: "content-type;host;x-amz-date", signature: "5d672d79c15b13162d9279b0855cfba6789a8edb4c82c400e06b5924a6f2b5d7",
		},
		{
			name: "s3 GET Object", method: "GET", url: "https://examplebucket.s3.amazonaws.com/test.txt",
			header:  map[string]string{"Range": "bytes=0-9", "X-Amz-Content-Sha256": emptySHA256},
			payload: emptySHA256, keyID: "AKIAIOSFODNN7EXAMPLE", secret: "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY",
			region: "us-east-1", service: "s3", at: time.Date(2013, 5, 24, 0, 0, 0, 0, time.UTC),
			signed: "host;range;x-amz-content-sha256;x-amz-date", signature: "f0e8bdb87c964420e857bd35b5d6ed310bd44f0170aba48dd91039c6036bdb41",
		},
		{
			name: "s3 GET Bucket (list objects)", method: "GET", url: "https://examplebucket.s3.amazonaws.com/?max-keys=2&prefix=J",
			header:  map[string]string{"X-Amz-Content-Sha256": emptySHA256},
			payload: emptySHA256, keyID: "AKIAIOSFODNN7EXAMPLE", secret: "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY",
			region: "us-east-1", service: "s3", at: time.Date(2013, 5, 24, 0, 0, 0, 0, time.UTC),
			signed: "host;x-amz-content-sha256;x-amz-date", signature: "34b48302e7b5fa45bde8084f4b7868a86f0a534bc59db6670ed5711ef69dc6f7",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(tt.method, tt.url, nil)
			req.Host = "" // httptest 会填 Host，签名应当取 URL 的主机
			for k, v := range tt.header {
				req.Header.Set(k, v)
			}
			signV4(req, tt.payload, tt.keyID, tt.secret, tt.region, tt.service, tt.at)
			want := "AWS4-HMAC-SHA256 Credential=" + tt.keyID + "/" + tt.at.Format("20060102") + "/" + tt.region + "/" + tt.service +
				"/aws4_request, SignedHeaders=" + tt.signed + ", Signature=" + tt.signature
			if got := req.Header.Get("Authorization"); got != want {
				t.Errorf("Authorization =\n %s\nwant\n %s", got, want)
			}
		})
	}
}

func TestURIEncode(t *testing.T) {
	tests := []struct{ in, slash, noSlash string }{
		{"abc-_.~XYZ09", "abc-_.~XYZ09", "abc-_.~XYZ09"},
		{"a/b c+d=e", "a%2Fb%20c%2Bd%3De", "a/b%20c%2Bd%3De"},
		{"é", "%C3%A9", "%C3%A9"},
	}
	for _, tt := range tests {
		if got := uriEncode(tt.in, true); got != tt.slash {
			t.Errorf("uriEncode(%q, true) = %q, want %q", tt.in, got, tt.slash)
		}
		if got := uriEncode(tt.in, false); got != tt.noSlash {
			t.Errorf("uriEncode(%q, false) = %q, want %q", tt.in, got, tt.noSlash)
		}
	}
	q := url.Values{"prefix": {"a/"}, "list-type": {"2"}, "continuation-token": {"x+y/z="}, "delimiter": {"/"}}
	if got, want := canonicalQuery(q), "continuation-token=x%2By%2Fz%3D&delimiter=%2F&list-type=2&prefix=a%2F"; got != want {
		t.Errorf("canonicalQuery = %q, want %q", got, want)
	}
}

func TestNewS3TargetValidation(t *testing.T) {
	base := map[string]string{"endpoint": "https://s3.example.com", "bucket": "my-bucket", "access_key_id": "AK", "secret_access_key": "SK", "addressing": "path"}
	with := func(k, v string) map[string]string {
		m := map[string]string{}
		for a, b := range base {
			m[a] = b
		}
		m[k] = v
		return m
	}
	tests := []struct {
		name   string
		values map[string]string
		ok     bool
	}{
		{"valid", base, true},
		{"loopback http", with("endpoint", "http://127.0.0.1:9000"), true},
		{"plain http", with("endpoint", "http://s3.example.com"), false},
		{"endpoint with a path", with("endpoint", "https://s3.example.com/bucket"), false},
		{"endpoint with credentials", with("endpoint", "https://u:p@s3.example.com"), false},
		{"bad bucket", with("bucket", "My_Bucket"), false},
		{"bad region", with("region", "US East"), false},
		{"nested prefix", with("prefix", "/a/b/"), true},
		{"prefix with ..", with("prefix", "a/../b"), false},
		{"prefix with space", with("prefix", "a b"), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := newS3Target(tt.values)
			if (err == nil) != tt.ok {
				t.Errorf("err = %v, want ok=%v", err, tt.ok)
			}
		})
	}
}

// fakeS3 是一个最小的 S3：记下每个请求的方法、路径、Host 与签名头，对象存在内存里，ListObjectsV2 每页最多 2 个。
type fakeS3 struct {
	mu      sync.Mutex
	objects map[string][]byte // key 含存储桶之后的部分
	reqs    []string
	auth    []string
}

func (f *fakeS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reqs = append(f.reqs, r.Method+" "+r.Host+" "+r.URL.RequestURI())
	f.auth = append(f.auth, r.Header.Get("Authorization"))
	if r.Header.Get("X-Amz-Date") == "" || r.Header.Get("X-Amz-Content-Sha256") == "" {
		http.Error(w, "unsigned", http.StatusForbidden)
		return
	}
	key := strings.TrimPrefix(r.URL.Path, "/bkt/")
	switch {
	case r.Method == http.MethodPut:
		b, _ := io.ReadAll(r.Body)
		f.objects[key] = b
	case r.Method == http.MethodDelete:
		delete(f.objects, key)
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodGet && r.URL.Query().Get("list-type") == "2":
		prefix := r.URL.Query().Get("prefix")
		var keys []string
		for k := range f.objects {
			if strings.HasPrefix(k, prefix) {
				keys = append(keys, k)
			}
		}
		slices.Sort(keys)
		start := 0
		if tok := r.URL.Query().Get("continuation-token"); tok != "" {
			start = slices.Index(keys, tok)
		}
		type content struct{ Key string }
		res := struct {
			XMLName               xml.Name `xml:"ListBucketResult"`
			Contents              []content
			IsTruncated           bool
			NextContinuationToken string `xml:",omitempty"`
		}{}
		end := min(start+2, len(keys))
		for _, k := range keys[start:end] {
			res.Contents = append(res.Contents, content{k})
		}
		if end < len(keys) {
			res.IsTruncated, res.NextContinuationToken = true, keys[end]
		}
		_ = xml.NewEncoder(w).Encode(res)
	default:
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `<Error><Code>NoSuchKey</Code><Message>x</Message></Error>`)
	}
}

func TestS3Target(t *testing.T) {
	fake := &fakeS3{objects: map[string][]byte{"other/x": []byte("x"), "3s/sub/y": []byte("y")}}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	tg, err := newS3Target(map[string]string{"endpoint": srv.URL, "bucket": "bkt", "prefix": "3s", "access_key_id": "AK", "secret_access_key": "SK", "addressing": "path"})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, n := range []string{"a", "b", "c"} {
		if err := tg.Put(ctx, n, strings.NewReader("content "+n), int64(len("content "+n))); err != nil {
			t.Fatalf("Put %s: %v", n, err)
		}
	}
	if string(fake.objects["3s/b"]) != "content b" {
		t.Errorf("objects = %v", fake.objects)
	}
	names, err := tg.List(ctx) // 三个对象分两页；别的前缀、子目录里的都不算
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(names, []string{"a", "b", "c"}) {
		t.Errorf("List = %v", names)
	}
	if err := tg.Delete(ctx, "b"); err != nil {
		t.Fatal(err)
	}
	if _, ok := fake.objects["3s/b"]; ok {
		t.Error("Delete left the object")
	}
	if !strings.HasPrefix(fake.auth[0], "AWS4-HMAC-SHA256 Credential=AK/") || !strings.Contains(fake.auth[0], "/us-east-1/s3/aws4_request") {
		t.Errorf("Authorization = %q", fake.auth[0])
	}
	if want := "PUT " + srv.Listener.Addr().String() + " /bkt/3s/a"; fake.reqs[0] != want {
		t.Errorf("first request = %q, want %q", fake.reqs[0], want)
	}

	// 出错时带上 S3 的错误码，不带别的（响应里的 Message 可能回显请求内容）。
	denied := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, `<Error><Code>SignatureDoesNotMatch</Code><Message>secret stuff</Message></Error>`)
	}))
	defer denied.Close()
	bad, _ := newS3Target(map[string]string{"endpoint": denied.URL, "bucket": "bkt", "access_key_id": "AK", "secret_access_key": "SK", "addressing": "path"})
	err = bad.Put(ctx, "a", strings.NewReader("x"), 1)
	if err == nil || !strings.Contains(err.Error(), "403") || !strings.Contains(err.Error(), "SignatureDoesNotMatch") || strings.Contains(err.Error(), "secret") {
		t.Errorf("Put error = %v", err)
	}
}

func TestS3VirtualHostURL(t *testing.T) {
	tg, err := newS3Target(map[string]string{"endpoint": "https://s3.example.com", "bucket": "bkt", "prefix": "p", "access_key_id": "AK", "secret_access_key": "SK", "addressing": "virtual-host"})
	if err != nil {
		t.Fatal(err)
	}
	s := tg.(*s3Target)
	if got := s.url("p/a").String(); got != "https://bkt.s3.example.com/p/a" {
		t.Errorf("object url = %s", got)
	}
	if got := s.url("").String(); got != "https://bkt.s3.example.com/" {
		t.Errorf("bucket url = %s", got)
	}
	s.virtual = false
	if got := s.url("").String(); got != "https://s3.example.com/bkt" {
		t.Errorf("path-style bucket url = %s", got)
	}
}
