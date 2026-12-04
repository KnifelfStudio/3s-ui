package httpapi

import (
	"bytes"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

// 这组测试让 openapi.yaml 与代码保持一致：它是手写的，没有测试盯着就会悄悄过期。
// 新增或改动端点时必须同步更新文档，否则下面的测试失败。

var openAPIMethods = []string{"get", "put", "post", "delete", "patch"}

func loadSpec(t *testing.T) map[string]any {
	t.Helper()
	var doc map[string]any
	if err := yaml.Unmarshal(openAPISpec, &doc); err != nil {
		t.Fatalf("openapi.yaml is not valid YAML: %v", err)
	}
	return doc
}

// specOps 返回文档里的全部操作："METHOD /path" → 操作对象。
func specOps(t *testing.T, doc map[string]any) map[string]map[string]any {
	t.Helper()
	paths, _ := doc["paths"].(map[string]any)
	if len(paths) == 0 {
		t.Fatal("openapi.yaml has no paths")
	}
	ops := map[string]map[string]any{}
	for path, item := range paths {
		for k, v := range item.(map[string]any) {
			if !slices.Contains(openAPIMethods, k) {
				if k != "servers" && k != "parameters" {
					t.Errorf("path %s has unexpected key %q", path, k)
				}
				continue
			}
			ops[strings.ToUpper(k)+" "+path] = v.(map[string]any)
		}
	}
	return ops
}

// registeredOps 把路由表换成同样的 "METHOD /path"。面板 API 的路径不含面板路径前缀（文档的 servers 里有）；
// 订阅端点注册时不带方法（见 build 里的理由），在文档里是 GET。其余不带方法的模式只允许是已知的兜底（SPA、404）。
func registeredOps(t *testing.T, routes []string) map[string]bool {
	t.Helper()
	got := map[string]bool{}
	for _, pat := range routes {
		method, path, hasMethod := strings.Cut(pat, " ")
		if !hasMethod {
			method, path = "", pat
		}
		switch {
		case path == "/" || path == "/api/v1/" || path == "/testpanel/":
			continue // 前端、未知 API 的 404、面板路径前缀本身
		case strings.HasPrefix(path, "/sub/") && !hasMethod:
			got["GET "+path] = true
		case hasMethod && strings.HasPrefix(path, "/api/v1/"):
			got[method+" "+path] = true
		default:
			t.Errorf("route %q is neither a documented API route nor a known catch-all; teach registeredOps about it", pat)
		}
	}
	return got
}

func TestOpenAPIMatchesRoutes(t *testing.T) {
	hn := newHarness(t)
	ops := specOps(t, loadSpec(t))
	routes := registeredOps(t, hn.routes)

	for r := range routes {
		if _, ok := ops[r]; !ok {
			t.Errorf("route %q is registered but missing from openapi.yaml", r)
		}
	}
	for d := range ops {
		if !routes[d] {
			t.Errorf("openapi.yaml documents %q but no such route is registered", d)
		}
	}
	if len(routes) < 100 {
		t.Errorf("only %d routes found; the route recorder is probably broken", len(routes))
	}
}

// resolveRef 解析 "#/components/…" 形式的引用。
func resolveRef(doc map[string]any, ref string) (any, bool) {
	if !strings.HasPrefix(ref, "#/") {
		return nil, false
	}
	var cur any = doc
	for _, seg := range strings.Split(ref[2:], "/") {
		seg = strings.ReplaceAll(strings.ReplaceAll(seg, "~1", "/"), "~0", "~")
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		if cur, ok = m[seg]; !ok {
			return nil, false
		}
	}
	return cur, true
}

func TestOpenAPIRefsResolve(t *testing.T) {
	doc := loadSpec(t)
	n := 0
	var walk func(path string, v any)
	walk = func(path string, v any) {
		switch x := v.(type) {
		case map[string]any:
			for k, c := range x {
				if k == "$ref" {
					n++
					ref, _ := c.(string)
					if _, ok := resolveRef(doc, ref); !ok {
						t.Errorf("%s: $ref %q does not resolve", path, ref)
					}
					continue
				}
				walk(path+"/"+k, c)
			}
		case []any:
			for i, c := range x {
				walk(fmt.Sprintf("%s/%d", path, i), c)
			}
		}
	}
	walk("", doc)
	if n == 0 {
		t.Error("no $ref found at all; the walker is broken")
	}
}

var pathParamRe = regexp.MustCompile(`\{(\w+)\}`)

func TestOpenAPIOperationsAreWellFormed(t *testing.T) {
	doc := loadSpec(t)
	paths := doc["paths"].(map[string]any)
	operationIDs := map[string]string{}
	for key, op := range specOps(t, doc) {
		t.Run(key, func(t *testing.T) {
			if s, _ := op["summary"].(string); s == "" {
				t.Error("missing summary")
			}
			// operationId 给按文档生成客户端的工具用，必须全局唯一。
			id, _ := op["operationId"].(string)
			if id == "" {
				t.Error("missing operationId")
			} else if other, dup := operationIDs[id]; dup {
				t.Errorf("operationId %q is also used by %s", id, other)
			} else {
				operationIDs[id] = key
			}
			if tags, _ := op["tags"].([]any); len(tags) == 0 {
				t.Error("missing tags")
			}
			resp, _ := op["responses"].(map[string]any)
			if len(resp) == 0 {
				t.Fatal("missing responses")
			}
			hasSuccess := false
			for code := range resp {
				if strings.HasPrefix(code, "2") {
					hasSuccess = true
				}
			}
			if !hasSuccess {
				t.Error("no 2xx response documented")
			}

			// 路径里的每个 {参数} 都要有定义（操作级或路径级，可以是 $ref）。
			_, path, _ := strings.Cut(key, " ")
			declared := map[string]bool{}
			collect := func(list any) {
				ps, _ := list.([]any)
				for _, p := range ps {
					pm := p.(map[string]any)
					if ref, ok := pm["$ref"].(string); ok {
						r, found := resolveRef(doc, ref)
						if !found {
							return
						}
						pm = r.(map[string]any)
					}
					if pm["in"] == "path" {
						declared[pm["name"].(string)] = true
					}
				}
			}
			collect(op["parameters"])
			collect(paths[path].(map[string]any)["parameters"])
			for _, m := range pathParamRe.FindAllStringSubmatch(path, -1) {
				if !declared[m[1]] {
					t.Errorf("path parameter {%s} is not declared", m[1])
				}
			}

			// 鉴权标注要自洽：只认会话 ⇔ security 里只有 sessionCookie ⇔ x-session-only。
			sessionOnly, _ := op["x-session-only"].(bool)
			sec, hasSec := op["security"].([]any)
			onlyCookie := hasSec && len(sec) == 1 && len(sec[0].(map[string]any)) == 1 && sec[0].(map[string]any)["sessionCookie"] != nil
			if sessionOnly != onlyCookie {
				t.Errorf("x-session-only=%v but security=%v", sessionOnly, sec)
			}
			if sessionOnly && resp["403"] == nil {
				t.Error("session-only operation does not document the 403 session_required response")
			}
		})
	}
}

// errorCodeRe 抓 httpapi 源码里 writeErrorBody 与 httpError 字面量里的错误码。
var errorCodeRe = regexp.MustCompile(`http\.Status\w+,\s*"([a-z0-9_]+)"|"(warp_[a-z_]+)"|cmp\.Or\(code,\s*"([a-z_]+)"\)`)

func TestOpenAPIErrorCodesMatchSource(t *testing.T) {
	doc := loadSpec(t)
	schemas := doc["components"].(map[string]any)["schemas"].(map[string]any)
	var documented []string
	for _, c := range schemas["ErrorCode"].(map[string]any)["enum"].([]any) {
		documented = append(documented, c.(string))
	}

	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	inSource := map[string]bool{}
	var all []byte
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		b, err := os.ReadFile(e.Name())
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, b...)
		for _, m := range errorCodeRe.FindAllSubmatch(b, -1) {
			for _, g := range m[1:] {
				if len(g) > 0 {
					inSource[string(g)] = true
				}
			}
		}
	}
	if len(inSource) < 30 {
		t.Fatalf("found only %d error codes in the source; the extraction is broken", len(inSource))
	}
	for c := range inSource {
		if !slices.Contains(documented, c) {
			t.Errorf("error code %q is returned by the API but not listed in ErrorCode", c)
		}
	}
	// 反过来：文档里列的码在源码里要还有（versionOpError 里的 core_upgrade_failed 不是 HTTP 状态码，单独认）。
	for _, c := range documented {
		if !bytes.Contains(all, []byte(`"`+c+`"`)) {
			t.Errorf("documented error code %q does not appear in the source any more", c)
		}
	}
}

