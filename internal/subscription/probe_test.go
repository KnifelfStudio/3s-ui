package subscription

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/KnifelfStudio/cantabox/internal/inbound"
)

// 端口跳跃的节点按监听端口测：本机发出的包不经 nft 的 prerouting，连跳跃端口段一定失败。
func TestProbeConfig(t *testing.T) {
	n := testNode(inbound.Inbound{Protocol: inbound.Hysteria2, TLS: testCert, Options: inbound.Options{PortRange: "20000-30000"}}, "n.example.com")
	body, err := ProbeConfig(n)
	if err != nil {
		t.Fatal(err)
	}
	cfg := parseConfig(t, body)
	o := cfg["outbounds"].([]any)[0].(map[string]any)
	if o["tag"] != "node" || o["server_port"] != float64(n.Inbound.Port) || o["server_ports"] != nil {
		t.Errorf("outbound = %v", o)
	}
	if o["tls"].(map[string]any)["insecure"] != nil {
		t.Errorf("tls = %v", o["tls"])
	}
	if got := cfg["route"].(map[string]any)["default_domain_resolver"]; got != "local" {
		t.Errorf("default_domain_resolver = %v", got)
	}
	if n.Inbound.Options.PortRange == "" {
		t.Error("ProbeConfig changed the caller's node")
	}
}

func TestProbeConfigPassesRealSingBoxCheck(t *testing.T) {
	bin, err := filepath.Abs("../../.tools/sing-box/sing-box")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(bin); err != nil {
		t.Skipf("real sing-box not found at %s; skipping the test that runs it", bin)
	}
	for _, n := range realNodes(t) {
		if n.Inbound.Protocol == inbound.Naive { // 面板的核心不带 Naive 出站
			continue
		}
		body, err := ProbeConfig(n)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(t.TempDir(), "probe.json")
		if err := os.WriteFile(path, body, 0o600); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command(bin, "check", "-c", path, "--disable-color").CombinedOutput(); err != nil || len(out) != 0 {
			t.Errorf("%s: sing-box check: %v\n%s", n.Inbound.Name, err, out)
		}
	}
}
