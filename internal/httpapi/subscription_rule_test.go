package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"github.com/KnifelfStudio/cantabox/internal/rules"
	"github.com/KnifelfStudio/cantabox/internal/store"
)

// testSubRuleTx 在真实数据库的事务里给 rules.Service 一个 RowStore。
type testSubRuleTx struct{ db *store.DB }

func (t testSubRuleTx) InTx(ctx context.Context, fn func(rules.RowStore) error) error {
	return t.db.WithTx(ctx, func(q store.Querier) error { return fn(store.NewSubRules(q)) })
}

type subRulesBody struct {
	Rules   []rules.Row         `json:"rules"`
	Catalog []rules.CatalogItem `json:"catalog"`
}

func (b subRulesBody) id(t *testing.T, typ, value string) int64 {
	t.Helper()
	for _, r := range b.Rules {
		if r.Type == typ && r.Value == value {
			return r.ID
		}
	}
	t.Fatalf("no %s %q row in %+v", typ, value, b.Rules)
	return 0
}

func TestSubscriptionRuleRoutesRequireAuth(t *testing.T) {
	hn := newHarness(t)
	for _, ep := range []struct{ method, path, body string }{
		{"GET", "/subscription-rules", ""},
		{"POST", "/subscription-rules", `{"set":"gfw"}`},
		{"PUT", "/subscription-rules/order", `{"ids":[]}`},
		{"PUT", "/subscription-rules/1", `{}`},
		{"DELETE", "/subscription-rules/1", "{}"},
		{"POST", "/subscription-rules/reset", "{}"},
	} {
		if rec := hn.do(ep.method, apiPath+ep.path, ep.body); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s = %d, want 401", ep.method, ep.path, rec.Code)
		}
	}
}

// 读端点令牌可用，写端点只认会话。
func TestSubscriptionRulesNeedSession(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)
	_, token := hn.createToken(t, cookie, "ops")
	if rec := hn.do("GET", apiPath+"/subscription-rules", "", withBearer(token)); rec.Code != 200 {
		t.Errorf("token GET = %d %s", rec.Code, rec.Body)
	}
	for _, ep := range []struct{ method, path, body string }{
		{"POST", "/subscription-rules", `{"set":"gfw"}`},
		{"PUT", "/subscription-rules/order", `{"ids":[1]}`},
		{"PUT", "/subscription-rules/1", `{"enabled":false}`},
		{"DELETE", "/subscription-rules/1", "{}"},
		{"POST", "/subscription-rules/reset", "{}"},
	} {
		rec := hn.do(ep.method, apiPath+ep.path, ep.body, withBearer(token))
		if rec.Code != http.StatusForbidden || errorCode(t, rec) != "session_required" {
			t.Errorf("token %s %s = %d %s, want 403 session_required", ep.method, ep.path, rec.Code, rec.Body)
		}
	}
}

