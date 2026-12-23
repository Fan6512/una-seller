package main

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/Fan6512/una-seller/backend/internal/media"
)

// Static repository-template contract; actual Nginx syntax/requests require
// an isolated Nginx runtime, not the production vhost.
func TestRuntimeProxyContract(t *testing.T) {
	raw, err := os.ReadFile("../../../deploy/una-seller/nginx-mkd.conf")
	if err != nil {
		t.Fatal(err)
	}
	config := string(raw)
	if strings.Count(config, "client_max_body_size ") != 2 || !strings.Contains(config, "client_max_body_size 1m;") {
		t.Fatal("global body limit was changed or another route received an exception")
	}
	block := func(start string) string {
		t.Helper()
		i := strings.Index(config, start)
		if i < 0 {
			t.Fatalf("missing location %q", start)
		}
		rest := config[i:]
		end := strings.Index(rest, "\n    }")
		if end < 0 {
			t.Fatal("unterminated location")
		}
		return rest[:end]
	}
	upload := regexp.MustCompile(`location ~ "([^"]+/copy-images/upload\$)"\s*\{`).FindStringSubmatch(config)
	if len(upload) != 2 {
		t.Fatal("missing exact upload location")
	}
	route := regexp.MustCompile(upload[1])
	base := "/api/v1/products/11111111-2222-4333-8444-555555555555"
	if !route.MatchString(base + "/copy-images/upload") {
		t.Fatal("valid image upload does not match")
	}
	for _, path := range []string{
		base + "/copy-images", base + "/copy-images/upload/extra",
		base + "/publication", "/api/v1/products/------------------------------------/copy-images/upload",
		"/api/v1/account/copy-images/upload",
	} {
		if route.MatchString(path) {
			t.Fatalf("body limit leaks to %s", path)
		}
	}
	for _, location := range []string{block(upload[0]), block("location ^~ /api/v1/account/")} {
		for _, field := range []string{"proxy_pass http://127.0.0.1:8787;", "proxy_set_header Authorization $http_authorization;", `add_header Cache-Control "no-store" always;`} {
			if !strings.Contains(location, field) {
				t.Fatalf("missing proxy contract %s", field)
			}
		}
	}
	image := block(upload[0])
	if media.MaxOriginalBytes%(1024*1024) != 0 ||
		!strings.Contains(image, fmt.Sprintf("client_max_body_size %dm;", media.MaxOriginalBytes/(1024*1024))) ||
		!strings.Contains(image, "proxy_read_timeout 90s;") {
		t.Fatal("image location no longer matches Go upload budget")
	}
	// PG readiness is loopback-only; public requests must hit default 404.
	live := block("location = /healthz")
	if regexp.MustCompile(`(?m)^\s*location\b[^\n]*\breadyz\b`).MatchString(config) ||
		!strings.Contains(block("location / {"), "return 404;") ||
		!strings.Contains(live, "access_log off;") ||
		!strings.Contains(live, "proxy_pass http://127.0.0.1:8787;") ||
		!strings.Contains(live, `add_header Cache-Control "no-store" always;`) ||
		!strings.Contains(block("location = /api/v1/mercadolibre/notifications"), "return 404;") {
		t.Fatal("public liveness, private readiness or existing fail-closed gateway contract changed")
	}
}
