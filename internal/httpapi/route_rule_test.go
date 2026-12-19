package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/KnifelfStudio/cantabox/internal/core"
	"github.com/KnifelfStudio/cantabox/internal/route"
)

func TestRouteRuleRoutesRequireAuth(t *testing.T) {
	hn := newHarness(t)
	for _, ep := range []struct{ method, path, body string }{
		{"GET", "/route-rules/conditions", ""},
		{"GET", "/route-rules", ""},
		{"POST", "/route-rules", `{}`},
		{"PUT", "/route-rules/order", `{"ids":[]}`},
		{"GET", "/route-rules/1", ""},
		{"PUT", "/route-rules/1", `{}`},
		{"PATCH", "/route-rules/1", `{"enabled":true}`},
		{"DELETE", "/route-rules/1", "{}"},
		{"GET", "/route/settings", ""},
		{"PUT", "/route/settings", `{"final":"direct"}`},
	} {
		if rec := hn.do(ep.method, apiPath+ep.path, ep.body); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s = %d, want 401", ep.method, ep.path, rec.Code)
		}
	}
}

func TestRouteRuleRoutes(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)
	_, token := hn.createToken(t, cookie, "ops")
	session, bearer := withCookie(cookie), withBearer(token)

	if rec := hn.do("POST", apiPath+"/outbounds", `{"tag":"up","type":"socks","options":{"server":"proxy.example.com","port":1080}}`, session); rec.Code != http.StatusCreated {
		t.Fatalf("create outbound = %d %s", rec.Code, rec.Body)
	}
	rec := hn.do("POST", apiPath+"/route-rules", `{"name":"ai","action":"route","outbound":"up","match":{"domain_suffix":["OpenAI.com"],"port":["443"]}}`, session)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", rec.Code, rec.Body)
	}
	a := decodeBody[route.Rule](t, rec)
	if !a.Enabled || a.Match.DomainSuffix[0] != "openai.com" {
		t.Errorf("created = %+v", a)
	}
	rec = hn.do("POST", apiPath+"/route-rules", `{"action":"reject","match":{"ip_cidr":["10.0.0.0/8"]}}`, session)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create reject = %d %s", rec.Code, rec.Body)
	}
	b := decodeBody[route.Rule](t, rec)

	// 读取令牌也可以：条件定义、列表、单条、设置。
	for name, opt := range map[string]reqOpt{"session": session, "token": bearer} {
		if rec := hn.do("GET", apiPath+"/route-rules", "", opt); rec.Code != 200 || len(decodeBody[[]route.Rule](t, rec)) != 2 {
			t.Errorf("%s: list = %d %s", name, rec.Code, rec.Body)
		}
		if rec := hn.do("GET", apiPath+fmt.Sprintf("/route-rules/%d", a.ID), "", opt); rec.Code != 200 || decodeBody[route.Rule](t, rec).Name != "ai" {
			t.Errorf("%s: get = %d %s", name, rec.Code, rec.Body)
		}
		if rec := hn.do("GET", apiPath+"/route-rules/conditions", "", opt); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"id":"geosite"`) || !strings.Contains(rec.Body.String(), `"group":"destination"`) || !strings.Contains(rec.Body.String(), `"id":"users","label":"用户","kind":"users","group":"user"`) {
			t.Errorf("%s: conditions = %d %s", name, rec.Code, rec.Body)
		}
		if rec := hn.do("GET", apiPath+"/route/settings", "", opt); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"final":"direct","outbounds":["direct","up"]`) {
			t.Errorf("%s: settings = %d %s", name, rec.Code, rec.Body)
		}
	}

	// 所有写入只认登录会话：每一种都会改变流量的去向（含停用、删除一条防护规则）。
	for _, ep := range []struct{ method, path, body string }{
		{"POST", "/route-rules", `{"action":"reject","match":{"port":["25"]}}`},
		{"PUT", fmt.Sprintf("/route-rules/%d", a.ID), `{"action":"reject","match":{"port":["25"]}}`},
		{"PATCH", fmt.Sprintf("/route-rules/%d", b.ID), `{"enabled":false}`},
		{"DELETE", fmt.Sprintf("/route-rules/%d", b.ID), "{}"},
		{"PUT", "/route-rules/order", fmt.Sprintf(`{"ids":[%d,%d]}`, b.ID, a.ID)},
		{"PUT", "/route/settings", `{"final":"up"}`},
	} {
		if rec := hn.do(ep.method, apiPath+ep.path, ep.body, bearer); rec.Code != http.StatusForbidden || errorCode(t, rec) != "session_required" {
			t.Errorf("token %s %s = %d %s", ep.method, ep.path, rec.Code, rec.Body)
		}
	}

	// 重排：响应是新顺序；过时的列表 409，重复 400。
	rec = hn.do("PUT", apiPath+"/route-rules/order", fmt.Sprintf(`{"ids":[%d,%d]}`, b.ID, a.ID), session)
	if list := decodeBody[[]route.Rule](t, rec); rec.Code != 200 || len(list) != 2 || list[0].ID != b.ID {
		t.Errorf("reorder = %d %s", rec.Code, rec.Body)
	}
	// 启停。
	rec = hn.do("PATCH", apiPath+fmt.Sprintf("/route-rules/%d", b.ID), `{"enabled":false}`, session)
	if rec.Code != 200 || decodeBody[route.Rule](t, rec).Enabled {
		t.Errorf("disable = %d %s", rec.Code, rec.Body)
	}
	// 兜底出站。
	if rec := hn.do("PUT", apiPath+"/route/settings", `{"final":"up"}`, session); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"final":"up"`) {
		t.Errorf("set final = %d %s", rec.Code, rec.Body)
	}
	// 被规则与兜底引用的出站删不掉，信息里列出引用者。
	rec = hn.do("DELETE", apiPath+"/outbounds/1", "{}", session)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `route rule 2 (\"ai\")`) || !strings.Contains(rec.Body.String(), "the final outbound") {
		t.Errorf("delete referenced outbound = %d %s", rec.Code, rec.Body)
	}

	for _, tt := range []struct {
		name, method, path, body string
		applyErr                 error
		status                   int
		code                     string
	}{
		{"no condition", "POST", "/route-rules", `{"action":"reject","match":{}}`, nil, 400, "invalid_input"},
		{"bad value", "POST", "/route-rules", `{"action":"reject","match":{"port":["99999"]}}`, nil, 400, "invalid_input"},
		{"unknown outbound", "POST", "/route-rules", `{"action":"route","outbound":"nope","match":{"port":["1"]}}`, nil, 400, "invalid_input"},
		{"unknown inbound", "POST", "/route-rules", `{"action":"reject","match":{"inbound":[42]}}`, nil, 400, "invalid_input"},
		{"unknown user", "POST", "/route-rules", `{"action":"reject","match":{"users":[42]}}`, nil, 400, "invalid_input"},
		{"final pointing nowhere", "PUT", "/route/settings", `{"final":"nope"}`, nil, 400, "invalid_input"},
		{"stale order", "PUT", "/route-rules/order", fmt.Sprintf(`{"ids":[%d]}`, a.ID), nil, 409, "conflict"},
		{"duplicate in order", "PUT", "/route-rules/order", fmt.Sprintf(`{"ids":[%d,%d]}`, a.ID, a.ID), nil, 400, "invalid_input"},
		{"missing", "GET", "/route-rules/99", "", nil, 404, "route_rule_not_found"},
		{"non-numeric id", "GET", "/route-rules/abc", "", nil, 404, "route_rule_not_found"},
		{"update missing", "PUT", "/route-rules/99", `{"action":"reject","match":{"port":["1"]}}`, nil, 404, "route_rule_not_found"},
		{"enable missing", "PATCH", "/route-rules/99", `{"enabled":true}`, nil, 404, "route_rule_not_found"},
		{"enable without a value", "PATCH", fmt.Sprintf("/route-rules/%d", a.ID), `{}`, nil, 400, "bad_request"},
		{"delete missing", "DELETE", "/route-rules/99", "{}", nil, 404, "route_rule_not_found"},
		{"rejected by sing-box", "POST", "/route-rules", `{"action":"reject","match":{"port":["1"]}}`, &core.CheckError{Output: "bad"}, 422, "config_rejected"},
		{"core failed to start", "DELETE", fmt.Sprintf("/route-rules/%d", a.ID), "{}", &core.ActivationError{Cause: context.DeadlineExceeded}, 500, "core_start_failed"},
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
	// sing-box 拒绝的写入整体回滚。
	if rec := hn.do("GET", apiPath+"/route-rules", "", session); len(decodeBody[[]route.Rule](t, rec)) != 2 {
		t.Errorf("rejected writes were kept: %s", rec.Body)
	}

	rec = hn.do("PUT", apiPath+fmt.Sprintf("/route-rules/%d", a.ID), `{"name":"ai","action":"route","outbound":"direct","match":{"geosite":["google"]}}`, session)
	if got := decodeBody[route.Rule](t, rec); rec.Code != 200 || got.Outbound != "direct" || got.Match.GeoSite[0] != "google" || got.Match.DomainSuffix != nil {
		t.Errorf("update = %d %s", rec.Code, rec.Body)
	}
	for _, id := range []int64{a.ID, b.ID} {
		if rec := hn.do("DELETE", apiPath+fmt.Sprintf("/route-rules/%d", id), "{}", session); rec.Code != http.StatusNoContent {
			t.Errorf("delete %d = %d %s", id, rec.Code, rec.Body)
		}
	}
	if rec := hn.do("GET", apiPath+"/route-rules", "", session); rec.Body.String() != "[]\n" && strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Errorf("empty list = %q", rec.Body)
	}
}
