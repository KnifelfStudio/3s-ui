package core

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/store"
	"github.com/KnifelfStudio/cantabox/internal/traffic"
)

// freePort 返回一个当前空闲的本机端口。
func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

// realConfig 生成带一个 mixed 入站（监听 127.0.0.1:port）的真实 sing-box 配置。
func realConfig(t *testing.T, port int) []byte {
	t.Helper()
	b, err := Builder{}.Build(context.Background(), newBuilderDB(t), Features{})
	if err != nil {
		t.Fatal(err)
	}
	return []byte(strings.Replace(string(b), `"inbounds": []`,
		fmt.Sprintf(`"inbounds": [{"type": "mixed", "tag": "in", "listen": "127.0.0.1", "listen_port": %d}]`, port), 1))
}

func listening(port int) bool {
	c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), time.Second)
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}

// 用真实 sing-box 走完整条路径：启动、状态、崩溃自愈、校验失败、启动期失败（check 查不出的端口冲突）的回滚。
func TestManagerWithRealSingBox(t *testing.T) {
	bin := realSingBox(t)
	ctx := context.Background()
	clock := newFakeClock()
	f := newFixtureWith(t, HealthCheck{Window: 3 * time.Second, Settle: 200 * time.Millisecond}, nil,
		SupervisorConfig{Now: clock.Now, Sleep: clock.Sleep, StopGrace: 3 * time.Second})
	if _, err := f.db.ExecContext(ctx, "UPDATE settings SET value = ? WHERE key = ?", bin, SettingBinaryPath); err != nil {
		t.Fatal(err)
	}
	var cfg []byte

	// 1. 用真实的 Builder 输出启动。
	f.mgr.opts.Builder = Builder{}
	if err := f.mgr.Start(ctx); err != nil {
		t.Fatalf("Start with the real Builder + real sing-box: %v", err)
	}
	st := f.mgr.Status(ctx)
	wantVersion, err := exec.Command(bin, "version").Output()
	if err != nil {
		t.Fatal(err)
	}
	if st.State != StateRunning || st.PID == 0 || st.Version == "" || st.Version != parseVersion(string(wantVersion)) {
		t.Fatalf("status = %+v, want running with the real version %q", st, parseVersion(string(wantVersion)))
	}

	// 2. kill -9：Supervisor 自动拉起。
	if err := syscall.Kill(st.PID, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "sing-box to be restarted after kill -9", func() bool {
		s := f.mgr.Status(ctx)
		return s.State == StateRunning && s.PID != st.PID
	})
	if s := f.mgr.Status(ctx); s.Restarts != 1 || !strings.Contains(s.LastError, "signal: killed") {
		t.Errorf("after crash status = %+v", s)
	}

	// 3. 带入站的有效配置：Apply 成功，端口真的在监听。
	f.mgr.opts.Builder = builderFunc(func(context.Context, store.Querier, Features) ([]byte, error) { return cfg, nil })
	good := freePort(t)
	cfg = realConfig(t, good)
	if err := f.mgr.Apply(ctx, f.db); err != nil {
		t.Fatalf("Apply with a valid inbound: %v", err)
	}
	if !listening(good) {
		t.Fatalf("port %d is not listening after Apply", good)
	}
	live := string(f.file(liveName))
	pid := f.mgr.Status(ctx).PID

	// 4. 校验失败：配置与进程原封不动。
	cfg = []byte(`{"outbounds":[{"type":"nope","tag":"x"}]}`)
	err = f.mgr.Apply(ctx, f.db)
	var ce *CheckError
	if !errors.As(err, &ce) || !strings.Contains(ce.Output, "unknown outbound type: nope") {
		t.Fatalf("Apply = %v, want *CheckError with sing-box's message", err)
	}
	if string(f.file(liveName)) != live || f.mgr.Status(ctx).PID != pid {
		t.Error("a rejected candidate touched the live config or the running core")
	}

	// 5. check 通过、启动失败（端口已被占用）：健康检查发现，回滚到第 3 步的配置。
	blocker, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Close()
	cfg = realConfig(t, blocker.Addr().(*net.TCPAddr).Port)
	err = f.mgr.Apply(ctx, f.db)
	var ae *ActivationError
	if !errors.As(err, &ae) || !ae.Restored || !strings.Contains(err.Error(), "address already in use") {
		t.Fatalf("Apply = %v, want a restored *ActivationError mentioning the port conflict", err)
	}
	if string(f.file(liveName)) != live {
		t.Error("live config was not restored")
	}
	if s := f.mgr.Status(ctx); s.State != StateRunning || !listening(good) {
		t.Errorf("status %+v, port %d listening %v: want the previous config serving again", s, good, listening(good))
	}

	// 6. 停止后进程消失、端口释放。
	if err := f.mgr.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	if listening(good) {
		t.Errorf("port %d still listening after Stop", good)
	}
}

