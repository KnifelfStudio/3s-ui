package faillog

import (
	"bytes"
	"errors"
	"log/slog"
	"strings"
	"testing"
)

func TestReport(t *testing.T) {
	a, b := errors.New("disk full"), errors.New("permission denied")
	tests := []struct {
		name string
		errs []error // 每个周期的结果
		want []string
	}{
		{name: "一直成功不记日志", errs: []error{nil, nil, nil}, want: nil},
		{name: "同一种失败只记一次", errs: []error{a, a, a}, want: []string{"WARN fail err=\"disk full\""}},
		{name: "失败后恢复记一条信息", errs: []error{a, a, nil, nil}, want: []string{"WARN fail err=\"disk full\"", "INFO recovered"}},
		{name: "换了一种失败再记一次", errs: []error{a, b, b}, want: []string{"WARN fail err=\"disk full\"", "WARN fail err=\"permission denied\""}},
		{name: "恢复后同样的失败再出现要再记", errs: []error{a, nil, a}, want: []string{"WARN fail err=\"disk full\"", "INFO recovered", "WARN fail err=\"disk full\""}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			h := slog.NewTextHandler(&buf, &slog.HandlerOptions{ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
				if a.Key == slog.TimeKey {
					return slog.Attr{} // 去掉时间，输出才稳定
				}
				return a
			}})
			r := New(slog.New(h), "fail", "recovered")
			for _, err := range tc.errs {
				r.Report(err)
			}
			var got []string
			for _, l := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
				if l != "" {
					got = append(got, strings.Replace(strings.TrimPrefix(l, "level="), " msg=", " ", 1))
				}
			}
			if len(got) != len(tc.want) {
				t.Fatalf("log lines = %q, want %q", got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Errorf("line %d = %q, want %q", i, got[i], tc.want[i])
				}
			}
		})
	}
}