func TestSubscriptionRules(t *testing.T) {
	hn := newHarness(t)
	session := withCookie(hn.mustLogin(t))
	get := func() subRulesBody {
		t.Helper()
		rec := hn.do("GET", apiPath+"/subscription-rules", "", session)
		if rec.Code != 200 {
			t.Fatalf("list = %d %s", rec.Code, rec.Body)
		}
		return decodeBody[subRulesBody](t, rec)
	}

	list := get()
	if n := len(list.Rules); n != 16 || list.Rules[n-1].Type != "MATCH" || len(list.Catalog) != 13 {
		t.Fatalf("default list: %d rules (last %+v), %d catalog items", n, list.Rules[len(list.Rules)-1], len(list.Catalog))
	}

	t.Run("add", func(t *testing.T) {
		rec := hn.do("POST", apiPath+"/subscription-rules", `{"set":"gfw"}`, session)
		if rec.Code != http.StatusCreated {
			t.Fatalf("add = %d %s", rec.Code, rec.Body)
		}
		if row := decodeBody[rules.Row](t, rec); row.Value != "gfw" || row.Target != rules.Proxy || !row.Enabled {
			t.Errorf("added = %+v", row)
		}
		after := get()
		if n := len(after.Rules); after.Rules[n-1].Type != "MATCH" || after.Rules[n-2].Value != "gfw" {
			t.Errorf("gfw must sit right before MATCH: %+v", after.Rules[n-2:])
		}
		for _, body := range []string{`{"set":"gfw"}`, `{"set":"nope"}`, `{"set":"private"}`, `{}`} {
			if rec := hn.do("POST", apiPath+"/subscription-rules", body, session); rec.Code != 400 {
				t.Errorf("add %s = %d %s, want 400", body, rec.Code, rec.Body)
			}
		}
	})

	t.Run("update", func(t *testing.T) {
		google, match := list.id(t, "RULE-SET", "google"), list.id(t, "MATCH", "")
		rec := hn.do("PUT", apiPath+fmt.Sprintf("/subscription-rules/%d", google), `{"target":"direct","enabled":false}`, session)
		if row := decodeBody[rules.Row](t, rec); rec.Code != 200 || row.Target != rules.Direct || row.Enabled {
			t.Errorf("update = %d %s", rec.Code, rec.Body)
		}
		if rec := hn.do("PUT", apiPath+fmt.Sprintf("/subscription-rules/%d", match), `{"enabled":false}`, session); rec.Code != 409 || errorCode(t, rec) != "subscription_rule_protected" {
			t.Errorf("disable MATCH = %d %s, want 409 subscription_rule_protected", rec.Code, rec.Body)
		}
		if rec := hn.do("PUT", apiPath+fmt.Sprintf("/subscription-rules/%d", match), `{"target":"reject"}`, session); rec.Code != 200 {
			t.Errorf("retarget MATCH = %d %s", rec.Code, rec.Body)
		}
		if rec := hn.do("PUT", apiPath+fmt.Sprintf("/subscription-rules/%d", google), `{"target":"bogus"}`, session); rec.Code != 400 {
			t.Errorf("bad target = %d %s, want 400", rec.Code, rec.Body)
		}
		if rec := hn.do("PUT", apiPath+fmt.Sprintf("/subscription-rules/%d", google), `{"nope":1}`, session); rec.Code != 400 {
			t.Errorf("unknown field = %d %s, want 400", rec.Code, rec.Body)
		}
		if rec := hn.do("PUT", apiPath+"/subscription-rules/9999", `{"enabled":true}`, session); rec.Code != 404 || errorCode(t, rec) != "subscription_rule_not_found" {
			t.Errorf("missing = %d %s, want 404 subscription_rule_not_found", rec.Code, rec.Body)
		}
	})

	t.Run("reorder", func(t *testing.T) {
		cur := get()
		ids := make([]int64, len(cur.Rules))
		for i, r := range cur.Rules {
			ids[len(ids)-1-i] = r.ID // 整个倒过来：MATCH 会被放回最后
		}
		rec := hn.do("PUT", apiPath+"/subscription-rules/order", fmt.Sprintf(`{"ids":%s}`, jsonIDs(ids)), session)
		if rec.Code != 200 {
			t.Fatalf("reorder = %d %s", rec.Code, rec.Body)
		}
		if got := decodeBody[subRulesBody](t, rec); got.Rules[len(got.Rules)-1].Type != "MATCH" || got.Rules[0].ID != ids[1] || len(got.Catalog) != 13 {
			t.Errorf("reordered = %+v", got.Rules)
		}
		stale := fmt.Sprintf(`{"ids":%s}`, jsonIDs(ids[1:]))
		if rec := hn.do("PUT", apiPath+"/subscription-rules/order", stale, session); rec.Code != 409 || errorCode(t, rec) != "conflict" {
			t.Errorf("stale reorder = %d %s, want 409 conflict", rec.Code, rec.Body)
		}
	})

	t.Run("delete", func(t *testing.T) {
		cur := get()
		if rec := hn.do("DELETE", apiPath+fmt.Sprintf("/subscription-rules/%d", cur.id(t, "RULE-SET", "reject")), "{}", session); rec.Code != 204 {
			t.Errorf("delete = %d %s", rec.Code, rec.Body)
		}
		if rec := hn.do("DELETE", apiPath+fmt.Sprintf("/subscription-rules/%d", cur.id(t, "MATCH", "")), "{}", session); rec.Code != 409 || errorCode(t, rec) != "subscription_rule_protected" {
			t.Errorf("delete MATCH = %d %s, want 409 subscription_rule_protected", rec.Code, rec.Body)
		}
		if rec := hn.do("DELETE", apiPath+"/subscription-rules/9999", "{}", session); rec.Code != 404 {
			t.Errorf("delete missing = %d, want 404", rec.Code)
		}
	})

	t.Run("reset", func(t *testing.T) {
		rec := hn.do("POST", apiPath+"/subscription-rules/reset", "{}", session)
		if rec.Code != 200 {
			t.Fatalf("reset = %d %s", rec.Code, rec.Body)
		}
		got := decodeBody[subRulesBody](t, rec)
		want := rules.Table()
		if len(got.Rules) != len(want) || len(got.Catalog) != 13 {
			t.Fatalf("reset: %d rules, %d catalog items", len(got.Rules), len(got.Catalog))
		}
		for i, r := range got.Rules {
			if r.Entry() != want[i] || !r.Enabled {
				t.Errorf("row %d = %+v, want %+v", i, r, want[i])
			}
		}
	})
}

func jsonIDs(ids []int64) string {
	s := "["
	for i, id := range ids {
		if i > 0 {
			s += ","
		}
		s += fmt.Sprint(id)
	}
	return s + "]"
}
