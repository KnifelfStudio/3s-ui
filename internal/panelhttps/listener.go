package panelhttps

import (
	"bufio"
	"crypto/tls"
	"net"
	"sync"
	"time"
)

// sniffTimeout 限制等客户端发出第一个字节、以及完成 TLS 握手的时间，连上来不说话的连接不能一直占着。
const sniffTimeout = 10 * time.Second

// tlsRecordHandshake 是 TLS 记录层里"握手"这种记录的类型字节，客户端的 ClientHello 总以它开头；
// 明文 HTTP 请求以方法名的字母开头，两者不会混淆。
const tlsRecordHandshake = 0x16

// sniffListener 在同一个端口上同时接受明文 HTTP 与 TLS：按每条连接的第一个字节分流，TLS 的先在这里握完手，
// 之后交给 http.Server 的就是 *tls.Conn（它据此设置 Request.TLS），明文的原样交出。
// 嗅探与握手都在各自的协程里做，慢客户端不会拖住 Accept。
type sniffListener struct {
	net.Listener
	cfg *tls.Config

	ready chan net.Conn
	done  chan struct{} // Close 时关闭
	once  sync.Once

	failed chan struct{} // 底层 Accept 出错后关闭，err 此后不再变
	err    error
}

func newSniffListener(ln net.Listener, cfg *tls.Config) *sniffListener {
	l := &sniffListener{Listener: ln, cfg: cfg, ready: make(chan net.Conn), done: make(chan struct{}), failed: make(chan struct{})}
	go l.loop()
	return l
}

// loop 不断接受底层连接。
//
// ponytail: 底层 Accept 的任何错误都当作监听结束（http.Server 因此返回、面板报错退出）；
// 瞬时错误（如文件描述符用尽）本可以退避重试。
func (l *sniffListener) loop() {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			l.err = err
			close(l.failed)
			return
		}
		go l.sniff(c)
	}
}

func (l *sniffListener) sniff(c net.Conn) {
	_ = c.SetDeadline(time.Now().Add(sniffTimeout))
	br := bufio.NewReader(c)
	first, err := br.Peek(1)
	if err != nil {
		_ = c.Close()
		return
	}
	conn := net.Conn(&bufConn{Conn: c, r: br})
	if first[0] == tlsRecordHandshake {
		tc := tls.Server(conn, l.cfg)
		if err := tc.Handshake(); err != nil {
			// 扫描器与证书不可用都会走到这里；不记日志，状态在设置页看。
			_ = c.Close()
			return
		}
		conn = tc
	}
	_ = c.SetDeadline(time.Time{})
	select {
	case l.ready <- conn:
	case <-l.done:
		_ = conn.Close()
	}
}

func (l *sniffListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.ready:
		return c, nil
	case <-l.failed:
		return nil, l.err
	}
}

func (l *sniffListener) Close() error {
	l.once.Do(func() { close(l.done) })
	return l.Listener.Close()
}

// bufConn 先交出嗅探时已经读进缓冲的字节。
type bufConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *bufConn) Read(p []byte) (int, error) { return c.r.Read(p) }
