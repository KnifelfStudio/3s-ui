package core

import (
	"fmt"
	"strings"

	"github.com/KnifelfStudio/cantabox/internal/inbound"
	"github.com/KnifelfStudio/cantabox/internal/user"
)

// listenAddr 是入站缺省的监听地址："::" 在双栈主机上同时接受 IPv4 和 IPv6。
const listenAddr = "::"

// inboundKind 描述一种协议在 sing-box 配置里与其他协议不同的地方。
// 七种协议的大部分字段（类型、监听、TLS、传输）是共通的，由 renderInbound 统一生成，
// 这里只放各自独有的部分，所以新增协议是加一条记录，而不是在 Builder 里加分支。
type inboundKind struct {
	extras func(inbound.Options) map[string]any // 协议专属字段，没有就为 nil
	// 用户在这种入站里的条目；name 是 userName 生成的稳定名称，凭据里协议用不到的字段被忽略。
	user func(in inbound.Inbound, name string, c user.Credential) map[string]any
	// sing-box 在没有任何用户时拒绝初始化这种入站（Naive），所以没有用户时整个入站不输出。
	needsUsers bool
}

var inboundKinds = map[inbound.Protocol]inboundKind{
	inbound.VLESS:     {user: vlessUser},
	inbound.VMess:     {user: vmessUser},
	inbound.Trojan:    {extras: trojanExtras, user: passwordUser},
	inbound.Hysteria2: {extras: hysteria2Extras, user: passwordUser},
	inbound.TUIC:      {extras: tuicExtras, user: tuicUser},
	inbound.AnyTLS:    {extras: anytlsExtras, user: passwordUser},
	inbound.Naive:     {user: naiveUser, needsUsers: true},
	// Snell 也必须有用户：没有 users 时 sing-box 退回单用户模式，只凭 psk 就能连，被暂停的用户（配额用尽、到期）
	// 拿着 psk 照样进得来，所以没有生效的用户时整个入站不输出，与 Naive 同一机制。
	inbound.Snell: {extras: snellExtras, user: snellUser, needsUsers: true},
}

// NeedsUsers 说明 p 协议的入站在没有任何生效用户时不会出现在核心的配置里（见 buildInbounds），
// 因而也不会监听：健康检查据此不把它当作故障。
func NeedsUsers(p inbound.Protocol) bool { return inboundKinds[p].needsUsers }

func vlessUser(in inbound.Inbound, name string, c user.Credential) map[string]any {
	m := map[string]any{"name": name, "uuid": c.UUID}
	if flow := in.VisionFlow(); flow != "" {
		m["flow"] = flow
	}
	return m
}

func vmessUser(_ inbound.Inbound, name string, c user.Credential) map[string]any {
	return map[string]any{"name": name, "uuid": c.UUID, "alterId": 0}
}

func tuicUser(_ inbound.Inbound, name string, c user.Credential) map[string]any {
	return map[string]any{"name": name, "uuid": c.UUID, "password": c.Password}
}

// Trojan、Hysteria2、AnyTLS 的用户都只是"名称 + 密码"。
func passwordUser(_ inbound.Inbound, name string, c user.Credential) map[string]any {
	return map[string]any{"name": name, "password": c.Password}
}

// Naive 的用户字段叫 username 而不是 name。
func naiveUser(_ inbound.Inbound, name string, c user.Credential) map[string]any {
	return map[string]any{"username": name, "password": c.Password}
}

// Snell 的用户是"名称 + userkey"（凭据里的 Password）。
func snellUser(_ inbound.Inbound, name string, c user.Credential) map[string]any {
	return map[string]any{"name": name, "userkey": c.Password}
}

func hysteria2Extras(o inbound.Options) map[string]any {
	m := map[string]any{}
	if o.ObfsPassword != "" {
		m["obfs"] = map[string]any{"type": "salamander", "password": o.ObfsPassword}
	}
	if o.UpMbps > 0 {
		m["up_mbps"] = o.UpMbps
	}
	if o.DownMbps > 0 {
		m["down_mbps"] = o.DownMbps
	}
	if o.IgnoreClientBandwidth {
		m["ignore_client_bandwidth"] = true
	}
	if mq := o.Masquerade; mq != nil {
		m["masquerade"] = renderMasquerade(*mq)
	}
	return m
}

// renderMasquerade 只写所选类型用得上的字段（规范化已经清掉了别的）。
func renderMasquerade(m inbound.Masquerade) map[string]any {
	out := map[string]any{"type": m.Type}
	switch m.Type {
	case "proxy":
		out["url"] = m.URL
		if m.RewriteHost {
			out["rewrite_host"] = true
		}
	case "file":
		out["directory"] = m.Directory
	case "string":
		out["status_code"] = m.StatusCode
		if len(m.Headers) > 0 {
			out["headers"] = m.Headers
		}
		if m.Content != "" {
			out["content"] = m.Content
		}
	}
	return out
}

func anytlsExtras(o inbound.Options) map[string]any {
	if o.PaddingScheme == "" {
		return nil
	}
	return map[string]any{"padding_scheme": strings.Split(o.PaddingScheme, "\n")} // 规范化保证一行一条、没有空行
}

