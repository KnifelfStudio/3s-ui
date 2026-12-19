package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/cert"
	"github.com/KnifelfStudio/cantabox/internal/diag"
	"github.com/KnifelfStudio/cantabox/internal/inbound"
	"github.com/KnifelfStudio/cantabox/internal/logbuf"
	"github.com/KnifelfStudio/cantabox/internal/route"
	"github.com/KnifelfStudio/cantabox/internal/sysinfo"
)

type fakePanel struct {
	report   diag.Report
	status   ServerStatus
	inbounds []inbound.Inbound
	routing  Routing
	logs     []logbuf.Entry
	private  Private

	logSource string
	logN      int
	logMin    logbuf.Level
}

func (f *fakePanel) Diagnose(context.Context, string) (diag.Report, error) { return f.report, nil }
func (f *fakePanel) Status(context.Context) (ServerStatus, error)          { return f.status, nil }
func (f *fakePanel) Inbounds(context.Context) ([]inbound.Inbound, error)   { return f.inbounds, nil }
func (f *fakePanel) Routing(context.Context) (Routing, error)              { return f.routing, nil }
func (f *fakePanel) Private(context.Context) (Private, error)              { return f.private, nil }
func (f *fakePanel) Logs(source string, n int, min logbuf.Level) []logbuf.Entry {
	f.logSource, f.logN, f.logMin = source, n, min
	return f.logs
}

// secretPanel 里凡是带 SECRET 的值都不该出现在任何工具结果里。
func secretPanel() *fakePanel {
	at := time.Date(2026, 12, 11, 8, 30, 5, 0, time.UTC)
	return &fakePanel{
		report: diag.Report{RanAt: at, Subjects: []diag.Subject{
			{Kind: "panel", Findings: []diag.Finding{{Check: "https", Status: diag.StatusSkip, Code: "panel_no_domain", Link: &diag.Link{Target: "settings-general"}}}},
			{Kind: "inbound", ID: 3, Name: "vless-ws", Findings: []diag.Finding{
				{Check: "connect", Status: diag.StatusFail, Code: "connect_failed", Params: map[string]string{"error": "dial 198.51.100.9: refused"}, Link: &diag.Link{Target: "edit-inbound", ID: 3, Tab: "basic"}},
			}},
		}},
		status: ServerStatus{
			Core:   CoreStatus{State: "running", Version: "1.14.7", LastError: "user 2dd61d93-75d8-4da4-ac0e-6aece7eac365"},
			System: &sysinfo.Snapshot{CPUPercent: 5, Memory: sysinfo.Usage{Used: 1, Total: 2}},
			Certs:  []cert.Cert{{ID: 1, Domain: "node.example.com", CertFile: "/SECRET-cert", KeyFile: "/SECRET-key", NotAfter: at}},
		},
		inbounds: []inbound.Inbound{{
			ID: 3, Name: "vless-ws", Protocol: inbound.VLESS, Port: 8443, Enabled: true,
			TLS:       inbound.TLS{Mode: inbound.TLSReality, KeyPath: "/SECRET-keypath", CertificatePath: "/SECRET-certpath", Reality: &inbound.Reality{PrivateKey: "SECRET-reality", ShortID: "SECRET-sid"}},
			Transport: inbound.Transport{Type: inbound.TransportWS, Path: "/SECRET-path"},
			Options:   inbound.Options{PSK: "SECRET-psk", ObfsPassword: "SECRET-obfs"},
		}},
		routing: Routing{
			Outbounds:  []route.Outbound{{Tag: "up", Type: "socks", SealedKey: "SECRET-sealed", Options: route.Options{Server: "SECRET-server", Username: "SECRET-user", Password: "SECRET-pass", PrivateKey: "SECRET-wg"}}},
			Rules:      []route.Rule{{Name: "r1", Enabled: true, Match: route.Match{DomainSuffix: []string{"google.com"}}, Action: route.ActionRoute, Outbound: "up"}},
			Final:      "direct",
			DNSServers: []route.DNSServer{{Tag: "doh", Type: "https", Options: route.DNSOptions{Server: "1.1.1.1", Path: "/SECRET-nextdns"}}},
			DNS:        route.DNSSettings{Final: "doh"},
		},
		logs:    []logbuf.Entry{{Time: at, Level: logbuf.LevelInfo, Text: "inbound/vless[in-3]: [alice] inbound connection to www.google.com:443"}},
		private: Private{Users: map[int64]string{3: "alice"}},
	}
}

