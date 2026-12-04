package app

import (
	"fmt"
	"net"
	"time"

	"github.com/pires/go-proxyproto"
)

// proxyHeaderTimeout 限制等待 PROXY 头的时间，防止连上来不发数据的连接一直占着。
const proxyHeaderTimeout = 5 * time.Second

// listen 在 addr 上监听。proxyProtocol 为 true 时，每条连接必须以 PROXY protocol（v1/v2）头开头，
// 此后 conn.RemoteAddr()（也就是 http.Request.RemoteAddr）是头里声明的真实客户端地址，
// 登录限速据此区分来源。没有合法头的连接会被拒绝，而不是退回使用套接字地址：
// 否则谁都能绕过前置代理直连面板端口来伪装或躲避限速。
//
// ponytail: 只校验"有头"，不校验"头是谁发的"。面板端口因此必须只对前置代理可达
// （见 CLAUDE.md 的容器拓扑与防火墙要求）；需要时再加受信上游 CIDR 白名单。
func listen(addr string, proxyProtocol bool) (net.Listener, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("listen %s: %w", addr, err)
	}
	if !proxyProtocol {
		return ln, nil
	}
	return &proxyproto.Listener{
		Listener: ln,
		ConnPolicy: func(proxyproto.ConnPolicyOptions) (proxyproto.Policy, error) {
			return proxyproto.REQUIRE, nil
		},
		ReadHeaderTimeout: proxyHeaderTimeout,
	}, nil
}
