package httpapi

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/KnifelfStudio/cantabox/internal/core"
	"github.com/KnifelfStudio/cantabox/internal/route"
)

func TestDNSRoutesRequireAuth(t *testing.T) {
	hn := newHarness(t)
	for _, ep := range []struct{ method, path, body string }{
		{"GET", "/dns/servers/types", ""},
		{"GET", "/dns/servers", ""},
		{"POST", "/dns/servers", `{}`},
		{"GET", "/dns/servers/1", ""},
		{"PUT", "/dns/servers/1", `{}`},
		{"DELETE", "/dns/servers/1", "{}"},
		{"GET", "/dns/rules/conditions", ""},
		{"GET", "/dns/rules", ""},
		{"POST", "/dns/rules", `{}`},
		{"PUT", "/dns/rules/order", `{"ids":[]}`},
		{"GET", "/dns/rules/1", ""},
		{"PUT", "/dns/rules/1", `{}`},
		{"PATCH", "/dns/rules/1", `{"enabled":true}`},
		{"DELETE", "/dns/rules/1", "{}"},
		{"GET", "/dns/settings", ""},
		{"PUT", "/dns/settings", `{}`},
		{"POST", "/dns/preset", `{}`},
	} {
		if rec := hn.do(ep.method, apiPath+ep.path, ep.body); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s = %d, want 401", ep.method, ep.path, rec.Code)
		}
	}
}

