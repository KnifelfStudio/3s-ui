package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/KnifelfStudio/cantabox/internal/traffic"
)

type fakeTraffic struct {
	report  traffic.Report
	history traffic.History
	err     error
	// gotRange 是最近一次 History 收到的范围。
	gotRange traffic.Range
}

func (f *fakeTraffic) History(_ context.Context, r traffic.Range) (traffic.History, error) {
	f.gotRange = r
	return f.history, f.err
}

func (f *fakeTraffic) Report(context.Context) (traffic.Report, error) { return f.report, f.err }

func TestTrafficRoute(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)
	_, token := hn.createToken(t, cookie, "monitor")

	if rec := hn.do("GET", apiPath+"/traffic", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("without credentials: %d, want 401", rec.Code)
	}

	hn.traf.report = traffic.Report{Available: true, Users: []traffic.Total{
		{UserID: 1, Counter: traffic.Counter{Up: 10, Down: 2000}},
		{UserID: 3, Counter: traffic.Counter{Down: 7}},
	}}
	// 只有字节数，令牌与会话都能读。
	for name, opt := range map[string]reqOpt{"session": withCookie(cookie), "token": withBearer(token)} {
		rec := hn.do("GET", apiPath+"/traffic", "", opt)
		if rec.Code != 200 {
			t.Fatalf("%s: %d %s", name, rec.Code, rec.Body)
		}
		var got trafficResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		want := trafficResponse{Available: true, Users: []userTrafficResponse{{1, 10, 2000}, {3, 0, 7}}}
		if got.Available != want.Available || got.Reason != "" || len(got.Users) != 2 || got.Users[0] != want.Users[0] || got.Users[1] != want.Users[1] {
			t.Errorf("%s: got %+v, want %+v", name, got, want)
		}
	}

	// 核心不支持统计：照常返回累计数据，并说明原因。
	hn.traf.report = traffic.Report{Reason: traffic.ReasonUnsupported}
	rec := hn.do("GET", apiPath+"/traffic", "", withCookie(cookie))
	if !strings.Contains(rec.Body.String(), `"available":false`) || !strings.Contains(rec.Body.String(), `"reason":"unsupported"`) {
		t.Errorf("unsupported: %s", rec.Body)
	}
	// 没有任何记录时 users 是 []，不是 null。
	if !strings.Contains(rec.Body.String(), `"users":[]`) {
		t.Errorf("empty users must be encoded as []: %s", rec.Body)
	}

	hn.traf.err = errors.New("db down")
	if rec := hn.do("GET", apiPath+"/traffic", "", withCookie(cookie)); rec.Code != http.StatusInternalServerError {
		t.Errorf("service error: %d, want 500", rec.Code)
	}
}

func TestTrafficHistoryRoute(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)
	_, token := hn.createToken(t, cookie, "monitor")
	path := apiPath + "/traffic/history"

	if rec := hn.do("GET", path, ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("without credentials: %d, want 401", rec.Code)
	}

	hn.traf.history = traffic.History{
		Unit:    traffic.UnitDay,
		Buckets: []string{"2026-01-01", "2026-01-02"},
		Total:   traffic.Series{Up: []int64{1, 0}, Down: []int64{5, 2}},
		Users:   []traffic.UserSeries{{UserID: 3, Series: traffic.Series{Up: []int64{1, 0}, Down: []int64{5, 2}}}},
	}
	for name, opt := range map[string]reqOpt{"session": withCookie(cookie), "token": withBearer(token)} {
		rec := hn.do("GET", path+"?range=7d", "", opt)
		if rec.Code != 200 {
			t.Fatalf("%s: %d %s", name, rec.Code, rec.Body)
		}
		want := `{"unit":"day","buckets":["2026-01-01","2026-01-02"],"total":{"up_bytes":[1,0],"down_bytes":[5,2]},"users":[{"user_id":3,"up_bytes":[1,0],"down_bytes":[5,2]}]}`
		if got := strings.TrimSpace(rec.Body.String()); got != want {
			t.Errorf("%s: got %s\nwant %s", name, got, want)
		}
	}
	if hn.traf.gotRange != (traffic.Range{Unit: traffic.UnitDay, Count: 7}) {
		t.Errorf("range = %+v, want 7 days", hn.traf.gotRange)
	}

	// 缺省 30 天；月范围；不认识的范围 400。
	hn.do("GET", path, "", withCookie(cookie))
	if hn.traf.gotRange != (traffic.Range{Unit: traffic.UnitDay, Count: 30}) {
		t.Errorf("default range = %+v, want 30 days", hn.traf.gotRange)
	}
	hn.do("GET", path+"?range=12m", "", withCookie(cookie))
	if hn.traf.gotRange != (traffic.Range{Unit: traffic.UnitMonth, Count: 12}) {
		t.Errorf("12m range = %+v", hn.traf.gotRange)
	}
	for _, bad := range []string{"1d", "all", "30", "7D"} {
		if rec := hn.do("GET", path+"?range="+bad, "", withCookie(cookie)); rec.Code != http.StatusBadRequest {
			t.Errorf("range=%s: %d, want 400", bad, rec.Code)
		}
	}

	hn.traf.err = errors.New("db down")
	if rec := hn.do("GET", path, "", withCookie(cookie)); rec.Code != http.StatusInternalServerError {
		t.Errorf("service error: %d, want 500", rec.Code)
	}
}
