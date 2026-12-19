package panelhttps

import (
	"crypto/tls"
	"log/slog"
	"os"
	"sync"

	"github.com/KnifelfStudio/cantabox/internal/faillog"
)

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
