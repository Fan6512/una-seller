package httpapi

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"testing"
)

func TestPublicAIDestinationAddresses(t *testing.T) {
	for _, raw := range []string{"8.8.8.8", "2606:4700:4700::1111", "172.32.0.1"} {
		if !publicAIIP(netip.MustParseAddr(raw)) {
			t.Errorf("public address rejected: %s", raw)
		}
	}
	for _, raw := range []string{"127.0.0.1", "10.1.2.3", "172.16.0.1", "192.168.0.1", "169.254.169.254", "100.64.0.1", "192.0.2.1", "198.18.0.1", "240.0.0.1", "::1", "::ffff:10.0.0.1", "fe80::1", "fc00::1", "64:ff9b::a00:1", "2002:a00:1::1", "2001:db8::1"} {
		if publicAIIP(netip.MustParseAddr(raw)) {
			t.Errorf("non-public address accepted: %s", raw)
		}
	}
}

func TestPublicAIDialPinsValidatedIPAndRejectsMixedDNS(t *testing.T) {
	ctx := context.Background()
	var lookedUp, dialed string
	ips := []netip.Addr{netip.MustParseAddr("8.8.8.8")}
	lookup := func(_ context.Context, network, host string) ([]netip.Addr, error) {
		lookedUp = host
		return ips, nil
	}
	sentinel := errors.New("synthetic dial")
	dial := func(_ context.Context, network, address string) (net.Conn, error) {
		dialed = address
		return nil, sentinel
	}
	connect := publicAIDial(lookup, dial)
	if _, err := connect(ctx, "tcp", "provider.example.org:443"); !errors.Is(err, sentinel) ||
		lookedUp != "provider.example.org" || dialed != "8.8.8.8:443" {
		t.Fatalf("dial was not pinned: lookup=%s dial=%s error=%v", lookedUp, dialed, err)
	}
	dialed = ""
	ips = append(ips, netip.MustParseAddr("127.0.0.1"))
	if _, err := connect(ctx, "tcp", "provider.example.org:443"); !errors.Is(err, errUnsafeAIDestination) || dialed != "" {
		t.Fatalf("mixed DNS reached dial: %s error=%v", dialed, err)
	}
	ips = nil
	if _, err := connect(ctx, "tcp", "provider.example.org:443"); !errors.Is(err, errUnsafeAIDestination) || dialed != "" {
		t.Fatalf("empty DNS result reached dial: %s error=%v", dialed, err)
	}
	if _, err := connect(ctx, "tcp", "169.254.169.254:443"); !errors.Is(err, errUnsafeAIDestination) || dialed != "" {
		t.Fatalf("literal private destination reached dial: %s error=%v", dialed, err)
	}
	if _, err := connect(ctx, "tcp", "provider.example.org:80"); !errors.Is(err, errUnsafeAIDestination) || dialed != "" {
		t.Fatalf("non-HTTPS port reached dial: %s error=%v", dialed, err)
	}
	if transport := newPublicAITransport(); transport.Proxy != nil || transport.DialTLSContext != nil || transport.DialContext == nil {
		t.Fatal("account AI transport may bypass destination validation")
	}
}
