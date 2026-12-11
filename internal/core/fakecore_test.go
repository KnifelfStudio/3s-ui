package core

import (
	"cmp"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// 假核心：测试二进制自己充当 sing-box。TestMain 发现环境变量 CORE_FAKE=1 就按假核心的方式运行，
// 而不是跑测试。被测代码拿到的"核心二进制"是一个一行的 shell 脚本，它设上这个变量后 exec 测试二进制，
// 所以 Supervisor 与 Manager 走的是完整的真实进程路径（fork/exec、信号、进程组、管道），只是核心的行为由配置内容驱动。
const envFakeCore = "CORE_FAKE"

// fakeCoreBinary 是调用测试二进制充当假核心的脚本路径，整个测试进程只建一次：
// macOS 对每个新出现的可执行文件首次运行都要额外扫描约 0.2 秒，每个测试各建一份会把测试拖慢一个数量级。
var fakeCoreBinary string

// testBinary 是测试二进制自己，fakeVersionBinary 用它生成带不同版本号与行为的假核心。
var testBinary string

func TestMain(m *testing.M) {
	if os.Getenv(envFakeCore) == "1" {
		os.Exit(fakeCoreMain(os.Args[1:]))
	}
	dir, err := os.MkdirTemp("", "core-fake-")
	if err != nil {
		panic(err)
	}
	self, err := os.Executable()
	if err != nil {
		panic(err)
	}
	testBinary = self
	fakeCoreBinary = filepath.Join(dir, "sing-box")
	script := fmt.Sprintf("#!/bin/sh\nCORE_FAKE=1 exec %q \"$@\"\n", self)
	if err := os.WriteFile(fakeCoreBinary, []byte(script), 0o755); err != nil {
		panic(err)
	}
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

// fakeOpts 是假核心读取的配置（顶层 "fake" 对象）。
type fakeOpts struct {
	Marker       string `json:"marker,omitempty"`        // 运行时打印，测试据此判断进程跑的是哪份配置
	CheckFail    string `json:"check_fail,omitempty"`    // 非空：check 以这条信息失败
	NoReady      bool   `json:"no_ready,omitempty"`      // 不打印就绪行
	ExitAfterMS  *int   `json:"exit_after_ms,omitempty"` // 就绪后这么多毫秒退出
	ExitCode     int    `json:"exit_code,omitempty"`
	IgnoreTerm   bool   `json:"ignore_term,omitempty"`   // 忽略 SIGTERM，逼 Supervisor 走强杀
	ChildPIDFile string `json:"child_pidfile,omitempty"` // 在同一进程组里起一个长睡眠的子进程并把它的 pid 写到这里
	NoiseLines   int    `json:"noise_lines,omitempty"`   // 就绪前先打印这么多行……
	NoiseBytes   int    `json:"noise_bytes,omitempty"`   // ……每行这么多字节，用来验证环形缓冲区有界且管道始终被读空
}

func fakeConfig(o fakeOpts) []byte {
	b, _ := json.Marshal(map[string]any{"fake": o})
	return b
}

func intp(n int) *int { return &n }

func fakeCoreMain(args []string) int {
	if len(args) == 0 {
		return 2
	}
	switch args[0] {
	case "version":
		// 版本号与 Tags 由环境变量决定（见 fakeVersionBinary），缺省是固定的 9.9.9-fake、没有 Tags 行。
		ver := cmp.Or(os.Getenv("CORE_FAKE_VERSION"), "9.9.9-fake")
		fmt.Printf("sing-box version %s\n\nEnvironment: fake\n", ver)
		if tags := os.Getenv("CORE_FAKE_TAGS"); tags != "" {
			fmt.Println("Tags: " + tags)
		}
		return 0
	case "rule-set":
		return fakeCompile(args[1:])
	case "tools":
		return fakeFetch(args[1:])
	case "check", "run":
	default:
		return 2
	}

	var path string
	for i, a := range args {
		if a == "-c" && i+1 < len(args) {
			path = args[i+1]
		}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		fmt.Fprintln(os.Stderr, "FATAL[0000] read config:", err)
		return 1
	}
	var cfg struct {
		Fake fakeOpts `json:"fake"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		fmt.Fprintf(os.Stderr, "FATAL[0000] decode config at %s: %v\n", path, err)
		return 1
	}
	o := cfg.Fake

	if args[0] == "check" {
		if os.Getenv("CORE_FAKE_CHECK_FAIL") != "" {
			fmt.Fprintf(os.Stderr, "FATAL[0000] decode config at %s: this core rejects every config\n", path)
			return 1
		}
		if o.CheckFail != "" {
			fmt.Fprintf(os.Stderr, "FATAL[0000] decode config at %s: %s\n", path, o.CheckFail)
			return 1
		}
		return 0
	}

	// run
	if os.Getenv("CORE_FAKE_RUN_FAIL") != "" {
		fmt.Fprintln(os.Stderr, "FATAL[0000] start service: this core cannot start")
		return 1
	}
	term := make(chan os.Signal, 1)
	if o.IgnoreTerm {
		signal.Ignore(syscall.SIGTERM)
	} else {
		signal.Notify(term, syscall.SIGTERM, syscall.SIGINT)
	}
	if o.ChildPIDFile != "" {
		child := exec.Command("sleep", "300")
		if err := child.Start(); err != nil {
			fmt.Fprintln(os.Stderr, "FATAL[0000] spawn child:", err)
			return 1
		}
		_ = os.WriteFile(o.ChildPIDFile, []byte(strconv.Itoa(child.Process.Pid)), 0o600)
	}
	if o.Marker != "" {
		fmt.Println("config marker=" + o.Marker)
	}
	if o.NoiseLines > 0 {
		line := strings.Repeat("x", o.NoiseBytes)
		for i := 0; i < o.NoiseLines; i++ {
			fmt.Println(line)
		}
	}
	if !o.NoReady {
		fmt.Println("INFO[0000] sing-box started (0.00s)")
	}
	var exit <-chan time.Time
	if o.ExitAfterMS != nil {
		exit = time.After(time.Duration(*o.ExitAfterMS) * time.Millisecond)
	}
	select {
	case <-term:
		return 0
	case <-exit:
		fmt.Fprintln(os.Stderr, "FATAL[0000] fake core crashing on demand")
		return o.ExitCode
	}
}

// fakeCompile 是假的 `rule-set compile --output OUT IN`：把输入加上 "SRS" 开头写成输出，
// 并在 CORE_FAKE_COMPILE_ARGS 指向的文件里记下收到的参数；CORE_FAKE_COMPILE_FAIL 设了就以一条带路径的错误失败。
func fakeCompile(args []string) int {
	if f := os.Getenv("CORE_FAKE_COMPILE_ARGS"); f != "" {
		_ = os.WriteFile(f, []byte(strings.Join(args, " ")), 0o600)
	}
	if len(args) != 4 || args[0] != "compile" || args[1] != "--output" {
		return 2
	}
	if os.Getenv("CORE_FAKE_COMPILE_FAIL") != "" {
		fmt.Fprintf(os.Stderr, "FATAL[0000] read %s: unexpected end of JSON input\n", args[3])
		return 1
	}
	in, err := os.ReadFile(args[3])
	if err != nil {
		return 1
	}
	if err := os.WriteFile(args[2], append([]byte("SRS"), in...), 0o600); err != nil {
		return 1
	}
	return 0
}

// fakeFetch 是假的 `tools fetch ... -c CFG -o TAG URL`：在 CORE_FAKE_FETCH_ARGS 指向的文件里记下收到的参数；
// CORE_FAKE_FETCH_FAIL 设了就以一条带配置路径的错误失败。
func fakeFetch(args []string) int {
	if f := os.Getenv("CORE_FAKE_FETCH_ARGS"); f != "" {
		_ = os.WriteFile(f, []byte(strings.Join(args, " ")), 0o600)
	}
	if os.Getenv("CORE_FAKE_FETCH_FAIL") != "" {
		fmt.Fprintf(os.Stderr, "FATAL[0000] decode config at %s: connection reset by peer\n", args[3])
		return 1
	}
	return 0
}

// fakeVersionBinary 在 dir 里写一个假核心脚本：version 报告 ver 与 tags，env 是额外的行为开关
// （CORE_FAKE_CHECK_FAIL：check 一律失败；CORE_FAKE_RUN_FAIL：run 立即退出）。每份新脚本在 macOS 上首次运行要多花约 0.2 秒。
func fakeVersionBinary(t *testing.T, dir, ver, tags string, env ...string) string {
	t.Helper()
	vars := fmt.Sprintf("CORE_FAKE=1 CORE_FAKE_VERSION=%q CORE_FAKE_TAGS=%q", ver, tags)
	for _, e := range env {
		vars += " " + e + "=1"
	}
	p := filepath.Join(dir, "sing-box")
	script := fmt.Sprintf("#!/bin/sh\n%s exec %q \"$@\"\n", vars, testBinary)
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// fakeBinary 返回假核心脚本的路径。
func fakeBinary(t *testing.T) string {
	t.Helper()
	return fakeCoreBinary
}

// processAlive 判断 pid 是否还存在（signal 0 不发送信号，只检查）。
func processAlive(pid int) bool {
	return syscall.Kill(pid, 0) == nil
}

// readPID 读 fake 写下的子进程 pid；文件可能还没写出来，所以带超时等待。
func readPID(t *testing.T, path string) int {
	t.Helper()
	var pid int
	waitFor(t, "child pid file", func() bool {
		b, err := os.ReadFile(path)
		if err != nil {
			return false
		}
		n, err := strconv.Atoi(strings.TrimSpace(string(b)))
		pid = n
		return err == nil
	})
	return pid
}

// waitFor 轮询直到条件成立。被测对象是真实子进程，状态变化是异步的，只能轮询；
// 轮询间隔很短，超时只是兜底，正常情况下几毫秒就返回。
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(2 * time.Millisecond)
	}
}