// 文档里每个操作标的鉴权要与真实行为一致：未登录一律 401；令牌访问 x-session-only 的操作 403 session_required，
// 访问其他操作则不会被 401/session_required 挡住。请求体是空对象：鉴权先于解析，不需要合法的内容。
func TestOpenAPIAuthMatchesHandlers(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)
	_, token := hn.createToken(t, cookie, "openapi")

	for key, op := range specOps(t, loadSpec(t)) {
		method, path, _ := strings.Cut(key, " ")
		// 订阅端点不走鉴权；登录是获得会话的入口，登录选项是登录页在登录之前要读的：它们的 security 都是 []。
		if sec, ok := op["security"].([]any); !strings.HasPrefix(path, "/api/v1/") || (ok && len(sec) == 0) {
			continue
		}
		target := apiPath[:len(apiPath)-len("/api/v1")] + pathParamRe.ReplaceAllString(path, "1")
		body := ""
		if method != http.MethodGet {
			body = "{}"
		}
		t.Run(key, func(t *testing.T) {
			if rec := hn.do(method, target, body); rec.Code != http.StatusUnauthorized {
				t.Errorf("without credentials: status = %d, want 401", rec.Code)
			}
			rec := hn.do(method, target, body, withBearer(token))
			sessionOnly, _ := op["x-session-only"].(bool)
			if sessionOnly {
				if rec.Code != http.StatusForbidden || errorCode(t, rec) != "session_required" {
					t.Errorf("with a token: status = %d body %s, want 403 session_required", rec.Code, rec.Body)
				}
				return
			}
			if rec.Code == http.StatusUnauthorized || (rec.Code == http.StatusForbidden && errorCode(t, rec) == "session_required") {
				t.Errorf("documented as token-accessible but a token got %d %s", rec.Code, rec.Body)
			}
		})
	}
}

func TestServeOpenAPI(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)
	_, token := hn.createToken(t, cookie, "openapi")

	if rec := hn.do("GET", apiPath+"/openapi.yaml", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("without credentials: status = %d, want 401", rec.Code)
	}
	for name, opt := range map[string]reqOpt{"session": withCookie(cookie), "token": withBearer(token)} {
		rec := hn.do("GET", apiPath+"/openapi.yaml", "", opt)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status = %d", name, rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); ct != "application/yaml" {
			t.Errorf("%s: Content-Type = %q, want application/yaml", name, ct)
		}
		if !bytes.Equal(rec.Body.Bytes(), openAPISpec) {
			t.Errorf("%s: body differs from the embedded document", name)
		}
	}
	// 文档里没有部署信息：不含测试用的面板路径。
	if bytes.Contains(openAPISpec, []byte("testpanel")) {
		t.Error("openapi.yaml mentions a concrete panel path")
	}
}
