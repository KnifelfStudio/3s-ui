package core

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"
)

// 这里是 sing-box V2Ray API（gRPC 的 StatsService）里面板只用到的那一个调用：QueryStats。
// 它的线格式很小——gRPC 在 HTTP/2 上发一帧 5 字节头 + protobuf 消息，响应同样，状态在 trailer 里——
// 所以直接用标准库的明文 HTTP/2 实现，不为一个调用引入 grpc 与 protobuf 两个大依赖。
// 对应的 proto 在 sing-box 源码的 experimental/v2rayapi/stats.proto。

// 服务名不是 proto 里写的 experimental.v2rayapi：sing-box 在 init 里把它改成了 V2Ray 原版的名字，好让现成的 V2Ray 客户端能连。
const queryStatsPath = "/v2ray.core.app.stats.command.StatsService/QueryStats"

// statsClient 是 V2Ray API 的最小客户端，可并发使用，复用到核心的连接。
type statsClient struct {
	http *http.Client
}

// 核心在本机，正常几毫秒就答；进程活着却不应答（卡死、端口被别的程序占着）时，没有超时采集器会一直卡在这一次读取上。
const statsTimeout = 5 * time.Second

func newStatsClient(timeout time.Duration) *statsClient {
	var p http.Protocols
	p.SetUnencryptedHTTP2(true) // 核心的 gRPC 服务不带 TLS，直接 h2c
	return &statsClient{http: &http.Client{
		Transport: &http.Transport{Protocols: &p, IdleConnTimeout: time.Minute},
		Timeout:   timeout,
	}}
}

// QueryStats 返回核心里所有计数器的当前累计值（名称 → 字节数），不重置。
// 计数器在核心重启时从零开始；还没有产生过流量的用户没有计数器，调用方应当把缺失当作 0。
func (c *statsClient) QueryStats(ctx context.Context, addr string) (map[string]int64, error) {
	// 请求是空的 QueryStatsRequest（不带 pattern 就是"全部"）：5 字节头，长度 0。
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+addr+queryStatsPath, bytes.NewReader(make([]byte, 5)))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/grpc")
	req.Header.Set("TE", "trailers")

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("query v2ray api: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxStatsResponse))
	if err != nil {
		return nil, fmt.Errorf("read v2ray api response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("v2ray api: HTTP %d", resp.StatusCode)
	}
	// 正常响应的状态在 trailer（读完 body 才有）；出错的"只有头"响应把它放在 header 里。
	status := resp.Trailer.Get("Grpc-Status")
	if status == "" {
		status = resp.Header.Get("Grpc-Status")
	}
	if status != "0" {
		return nil, fmt.Errorf("v2ray api: grpc status %q: %s", status, resp.Trailer.Get("Grpc-Message"))
	}
	msg, err := grpcMessage(body)
	if err != nil {
		return nil, err
	}
	return decodeQueryStats(msg)
}

// 一个用户两个计数器，几千用户也远小于这个上限；它只防御对端异常。
const maxStatsResponse = 16 << 20

// grpcMessage 取出 gRPC 响应体里唯一的一条消息（unary 调用）。
func grpcMessage(body []byte) ([]byte, error) {
	if len(body) == 0 {
		return nil, nil // 没有任何计数器时核心可能不发消息
	}
	if len(body) < 5 {
		return nil, errors.New("v2ray api: truncated response")
	}
	if body[0] != 0 {
		return nil, errors.New("v2ray api: compressed response is not supported")
	}
	n := binary.BigEndian.Uint32(body[1:5])
	if uint64(len(body)-5) != uint64(n) {
		return nil, fmt.Errorf("v2ray api: response length %d does not match its header %d", len(body)-5, n)
	}
	return body[5:], nil
}

// decodeQueryStats 解码 QueryStatsResponse：repeated Stat stat = 1，Stat{string name = 1; int64 value = 2}。
func decodeQueryStats(msg []byte) (map[string]int64, error) {
	out := map[string]int64{}
	err := eachField(msg, func(num uint64, v field) error {
		if num != 1 || v.bytes == nil {
			return nil // 未知字段忽略，与 protobuf 的约定一致
		}
		var name string
		var value int64
		if err := eachField(v.bytes, func(num uint64, f field) error {
			switch {
			case num == 1 && f.bytes != nil:
				name = string(f.bytes)
			case num == 2 && f.bytes == nil:
				value = int64(f.varint)
			}
			return nil
		}); err != nil {
			return err
		}
		out[name] = value
		return nil
	})
	return out, err
}

// field 是一个 protobuf 字段的值：长度前缀的类型填 bytes，varint 填 varint，其余固定宽度的类型被跳过。
type field struct {
	varint uint64
	bytes  []byte
}

var errBadProto = errors.New("v2ray api: malformed protobuf")

// eachField 遍历 b 里的所有字段。只实现面板读到的线类型：varint（0）与长度前缀（2），
// 固定宽度的（1、5）跳过，其余视为损坏。
func eachField(b []byte, fn func(num uint64, v field) error) error {
	for len(b) > 0 {
		tag, n := binary.Uvarint(b)
		if n <= 0 {
			return errBadProto
		}
		b = b[n:]
		num, wire := tag>>3, tag&7
		var f field
		switch wire {
		case 0:
			v, n := binary.Uvarint(b)
			if n <= 0 {
				return errBadProto
			}
			f.varint, b = v, b[n:]
		case 2:
			l, n := binary.Uvarint(b)
			if n <= 0 || l > uint64(len(b)-n) {
				return errBadProto
			}
			f.bytes, b = b[n:n+int(l)], b[n+int(l):]
			if f.bytes == nil {
				f.bytes = []byte{} // 空串与"不是长度前缀"要区分开
			}
		case 1:
			if len(b) < 8 {
				return errBadProto
			}
			b = b[8:]
		case 5:
			if len(b) < 4 {
				return errBadProto
			}
			b = b[4:]
		default:
			return fmt.Errorf("%w: wire type %s", errBadProto, strconv.Itoa(int(wire)))
		}
		if err := fn(num, f); err != nil {
			return err
		}
	}
	return nil
}