func TestDNSRoutes(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)
	_, token := hn.createToken(t, cookie, "ops")
	session, bearer := withCookie(cookie), withBearer(token)

	if rec := hn.do("POST", apiPath+"/outbounds", `{"tag":"up","type":"socks","options":{"server":"proxy.example.com","port":1080}}`, session); rec.Code != http.StatusCreated {
		t.Fatalf("create outbound = %d %s", rec.Code, rec.Body)
	}
	rec := hn.do("POST", apiPath+"/dns/servers", `{"tag":"cf","type":"https","options":{"server":"1.1.1.1","detour":"up"}}`, session)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create server = %d %s", rec.Code, rec.Body)
	}
	cf := decodeBody[route.DNSServer](t, rec)
	if cf.Options.Port != 443 || cf.Options.Path != "/dns-query" {
		t.Errorf("created = %+v", cf)
	}
	rec = hn.do("POST", apiPath+"/dns/rules", `{"name":"v6","action":"reject","match":{"query_type":["aaaa"]}}`, session)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create rule = %d %s", rec.Code, rec.Body)
	}
	a := decodeBody[route.DNSRule](t, rec)
	rec = hn.do("POST", apiPath+"/dns/rules", `{"action":"route","server":"cf","match":{"domain_suffix":["netflix.com"]}}`, session)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create rule = %d %s", rec.Code, rec.Body)
	}
	b := decodeBody[route.DNSRule](t, rec)

	// 读取令牌也可以。
	for name, opt := range map[string]reqOpt{"session": session, "token": bearer} {
		for path, want := range map[string]string{
			"/dns/servers/types":                  `"type":"https"`,
			"/dns/servers":                        `"tag":"cf"`,
			fmt.Sprintf("/dns/servers/%d", cf.ID): `"detour":"up"`,
			"/dns/rules/conditions":               `"id":"query_type"`,
			"/dns/rules":                          `"query_type":["AAAA"]`,
			fmt.Sprintf("/dns/rules/%d", b.ID):    `"server":"cf"`,
			"/dns/settings":                       `"servers":["local","cf"]`,
		} {
			if rec := hn.do("GET", apiPath+path, "", opt); rec.Code != 200 || !strings.Contains(rec.Body.String(), want) {
				t.Errorf("%s: GET %s = %d %s", name, path, rec.Code, rec.Body)
			}
		}
	}

	// 所有写入只认登录会话。
	for _, ep := range []struct{ method, path, body string }{
		{"POST", "/dns/servers", `{"tag":"g","type":"tls","options":{"server":"8.8.8.8"}}`},
		{"PUT", fmt.Sprintf("/dns/servers/%d", cf.ID), `{"tag":"cf","type":"tls","options":{"server":"1.1.1.1"}}`},
		{"DELETE", fmt.Sprintf("/dns/servers/%d", cf.ID), "{}"},
		{"POST", "/dns/rules", `{"action":"reject","match":{"domain":["a.com"]}}`},
		{"PUT", fmt.Sprintf("/dns/rules/%d", a.ID), `{"action":"reject","match":{"domain":["a.com"]}}`},
		{"PATCH", fmt.Sprintf("/dns/rules/%d", a.ID), `{"enabled":false}`},
		{"DELETE", fmt.Sprintf("/dns/rules/%d", a.ID), "{}"},
		{"PUT", "/dns/rules/order", fmt.Sprintf(`{"ids":[%d,%d]}`, b.ID, a.ID)},
		{"PUT", "/dns/settings", `{"final":"cf"}`},
		{"POST", "/dns/preset", `{}`},
	} {
		if rec := hn.do(ep.method, apiPath+ep.path, ep.body, bearer); rec.Code != http.StatusForbidden || errorCode(t, rec) != "session_required" {
			t.Errorf("token %s %s = %d %s", ep.method, ep.path, rec.Code, rec.Body)
		}
	}

	rec = hn.do("PUT", apiPath+"/dns/rules/order", fmt.Sprintf(`{"ids":[%d,%d]}`, b.ID, a.ID), session)
	if list := decodeBody[[]route.DNSRule](t, rec); rec.Code != 200 || len(list) != 2 || list[0].ID != b.ID {
		t.Errorf("reorder = %d %s", rec.Code, rec.Body)
	}
	if rec := hn.do("PATCH", apiPath+fmt.Sprintf("/dns/rules/%d", a.ID), `{"enabled":false}`, session); rec.Code != 200 || decodeBody[route.DNSRule](t, rec).Enabled {
		t.Errorf("disable = %d %s", rec.Code, rec.Body)
	}
	// 设置：GET 的视图原样改了发回来也收（只读的 servers、strategies 被忽略）。
	rec = hn.do("GET", apiPath+"/dns/settings", "", session)
	body := strings.Replace(rec.Body.String(), `"final":"local"`, `"final":"cf"`, 1)
	if rec := hn.do("PUT", apiPath+"/dns/settings", body, session); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"final":"cf"`) {
		t.Errorf("round-trip settings = %d %s", rec.Code, rec.Body)
	}
	// 被引用：出站被 DNS 服务器的 detour 引用；服务器被规则与兜底引用。
	if rec := hn.do("DELETE", apiPath+"/outbounds/1", "{}", session); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `DNS server \"cf\" (detour)`) {
		t.Errorf("delete outbound used as a detour = %d %s", rec.Code, rec.Body)
	}
	rec = hn.do("DELETE", apiPath+fmt.Sprintf("/dns/servers/%d", cf.ID), "{}", session)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "DNS rule 1") || !strings.Contains(rec.Body.String(), "the final DNS server") {
		t.Errorf("delete referenced server = %d %s", rec.Code, rec.Body)
	}

	for _, tt := range []struct {
		name, method, path, body string
		applyErr                 error
		status                   int
		code                     string
	}{
		{"bad server", "POST", "/dns/servers", `{"tag":"x","type":"udp","options":{"server":"not a host"}}`, nil, 400, "invalid_input"},
		{"unknown field", "POST", "/dns/servers", `{"tag":"x","type":"udp","options":{"server":"9.9.9.9","insecure":true}}`, nil, 400, "bad_request"},
		{"duplicate tag", "POST", "/dns/servers", `{"tag":"cf","type":"udp","options":{"server":"9.9.9.9"}}`, nil, 409, "conflict"},
		{"rule without condition", "POST", "/dns/rules", `{"action":"reject","match":{}}`, nil, 400, "invalid_input"},
		{"rule to a missing server", "POST", "/dns/rules", `{"action":"route","server":"nope","match":{"domain":["a.com"]}}`, nil, 400, "invalid_input"},
		{"fakeip without hijacking", "PUT", "/dns/settings", `{"fakeip":{"enabled":true}}`, nil, 400, "invalid_input"},
		{"stale order", "PUT", "/dns/rules/order", fmt.Sprintf(`{"ids":[%d]}`, a.ID), nil, 409, "conflict"},
		{"missing server", "GET", "/dns/servers/99", "", nil, 404, "dns_server_not_found"},
		{"missing rule", "GET", "/dns/rules/99", "", nil, 404, "dns_rule_not_found"},
		{"delete missing server", "DELETE", "/dns/servers/99", "{}", nil, 404, "dns_server_not_found"},
		{"rejected by sing-box", "POST", "/dns/servers", `{"tag":"g","type":"tls","options":{"server":"8.8.8.8"}}`, &core.CheckError{Output: "bad"}, 422, "config_rejected"},
		{"preset rejected", "POST", "/dns/preset", `{}`, &core.CheckError{Output: "bad"}, 422, "config_rejected"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			*hn.outApplyErr = tt.applyErr
			defer func() { *hn.outApplyErr = nil }()
			rec := hn.do(tt.method, apiPath+tt.path, tt.body, session)
			if rec.Code != tt.status || errorCode(t, rec) != tt.code {
				t.Errorf("= %d %s, want %d %s", rec.Code, rec.Body, tt.status, tt.code)
			}
		})
	}
	if rec := hn.do("GET", apiPath+"/dns/servers", "", session); len(decodeBody[[]route.DNSServer](t, rec)) != 1 {
		t.Errorf("rejected writes were kept: %s", rec.Body)
	}

	// 推荐默认值替换现有的服务器与规则；出站随之不再被引用。
	if rec := hn.do("POST", apiPath+"/dns/preset", `{}`, session); rec.Code != http.StatusNoContent {
		t.Fatalf("preset = %d %s", rec.Code, rec.Body)
	}
	if rec := hn.do("GET", apiPath+"/dns/settings", "", session); !strings.Contains(rec.Body.String(), `"final":"cloudflare"`) || !strings.Contains(rec.Body.String(), `"servers":["local","cloudflare","google"]`) {
		t.Errorf("after preset = %s", rec.Body)
	}
	if rec := hn.do("DELETE", apiPath+"/outbounds/1", "{}", session); rec.Code != http.StatusNoContent {
		t.Errorf("delete outbound after preset = %d %s", rec.Code, rec.Body)
	}
}
