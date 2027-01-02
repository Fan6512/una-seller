package media

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

var errCopyImageSource = errors.New("copy image source rejected")
var errCopyImageDownload = errors.New("copy image download failed")

// Only the original image CDN, not arbitrary seller-supplied URLs.
func validCopyImageHost(host string) bool {
	host = strings.ToLower(host)
	return host == "mlstatic.com" || strings.HasSuffix(host, ".mlstatic.com")
}

func validateCopyImageURL(raw string) error {
	return validateImageURL(raw, validCopyImageHost)
}

func validCollectedHost(host string) bool {
	switch strings.ToLower(host) {
	case "m.media-amazon.com", "images-na.ssl-images-amazon.com", "images-eu.ssl-images-amazon.com", "images-fe.ssl-images-amazon.com":
		return true
	}
	return validCopyImageHost(host)
}

func validateImageURL(raw string, allowed func(string) bool) error {
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 4096 || u.Scheme != "https" || u.User != nil ||
		u.Opaque != "" || u.Fragment != "" || u.Port() != "" ||
		strings.HasSuffix(u.Host, ":") || strings.Contains(raw, "\\") ||
		!allowed(u.Hostname()) {
		return errCopyImageSource
	}
	return nil
}

var copyImageBlockedPrefixes = []netip.Prefix{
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

var copyImagePublicV6 = netip.MustParsePrefix("2000::/3")

func publicCopyImageIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsValid() || ip.Zone() != "" || !ip.IsGlobalUnicast() || ip.IsPrivate() ||
		(ip.Is6() && !copyImagePublicV6.Contains(ip)) {
		return false
	}
	for _, prefix := range copyImageBlockedPrefixes {
		if prefix.Contains(ip) {
			return false
		}
	}
	return true
}

// Resolve and check every result, then dial a checked numeric address. TLS
// still authenticates the original host. No proxy or redirect may bypass it.
func copyImageDial(lookup func(context.Context, string, string) ([]netip.Addr, error), dial func(context.Context, string, string) (net.Conn, error)) func(context.Context, string, string) (net.Conn, error) {
	return imageDial(lookup, dial, validCopyImageHost)
}
func imageDial(lookup func(context.Context, string, string) ([]netip.Addr, error), dial func(context.Context, string, string) (net.Conn, error), allowed func(string) bool) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil || port != "443" || !allowed(host) {
			return nil, errCopyImageSource
		}
		ips, err := lookup(ctx, "ip", host)
		if err != nil {
			return nil, errCopyImageDownload
		}
		if len(ips) == 0 {
			return nil, errCopyImageDownload
		}
		for _, ip := range ips {
			if !publicCopyImageIP(ip) {
				return nil, errCopyImageSource
			}
		}
		for _, ip := range ips {
			conn, err := dial(ctx, network, net.JoinHostPort(ip.Unmap().String(), port))
			if err == nil {
				return conn, nil
			}
			if ctx.Err() != nil {
				break
			}
		}
		return nil, errCopyImageDownload
	}
}