func trojanExtras(o inbound.Options) map[string]any {
	if o.Fallback == nil {
		return nil
	}
	return map[string]any{"fallback": map[string]any{"server": o.Fallback.Server, "server_port": o.Fallback.Port}}
}

func tuicExtras(o inbound.Options) map[string]any {
	m := map[string]any{"congestion_control": o.CongestionControl}
	if o.ZeroRTT {
		m["zero_rtt_handshake"] = true
	}
	if o.AuthTimeout > 0 {
		m["auth_timeout"] = fmt.Sprintf("%ds", o.AuthTimeout)
	}
	return m
}

// snellExtras：版本 5 的混淆与版本 6 的整形各自只在有意义时写，缺省值（none / default）省略，配置保持精简。
func snellExtras(o inbound.Options) map[string]any {
	m := map[string]any{"version": o.SnellVersion, "psk": o.PSK}
	if o.ObfsMode != "" && o.ObfsMode != "none" {
		m["obfs_mode"] = o.ObfsMode
	}
	if o.Shaping != "" && o.Shaping != "default" {
		m["mode"] = o.Shaping
	}
	return m
}

// inboundTag 是入站在 sing-box 里的标签。用 id 而不是名称：改名不会让标签变化，
// 后面按标签统计流量、给用户绑定凭据时才有稳定的键。
func inboundTag(id int64) string { return fmt.Sprintf("in-%d", id) }

// renderInbound 生成一个入站在 sing-box 配置里的对象。bindings 是这个入站下应当生效的用户凭据，
// 没有用户时 users 是空数组（需要用户才能初始化的协议由调用方跳过，见 buildInbounds）。
func renderInbound(in inbound.Inbound, bindings []user.Binding) (obj map[string]any, ok bool) {
	kind, known := inboundKinds[in.Protocol]
	if !known {
		return nil, false
	}
	users := make([]any, 0, len(bindings)) // 没有用户时要序列化成 []，不是 null
	for _, b := range bindings {
		users = append(users, kind.user(in, b.UserName, b.Credential))
	}
	obj = map[string]any{
		"type":        string(in.Protocol),
		"tag":         inboundTag(in.ID),
		"listen":      listenAddr,
		"listen_port": in.Port,
		"users":       users,
	}
	if a := in.Listener.Address; a != "" {
		obj["listen"] = a
	}
	if in.Listener.TCPFastOpen {
		obj["tcp_fast_open"] = true
	}
	if in.Listener.MPTCP {
		obj["tcp_multi_path"] = true
	}
	if tls := renderTLS(in.TLS); tls != nil {
		if alpn := in.ALPN(); alpn != nil {
			tls["alpn"] = alpn
		}
		obj["tls"] = tls
	}
	if tr := renderTransport(in.Transport); tr != nil {
		obj["transport"] = tr
	}
	if in.Options.Multiplex { // 规范化只给 VLESS、VMess、Trojan 留着它
		mux := map[string]any{"enabled": true}
		if in.Options.MultiplexPadding {
			mux["padding"] = true
		}
		obj["multiplex"] = mux
	}
	if kind.extras != nil {
		for k, v := range kind.extras(in.Options) {
			obj[k] = v
		}
	}
	return obj, true
}

func renderTLS(t inbound.TLS) map[string]any {
	switch t.Mode {
	case inbound.TLSCert:
		m := map[string]any{"enabled": true, "certificate_path": t.CertificatePath, "key_path": t.KeyPath}
		// SNI 不写：sing-box 的服务端不看它（实测），它只对客户端有意义，见 share.Node.ServerName。
		if t.MinVersion != "" {
			m["min_version"] = t.MinVersion
		}
		if t.MaxVersion != "" {
			m["max_version"] = t.MaxVersion
		}
		if len(t.CipherSuites) > 0 {
			m["cipher_suites"] = t.CipherSuites
		}
		return m
	case inbound.TLSReality:
		r := t.Reality
		return map[string]any{
			"enabled":     true,
			"server_name": r.HandshakeServer,
			"reality": map[string]any{
				"enabled":     true,
				"handshake":   map[string]any{"server": r.HandshakeServer, "server_port": r.HandshakePort},
				"private_key": r.PrivateKey,
				"short_id":    []string{r.ShortID},
			},
		}
	}
	return nil
}

func renderTransport(t inbound.Transport) map[string]any {
	switch t.Type {
	case inbound.TransportWS:
		m := map[string]any{"type": "ws", "path": t.Path}
		if t.Host != "" {
			m["headers"] = map[string]any{"Host": t.Host}
		}
		return m
	case inbound.TransportHTTPUpgrade:
		// 与 ws 不同，sing-box 的 httpupgrade 把 Host 当独立字段，不放进 headers。
		m := map[string]any{"type": "httpupgrade", "path": t.Path}
		if t.Host != "" {
			m["host"] = t.Host
		}
		return m
	case inbound.TransportGRPC:
		return map[string]any{"type": "grpc", "service_name": t.ServiceName}
	}
	return nil
}
