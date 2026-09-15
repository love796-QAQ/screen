package main

import (
	"crypto/x509"
	"errors"
	"testing"
)

func TestWebProxyFailureMessage(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{"expired", x509.CertificateInvalidError{Reason: x509.Expired}, "设备 HTTPS 证书已过期，请更新设备证书后重试"},
		{"hostname", x509.HostnameError{}, "设备 HTTPS 证书名称与目标不匹配"},
		{"authority", x509.UnknownAuthorityError{}, "设备 HTTPS 证书不受信任，请配置有效证书或明确的证书指纹"},
		{"wrapped_expired", errors.New("tls: failed to verify certificate: x509: certificate has expired or is not yet valid"), "设备 HTTPS 证书已过期，请更新设备证书后重试"},
		{"scope", errors.New("target connection failed: target outside allowed networks"), "目标不在该网关允许访问的网段内"},
		{"refused", errors.New("dial tcp 192.168.1.43:65500: connect: connection refused"), "设备拒绝连接，请检查端口和 Web 服务是否已启动"},
		{"timeout", errors.New("dial tcp: i/o timeout"), "连接设备超时，请检查设备网络状态和服务响应"},
		{"unreachable", errors.New("connect: no route to host"), "网关无法到达该设备，请检查局域网连接和路由"},
		{"generic", errors.New("dial failed"), "无法连接设备，请检查设备状态、协议和端口"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := webProxyFailureMessage(tc.err); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}