// 真实核心的 V2Ray API：配置能通过 check，用户经代理产生的流量能按用户名读回来。
// 自己写一份带认证的 mixed 入站配置：Builder 产出的七种协议都得客户端才能连，这里要的只是"某个名为 user-N 的用户走了流量"。
func TestStatsWithRealSingBox(t *testing.T) {
	bin := realSingBox(t)
	out, err := exec.Command(bin, "version").Output()
	if err != nil {
		t.Fatal(err)
	}
	if !parseFeatures(string(out)).V2RayAPI {
		t.Skip("the sing-box at .tools was built without with_v2ray_api (run `make core`)")
	}

	const payload = 200 << 10
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(make([]byte, payload))
	}))
	defer origin.Close()

	proxyPort, apiPort := freePort(t), freePort(t)
	cfg := fmt.Sprintf(`{
  "log": {"level": "warn"},
  "inbounds": [{"type": "mixed", "tag": "in", "listen": "127.0.0.1", "listen_port": %d,
    "users": [{"username": "user-1", "password": "p1"}, {"username": "user-2", "password": "p2"}]}],
  "experimental": {"v2ray_api": {"listen": %q, "stats": {"enabled": true, "users": ["user-1", "user-2"]}}}
}`, proxyPort, statsAddr(apiPort))
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(bin, "check", "-c", path).CombinedOutput(); err != nil {
		t.Fatalf("check rejected the v2ray_api config: %v\n%s", err, out)
	}

	cmd := exec.Command(bin, "run", "-c", path)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	waitFor(t, "sing-box to listen", func() bool { return listening(proxyPort) && listening(apiPort) })

	fetch := func(user, pass string) {
		t.Helper()
		proxy := &url.URL{Scheme: "http", Host: fmt.Sprintf("127.0.0.1:%d", proxyPort), User: url.UserPassword(user, pass)}
		c := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxy), DisableKeepAlives: true}, Timeout: 10 * time.Second}
		resp, err := c.Get(origin.URL)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if n, err := io.Copy(io.Discard, resp.Body); err != nil || n != payload {
			t.Fatalf("read %d bytes, %v; want %d", n, err, payload)
		}
	}
	query := func() map[int64]traffic.Counter {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		counters, err := newStatsClient(5*time.Second).QueryStats(ctx, statsAddr(apiPort))
		if err != nil {
			t.Fatalf("QueryStats against the real core: %v", err)
		}
		m := map[int64]traffic.Counter{}
		for _, s := range samplesFromCounters(counters, map[string]int64{"user-1": 1, "user-2": 2}) {
			m[s.UserID] = s.Counter
		}
		return m
	}

	fetch("user-1", "p1")
	first := query()
	// 下行至少是响应体；上行是请求头，必然大于 0 但远小于下行。
	if c := first[1]; c.Down < payload || c.Up == 0 || c.Up >= payload {
		t.Errorf("user-1 after one fetch = %+v, want down >= %d and a small non-zero up", c, payload)
	}
	if c := first[2]; c != (traffic.Counter{}) {
		t.Errorf("user-2 never used the proxy but has %+v", c)
	}

	fetch("user-1", "p1")
	fetch("user-2", "p2")
	second := query()
	if second[1].Down < first[1].Down+payload || second[2].Down < payload {
		t.Errorf("counters did not accumulate: before %+v, after %+v", first, second)
	}
}
