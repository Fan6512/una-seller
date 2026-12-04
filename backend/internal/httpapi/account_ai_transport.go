package httpapi

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

// Global-unicast alone includes several non-public special-purpose ranges.
// Reject them as well as local, private, multicast and transition addresses.
var blockedAIIPPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("3fff::/20"),
}

var publicAIV6Prefix = netip.MustParsePrefix("2000::/3")
var errUnsafeAIDestination = errors.New("AI endpoint must resolve exclusively to public IP addresses")

func publicAIIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsValid() || ip.Zone() != "" || !ip.IsGlobalUnicast() || ip.IsPrivate() ||
		(ip.Is6() && !publicAIV6Prefix.Contains(ip)) {
		return false
	}
	for _, prefix := range blockedAIIPPrefixes {
		if prefix.Contains(ip) {
			return false
		}
	}
	return true
}

var (
	errAccountAIURLFormat        = errors.New("AI API 地址格式不正确，请填写公开 HTTPS 域名或公网 IP")
	errAccountAIURLHTTPS         = errors.New("AI API 地址必须使用 HTTPS")
	errAccountAIURLPort          = errors.New("AI API 地址仅支持标准 HTTPS 端口 443，可省略端口或显式填写 :443")
	errAccountAIURLTrailingSlash = errors.New("AI API 地址末尾不能包含 /，请填写不带尾斜杠的地址")
	errAccountAIURLPublic        = errors.New("AI API 地址必须指向公开互联网地址，不能使用内网、回环或本机地址")
	errAccountAIURLPath          = errors.New("AI API 地址路径格式不正确，请检查重复斜杠或反斜杠")
)

func validateAccountAIBaseURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return errAccountAIURLFormat
	}
	if u.Scheme != "https" {
		return errAccountAIURLHTTPS
	}
	if u.Host == "" || u.Hostname() == "" || u.User != nil || u.ForceQuery ||
		u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" || strings.HasSuffix(u.Host, ":") {
		return errAccountAIURLFormat
	}
	if u.Port() != "" && u.Port() != "443" {
		return errAccountAIURLPort
	}
	if strings.HasSuffix(raw, "/") {
		return errAccountAIURLTrailingSlash
	}
	if strings.Contains(raw, "\\") || strings.Contains(u.Path, "//") {
		return errAccountAIURLPath
	}

	host := strings.ToLower(u.Hostname())
	if ip, err := netip.ParseAddr(host); err == nil {
		if !publicAIIP(ip) {
			return errAccountAIURLPublic
		}
		return nil
	}
	if host == "localhost" || strings.HasSuffix(host, ".localhost") ||
		strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") ||
		strings.HasSuffix(host, ".test") || strings.HasSuffix(host, ".invalid") ||
		strings.HasSuffix(host, ".example") || !strings.Contains(host, ".") {
		return errAccountAIURLPublic
	}
	for _, label := range strings.Split(host, ".") {
		if label == "" || len(label) > 63 || strings.HasPrefix(label, "-") || strings.HasSuffix(label, "-") {
			return errAccountAIURLFormat
		}
		for _, c := range label {
			if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
				return errAccountAIURLFormat
			}
		}
	}
	if len(host) > 253 {
		return errAccountAIURLFormat
	}
	return nil
}

// safeAccountAIBaseURL preserves the legacy boolean contract. Production callers should use
// validateAccountAIBaseURL to retain the actionable validation error.
func safeAccountAIBaseURL(raw string) bool {
	return validateAccountAIBaseURL(raw) == nil
}

type aiLookupIP func(context.Context, string, string) ([]netip.Addr, error)
type aiDialContext func(context.Context, string, string) (net.Conn, error)

// Resolve once per connection and dial the checked numeric address, never
// the original hostname. TLS verification still uses the URL hostname.
func publicAIDial(lookup aiLookupIP, dial aiDialContext) aiDialContext {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil || port != "443" {
			return nil, errUnsafeAIDestination
		}
		var ips []netip.Addr
		if ip, err := netip.ParseAddr(host); err == nil {
			ips = []netip.Addr{ip}
		} else {
			ips, err = lookup(ctx, "ip", host)
			if err != nil {
				return nil, err
			}
		}
		if len(ips) == 0 {
			return nil, errUnsafeAIDestination
		}
		for _, ip := range ips {
			if !publicAIIP(ip) {
				return nil, errUnsafeAIDestination
			}
		}
		var lastErr error
		for _, ip := range ips {
			conn, err := dial(ctx, network, net.JoinHostPort(ip.Unmap().String(), port))
			if err == nil {
				return conn, nil
			}
			lastErr = err
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
		}
		return nil, lastErr
	}
}

func newPublicAITransport() *http.Transport {
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	return &http.Transport{
		DialContext:           publicAIDial(net.DefaultResolver.LookupNetIP, dialer.DialContext),
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          8,
		MaxIdleConnsPerHost:   2,
		IdleConnTimeout:       30 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 15 * time.Second,
	}
}
