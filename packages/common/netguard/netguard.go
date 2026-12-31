// Package netguard 提供对外部 URL 发起请求时的 SSRF 防护。
// 默认拒绝环回、私有、链路本地、未指定、组播等地址；本地联调时可设置
// ALLOW_PRIVATE_WEBHOOKS=1 放开限制。
package netguard

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// ErrBlocked 表示目标地址被安全策略拒绝。
var ErrBlocked = errors.New("目标地址不被允许")

func allowPrivate() bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv("ALLOW_PRIVATE_WEBHOOKS")))
	return v == "1" || v == "true" || v == "yes"
}

func blockedIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast() ||
		ip.IsInterfaceLocalMulticast() {
		return true
	}
	// 云元数据常用 169.254.169.254 已包含在 LinkLocalUnicast 中。
	return false
}

// ValidateURL 校验 URL 协议、主机以及解析后的全部 IP 地址。
func ValidateURL(ctx context.Context, raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return nil, fmt.Errorf("URL 格式无效: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, errors.New("仅支持 http/https 地址")
	}
	if u.Hostname() == "" {
		return nil, errors.New("URL 缺少主机名")
	}
	if u.User != nil {
		return nil, errors.New("URL 不允许包含用户信息")
	}
	if allowPrivate() {
		return u, nil
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, u.Hostname())
	if err != nil || len(ips) == 0 {
		return nil, fmt.Errorf("无法解析目标主机 %s", u.Hostname())
	}
	for _, addr := range ips {
		if blockedIP(addr.IP) {
			return nil, ErrBlocked
		}
	}
	return u, nil
}

func safeDialContext(allowAll bool) func(ctx context.Context, network, addr string) (net.Conn, error) {
	dialer := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
		if err != nil || len(ips) == 0 {
			return nil, fmt.Errorf("无法解析目标主机 %s", host)
		}
		var lastErr error
		for _, candidate := range preferIPv4(ips) {
			if !allowAll && blockedIP(candidate.IP) {
				lastErr = ErrBlocked
				continue
			}
			conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(candidate.IP.String(), port))
			if err == nil {
				return conn, nil
			}
			lastErr = err
		}
		if lastErr == nil {
			lastErr = ErrBlocked
		}
		return nil, lastErr
	}
}

// SafeHTTPClient 返回带 SSRF 防护的 HTTP 客户端：连接阶段再次解析并校验实际 IP，
// 避免 DNS 重绑定绕过。
func SafeHTTPClient(timeout time.Duration) *http.Client {
	return SafeHTTPClientWithTLS(timeout, nil)
}

// SafeHTTPClientWithTLS 返回带 SSRF 防护和自定义 TLS 配置的 HTTP 客户端。
// 调用方必须显式传入 TLS 配置；未传入时保持系统默认证书校验。
func SafeHTTPClientWithTLS(timeout time.Duration, tlsConfig *tls.Config) *http.Client {
	allowAll := allowPrivate()
	transport := &http.Transport{
		Proxy:                 nil,
		DialContext:           safeDialContext(allowAll),
		MaxIdleConns:          10,
		IdleConnTimeout:       30 * time.Second,
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: timeout,
	}
	if tlsConfig != nil {
		transport.TLSClientConfig = tlsConfig.Clone()
	}
	return &http.Client{Timeout: timeout, Transport: transport}
}

// preferIPv4 把 IPv4 候选放在 IPv6 前面。双栈主机在 IPv6 路由可达但 TLS
// 握手不完整时，避免首选 IPv6 握手超时后不再回退到可用 IPv4。
func preferIPv4(ips []net.IPAddr) []net.IPAddr {
	out := make([]net.IPAddr, 0, len(ips))
	for _, candidate := range ips {
		if candidate.IP.To4() != nil {
			out = append(out, candidate)
		}
	}
	for _, candidate := range ips {
		if candidate.IP.To4() == nil {
			out = append(out, candidate)
		}
	}
	return out
}
