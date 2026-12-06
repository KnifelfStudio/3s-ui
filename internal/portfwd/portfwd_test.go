package portfwd

import (
	"context"
	"errors"
	"testing"
)

func TestScript(t *testing.T) {
	tests := []struct {
		name  string
		rules []Rule
		want  string
	}{
		{"empty just removes the table", nil, "add table inet s3ui_portfwd\ndelete table inet s3ui_portfwd\n"},
		{
			"several segments and inbounds",
			[]Rule{{Ports: [][2]int{{20000, 30000}, {40000, 40100}}, To: 443}, {Ports: [][2]int{{50000, 50010}}, To: 8443}},
			"add table inet s3ui_portfwd\ndelete table inet s3ui_portfwd\n" +
				"table inet s3ui_portfwd {\n\tchain prerouting {\n\t\ttype nat hook prerouting priority dstnat; policy accept;\n" +
				"\t\tudp dport { 20000-30000, 40000-40100 } redirect to :443\n" +
				"\t\tudp dport { 50000-50010 } redirect to :8443\n\t}\n}\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := script(tt.rules); got != tt.want {
				t.Errorf("script =\n%s\nwant\n%s", got, tt.want)
			}
		})
	}
}

func TestSyncOnlyTouchesNftWhenNeeded(t *testing.T) {
	var calls int
	var fail error
	f := &Forwarder{dirty: true, run: func(context.Context, string) error { calls++; return fail }}
	rule := []Rule{{Ports: [][2]int{{20000, 30000}}, To: 443}}
	ctx := context.Background()

	fail = errors.New("no nft")
	if err := f.Sync(ctx, nil); err != nil || calls != 1 {
		t.Fatalf("first empty sync: err=%v calls=%d, want nil and one cleanup attempt", err, calls)
	}
	if err := f.Sync(ctx, nil); err != nil || calls != 1 {
		t.Fatalf("second empty sync: err=%v calls=%d, want no nft call", err, calls)
	}
	if err := f.Sync(ctx, rule); err == nil || calls != 2 {
		t.Fatalf("sync with rules while nft fails: err=%v calls=%d, want an error", err, calls)
	}
	fail = nil
	if err := f.Sync(ctx, rule); err != nil {
		t.Fatal(err)
	}
	if err := f.Sync(ctx, nil); err != nil || calls != 4 {
		t.Fatalf("clearing after rules: err=%v calls=%d, want a removal call", err, calls)
	}
}
