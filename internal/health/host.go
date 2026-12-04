package health

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"syscall"
	"time"

	gnet "github.com/shirou/gopsutil/v4/net"
)

// HostNet 是读本机的 Net。gopsutil 只在这个文件里出现。
type HostNet struct{}

// probeTimeout 限制一次拨号：回环上要么立刻成功要么立刻被拒，等不到就是被防火墙丢包之类的异常。
const probeTimeout = 2 * time.Second

func (HostNet) Owned(ctx context.Context, pid int) ([]Socket, error) {
	conns, err := gnet.ConnectionsPidWithContext(ctx, "inet", int32(pid))
	if err != nil {
		return nil, err
	}
	var out []Socket
	for _, c := range conns {
		switch {
		// TCP 要是 LISTEN：核心拨出去的连接本地端口也是个数，不能算监听。
		case c.Type == syscall.SOCK_STREAM && c.Status == "LISTEN":
			out = append(out, Socket{"tcp", int(c.Laddr.Port)})
		case c.Type == syscall.SOCK_DGRAM:
			out = append(out, Socket{"udp", int(c.Laddr.Port)})
		}
	}
	return out, nil
}

// specificHost 返回入站绑定的具体 IP；空或未指定地址（0.0.0.0、::）表示监听所有地址，返回 ""。
func specificHost(host string) string {
	if a, err := netip.ParseAddr(host); err != nil || a.IsUnspecified() {
		return ""
	}
	return host
}

func (HostNet) Taken(ctx context.Context, network, host string, port int) (bool, error) {
	host = specificHost(host)
	if network == "udp" {
		// UDP 没有"连接"可拨：试着绑定，被占着就报地址已在使用。
		pc, err := net.ListenPacket("udp", net.JoinHostPort(host, strconv.Itoa(port)))
		switch {
		case err == nil:
			_ = pc.Close()
			return false, nil
		case errors.Is(err, syscall.EADDRINUSE):
			return true, nil
		}
		return false, err
	}
	// 入站监听 ::，v4 与 v6 回环都试：任何一个连上就是有人在监听。绑定了具体地址的，回环连不上它，只能拨那个地址。
	hosts := []string{"127.0.0.1", "::1"}
	if host != "" {
		hosts = []string{host}
	}
	var firstErr error
	for _, host := range hosts {
		d := net.Dialer{Timeout: probeTimeout}
		c, err := d.DialContext(ctx, "tcp", net.JoinHostPort(host, strconv.Itoa(port)))
		switch {
		case err == nil:
			_ = c.Close()
			return true, nil
		case errors.Is(err, syscall.ECONNREFUSED):
		case errors.Is(err, syscall.EADDRNOTAVAIL), errors.Is(err, syscall.EAFNOSUPPORT), errors.Is(err, syscall.ENETUNREACH):
			// 这台机器没有 IPv6 回环：不是这个端口的问题。
		case firstErr == nil:
			firstErr = fmt.Errorf("dial %s: %w", host, err)
		}
	}
	return false, firstErr
}