func runTool(t *testing.T, p Panel, name, args string) string {
	t.Helper()
	out, err := newToolset(p, "example.com").run(context.Background(), name, args)
	if err != nil {
		t.Fatalf("%s %s: %v", name, args, err)
	}
	return out
}

func TestToolsLeakNoSecrets(t *testing.T) {
	p := secretPanel()
	var all strings.Builder
	for _, c := range [][2]string{{"diagnose", ""}, {"status", "{}"}, {"inbounds", "{}"}, {"routing", "{}"}, {"logs", `{"source":"core"}`}} {
		all.WriteString(runTool(t, p, c[0], c[1]))
	}
	out := all.String()
	for _, leaked := range []string{"SECRET", "alice", "www.google.com", "198.51.100.9", "2dd61d93"} {
		if strings.Contains(out, leaked) {
			t.Errorf("tool output contains %q:\n%s", leaked, out)
		}
	}
	// 管理员配的路由条件照原样给。
	for _, want := range []string{`"port":8443`, `"transport":"ws"`, `"google.com"`, "[user#3]", `"tag":"up"`, `"version":"1.14.7"`} {
		if !strings.Contains(out, want) {
			t.Errorf("tool output lacks %q:\n%s", want, out)
		}
	}
}

func TestDiagnoseSubjectAndLinks(t *testing.T) {
	type report struct {
		Subjects []struct {
			Kind     string `json:"kind"`
			ID       int64  `json:"id"`
			Findings []struct {
				Link string `json:"link"`
			} `json:"findings"`
		} `json:"subjects"`
	}
	for args, want := range map[string]string{`{"subject":"3"}`: "panel:edit-inbound/3/basic", `{"subject":3}`: "panel:edit-inbound/3/basic", `{"subject":"panel"}`: "panel:settings-general"} {
		var got report
		if err := json.Unmarshal([]byte(runTool(t, secretPanel(), "diagnose", args)), &got); err != nil {
			t.Fatal(err)
		}
		if len(got.Subjects) != 1 || got.Subjects[0].Findings[0].Link != want {
			t.Errorf("diagnose %s = %+v; want one subject linking %s", args, got.Subjects, want)
		}
	}
}

func TestLogsTool(t *testing.T) {
	p := secretPanel()
	p.logs[0].Text = strings.Repeat("长", 600)
	out := runTool(t, p, "logs", `{"source":"panel","level":"warn","lines":1000}`)
	if p.logSource != "panel" || p.logN != 200 || p.logMin != logbuf.LevelWarn {
		t.Errorf("asked for %q %d %v; want panel 200 warn", p.logSource, p.logN, p.logMin)
	}
	if want := "08:30:05 info " + strings.Repeat("长", 500); out != want {
		t.Errorf("line not truncated to 500 characters: %d runes", len([]rune(out)))
	}
	runTool(t, p, "logs", `{"source":"core"}`)
	if p.logN != 100 || p.logMin != logbuf.LevelTrace {
		t.Errorf("defaults = %d %v; want 100 lines of every level", p.logN, p.logMin)
	}
}

func TestToolErrors(t *testing.T) {
	for _, c := range [][2]string{{"shell", "{}"}, {"logs", "not json"}, {"logs", `{"source":"x"}`}, {"logs", `{"source":"core","level":"loud"}`}, {"diagnose", `{"subject":"99"}`}} {
		if out, err := newToolset(secretPanel(), "").run(context.Background(), c[0], c[1]); err == nil {
			t.Errorf("%s %s = %q; want an error", c[0], c[1], out)
		}
	}
}
