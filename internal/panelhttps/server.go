package panelhttps

import (
	"context"
	"crypto/tls"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/knifelf/3s-ui/internal/faillog"
)

// readHeaderTimeout 与 HTTP 监听一致。
const readHeaderTimeout = 10 * time.Second

// keyPair 是磁盘上的一对证书/私钥文件，以及最近一次成功读出的证书。每次新握手先 stat 两个文件，
// 有变化才重新读：certmagic 续签是同目录写临时文件再改名（inode 变了），就地改写也会改 mtime 或大小。
// 这样不用轮询、也不用等签发通知，手工替换文件同样生效。
type keyPair struct {
	certFile, keyFile string
	fail              *faillog.Reporter

	mu      sync.Mutex
	seen    [2]os.FileInfo   // 最近一次读取时两个文件的状态
	cert    *tls.Certificate // 最近一次成功读出的；构造时就有，之后不会变回 nil
	loadErr error            // 读 seen 这一版文件的结果：版本没变就不重读，坏文件不会每次握手都解析一遍
	err     error            // 最近一次检查的问题；非 nil 时出示的是上一份证书
}

// loadKeyPair 读出证书与私钥（要求二者配对）。先 stat 后读：两步之间文件被换掉，下次握手看到变化会再读一遍，不会漏掉新证书。
func loadKeyPair(certFile, keyFile string, log *slog.Logger) (*keyPair, error) {
	seen, err := statPair(certFile, keyFile)
	if err != nil {
		return nil, err
	}
	c, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return nil, err
	}
	return &keyPair{
		certFile: certFile, keyFile: keyFile, seen: seen, cert: &c,
		fail: faillog.New(log.With("cert_file", certFile), "panel HTTPS certificate could not be reloaded; still serving the previous one", "panel HTTPS certificate reloaded"),
	}, nil
}

// get 返回新握手该出示的证书与当前的问题。文件读不出或不配对时沿用上一份并记一次警告：
// certmagic 先写私钥再写证书，两次改名之间的握手会看到不配对，下一次握手就好了。
func (k *keyPair) get() (*tls.Certificate, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	seen, err := statPair(k.certFile, k.keyFile)
	if err == nil && changed(k.seen, seen) {
		k.seen = seen
		var c tls.Certificate
		if c, k.loadErr = tls.LoadX509KeyPair(k.certFile, k.keyFile); k.loadErr == nil {
			k.cert = &c
		}
	}
	if err == nil {
		err = k.loadErr
	}
	k.err = err
	k.fail.Report(err)
	return k.cert, err
}

func statPair(certFile, keyFile string) ([2]os.FileInfo, error) {
	var out [2]os.FileInfo
	for i, p := range [2]string{certFile, keyFile} {
		fi, err := os.Stat(p)
		if err != nil {
			return out, err
		}
		out[i] = fi
	}
	return out, nil
}

func changed(old, cur [2]os.FileInfo) bool {
	for i := range old {
		if !os.SameFile(old[i], cur[i]) || !old[i].ModTime().Equal(cur[i].ModTime()) || old[i].Size() != cur[i].Size() {
			return true
		}
	}
	return false
}

// server 是面板的 HTTPS 监听。面板启动时开启一次，退出时关闭；运行中换证书文件（续签）由 keyPair 接住，不重启。并发安全。
type server struct {
	log *slog.Logger

	keys atomic.Pointer[keyPair] // 握手时读，不拿 mu

	mu      sync.Mutex
	srv     *http.Server // nil 表示没在监听
	closed  bool
	running sync.WaitGroup // Serve
}

// serve 在 ln 上以 k 的证书提供 h。面板已经在退出时关掉 ln 并报错。
func (s *server) serve(h http.Handler, ln net.Listener, k *keyPair) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.srv != nil {
		_ = ln.Close()
		return errors.New("panel HTTPS is shutting down or already serving")
	}
	s.keys.Store(k)
	srv := &http.Server{
		Handler:           h,
		ReadHeaderTimeout: readHeaderTimeout,
		IdleTimeout:       2 * time.Minute, // 理由同 app.Run 里的明文监听
		TLSConfig:         &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: s.certificate},
		// 扫描器的握手失败每条都会记一行，降到 Debug；证书本身读不出来由 keyPair 用 faillog 记。
		ErrorLog: slog.NewLogLogger(s.log.Handler(), slog.LevelDebug),
	}
	s.running.Add(1)
	go func() {
		defer s.running.Done()
		// ServeTLS 在 ln 之上再包 TLS，所以 PROXY 头（ln 由 Config.Listen 包装）先被剥掉，再做握手。
		err := srv.ServeTLS(ln, "", "")
		if !errors.Is(err, http.ErrServerClosed) && !errors.Is(err, net.ErrClosed) {
			s.log.Error("panel HTTPS stopped serving", "err", err)
		}
	}()
	s.srv = srv
	return nil
}

func (s *server) certificate(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	k := s.keys.Load()
	if k == nil {
		return nil, errors.New("panel HTTPS has no certificate")
	}
	c, _ := k.get() // 读不出新文件时照样出示上一份
	return c, nil
}

// status 报告是否在监听，以及证书文件此刻的问题（会顺带检查文件有没有变）。
func (s *server) status() (listening bool, certErr error) {
	s.mu.Lock()
	listening = s.srv != nil
	s.mu.Unlock()
	if !listening {
		return false, nil
	}
	if k := s.keys.Load(); k != nil {
		_, certErr = k.get()
	}
	return true, certErr
}

// close 在面板退出时调用：优雅关闭（至多到 ctx 截止），并等 Serve 返回。之后 serve 一律失败。
func (s *server) close(ctx context.Context) error {
	s.mu.Lock()
	s.closed = true
	srv := s.srv
	s.srv = nil
	s.mu.Unlock()
	var err error
	if srv != nil {
		if err = srv.Shutdown(ctx); err != nil {
			_ = srv.Close()
		}
	}
	s.running.Wait()
	return err
}