func newCopyImageClient() *http.Client {
	return imageClient(validCopyImageHost)
}
func imageClient(allowed func(string) bool) *http.Client {
	dialer := &net.Dialer{Timeout: 8 * time.Second, KeepAlive: 30 * time.Second}
	return &http.Client{
		Timeout: 30 * time.Second,
		Transport: &http.Transport{
			DialContext:            imageDial(net.DefaultResolver.LookupNetIP, dialer.DialContext, allowed),
			ForceAttemptHTTP2:      true,
			DisableCompression:     true,
			MaxIdleConns:           4,
			MaxIdleConnsPerHost:    2,
			MaxConnsPerHost:        2,
			IdleConnTimeout:        30 * time.Second,
			TLSHandshakeTimeout:    8 * time.Second,
			ResponseHeaderTimeout:  12 * time.Second,
			MaxResponseHeaderBytes: 64 << 10,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func downloadCopyImage(ctx context.Context, client *http.Client, raw string) ([]byte, error) {
	if err := validateCopyImageURL(raw); err != nil {
		return nil, err
	}
	return fetchOriginal(ctx, client, raw, MaxOriginalBytes)
}
func fetchOriginal(ctx context.Context, client *http.Client, raw string, limit int) ([]byte, error) {
	if limit <= 0 || limit > MaxOriginalBytes {
		return nil, ErrInvalidOriginal
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return nil, errCopyImageSource
	}
	req.Header.Set("Accept", "image/jpeg, image/png")
	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(err, errCopyImageSource) {
			return nil, errCopyImageSource
		}
		return nil, errCopyImageDownload
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusRequestTimeout || resp.StatusCode >= 500 {
		return nil, errCopyImageDownload
	}
	if resp.StatusCode != http.StatusOK {
		return nil, errCopyImageSource
	}
	if resp.ContentLength > int64(limit) || (resp.Header.Get("Content-Encoding") != "" && resp.Header.Get("Content-Encoding") != "identity") {
		return nil, ErrInvalidOriginal
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, int64(limit)+1))
	if err != nil {
		return nil, errCopyImageDownload
	}
	if len(body) == 0 || len(body) > limit {
		return nil, ErrInvalidOriginal
	}
	return body, nil
}

// Bound the number of live request contexts, not the number of images in
// another owner's batch. No connection or image bytes are held while queued.
func (s *AssetService) beginCollected(owner string) (func(), error) {
	s.collectMu.Lock()
	defer s.collectMu.Unlock()
	if _, busy := s.collectOwners[owner]; busy || len(s.collectOwners) >= 2 {
		return nil, ErrIntakeBusy
	}
	s.collectOwners[owner] = struct{}{}
	return func() {
		s.collectMu.Lock()
		delete(s.collectOwners, owner)
		s.collectMu.Unlock()
	}, nil
}

// ImportCollected accepts only server-loaded saved groups. Validate the
// whole URL set before the first download; never substitute a thumbnail.
func (s *AssetService) ImportCollected(ctx context.Context, owner string, groups map[string][]string) (map[string][]string, error) {
	client := imageClient(validCollectedHost)
	defer client.CloseIdleConnections()
	return s.importCollected(ctx, owner, groups, client)
}
func (s *AssetService) importCollected(ctx context.Context, owner string, groups map[string][]string, client *http.Client) (map[string][]string, error) {
	if !ownerIDPattern.MatchString(owner) || len(groups[""]) == 0 {
		return nil, ErrInvalidOriginal
	}
	unique := map[string]string{}
	for _, sources := range groups {
		for _, raw := range sources {
			if validateImageURL(raw, validCollectedHost) != nil {
				return nil, ErrInvalidOriginal
			}
			unique[raw] = ""
			if len(unique) > 120 {
				return nil, ErrInvalidOriginal
			}
		}
	}
	finish, err := s.beginCollected(owner)
	if err != nil {
		return nil, err
	}
	defer finish()
	remaining := 128 << 20
	verified := make(map[[sha256.Size]byte]string)
	for raw := range unique {
		asset, size, err := s.importCollectedImage(ctx, owner, raw, client, min(remaining, MaxOriginalBytes), verified)
		if err != nil {
			return nil, err
		}
		remaining -= size
		unique[raw] = asset
	}
	result := make(map[string][]string, len(groups))
	for group, sources := range groups {
		result[group] = make([]string, len(sources))
		for i, raw := range sources {
			result[group][i] = unique[raw]
		}
	}
	return result, nil
}

// Only completed storage confirmations may be reused, within this request/owner
// and storage profile. Never cache bucket permissions, failed writes or remote URLs.
func (s *AssetService) importCollectedImage(ctx context.Context, owner, raw string, client *http.Client, limit int, verified map[[sha256.Size]byte]string) (string, int, error) {
	if err := ctx.Err(); err != nil {
		return "", 0, err
	}
	// Yield the dedicated batch lane between images. With two admitted owners
	// the second waits only for an image, not for the whole first batch.
	select {
	case s.collectLane <- struct{}{}:
		defer func() { <-s.collectLane }()
	case <-ctx.Done():
		return "", 0, ctx.Err()
	}
	select {
	case s.intake <- struct{}{}:
		defer func() { <-s.intake }()
	case <-ctx.Done():
		return "", 0, ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		return "", 0, err
	}
	data, err := fetchOriginal(ctx, client, raw, limit)
	if err != nil {
		return "", 0, err
	}
	digest := sha256.Sum256(data)
	if asset, ok := verified[digest]; ok {
		return asset, len(data), nil
	}
	asset, err := s.SaveOriginal(ctx, owner, bytes.NewReader(data))
	if err != nil {
		return "", 0, err
	}
	verified[digest] = asset
	return asset, len(data), nil
}
