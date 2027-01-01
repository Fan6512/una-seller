package media

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"net"
	"net/http"
	"net/netip"
	"reflect"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

type copyImageTransportFunc func(*http.Request) (*http.Response, error)

func (f copyImageTransportFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestCopyImageSourceGuards(t *testing.T) {
	for _, raw := range []string{
		"http://http2.mlstatic.com/a", "https://evil.test/a", "https://mlstatic.com.evil.test/a",
		"https://user@mlstatic.com/a", "https://mlstatic.com:443/a", "https://mlstatic.com/a#x",
		"https://127.0.0.1/a", "https://mlstatic.com:/a", "https://mlstatic.com./a",
	} {
		if !errors.Is(validateCopyImageURL(raw), errCopyImageSource) {
			t.Fatalf("unsafe URL accepted: %s", raw)
		}
	}
	if err := validateCopyImageURL("https://http2.mlstatic.com/D_NQ_NP_123-O.jpg"); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{"127.0.0.1", "10.0.0.1", "169.254.169.254", "100.64.0.1", "192.0.2.1", "::1", "::ffff:127.0.0.1", "fc00::1", "2001:db8::1", "64:ff9b::a00:1"} {
		if publicCopyImageIP(netip.MustParseAddr(raw)) {
			t.Fatalf("nonpublic address accepted: %s", raw)
		}
	}
	ctx := context.Background()
	calls := 0
	dial := func(_ context.Context, _, address string) (net.Conn, error) {
		calls++
		if address != "8.8.8.8:443" {
			t.Fatalf("dial not pinned to checked address: %s", address)
		}
		a, b := net.Pipe()
		b.Close()
		return a, nil
	}
	mixed := copyImageDial(func(context.Context, string, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("8.8.8.8"), netip.MustParseAddr("127.0.0.1")}, nil
	}, dial)
	if _, err := mixed(ctx, "tcp", "http2.mlstatic.com:443"); !errors.Is(err, errCopyImageSource) || calls != 0 {
		t.Fatalf("mixed DNS answer not rejected: %v", err)
	}
	public := copyImageDial(func(context.Context, string, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("8.8.8.8")}, nil
	}, dial)
	conn, err := public(ctx, "tcp", "http2.mlstatic.com:443")
	if err != nil || calls != 1 {
		t.Fatalf("public dial: %v", err)
	}
	conn.Close()
}

func TestCopyImageDownloadLimits(t *testing.T) {
	client := newCopyImageClient()
	for _, tc := range []struct {
		status int
		length int64
		body   string
		want   error
	}{
		{200, 3, "abc", nil},
		{200, MaxOriginalBytes + 1, "", ErrInvalidOriginal},
		{200, -1, strings.Repeat("a", MaxOriginalBytes+1), ErrInvalidOriginal},
		{200, 0, "", ErrInvalidOriginal},
		{302, 0, "", errCopyImageSource},
		{206, 3, "abc", errCopyImageSource},
		{404, 0, "", errCopyImageSource},
		{429, 0, "", errCopyImageDownload},
		{503, 0, "", errCopyImageDownload},
	} {
		calls := 0
		client.Transport = copyImageTransportFunc(func(r *http.Request) (*http.Response, error) {
			calls++
			if r.URL.Hostname() != "http2.mlstatic.com" || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
				t.Fatal("unsafe source request")
			}
			h := make(http.Header)
			h.Set("Location", "https://127.0.0.1/private")
			return &http.Response{StatusCode: tc.status, Header: h, ContentLength: tc.length, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
		})
		_, err := downloadCopyImage(context.Background(), client, "https://http2.mlstatic.com/image.jpg")
		if !errors.Is(err, tc.want) || calls != 1 {
			t.Fatalf("status=%d length=%d: %v, calls=%d", tc.status, tc.length, err, calls)
		}
	}
}

func TestImportCollectedPreservesGroupsAndDownloadsOnce(t *testing.T) {
	const owner = "11111111-1111-1111-1111-111111111111"
	const a = "https://m.media-amazon.com/images/I/a.png"
	const b = "https://http2.mlstatic.com/b.png"
	var second bytes.Buffer
	if err := png.Encode(&second, image.NewRGBA(image.Rect(0, 0, 3, 2))); err != nil {
		t.Fatal(err)
	}
	data := map[string][]byte{a: testStorePNG(t), b: second.Bytes()}
	ids := map[string]string{}
	for url, body := range data {
		meta, _, err := InspectOriginal(bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		ids[url] = meta.SHA256
	}
	db := assetTestDB{row: func(query string, args ...any) pgx.Row {
		if args[0] != owner || args[2] != "profile" {
			t.Fatal("wrong scope")
		}
		return assetTestRow(func(dest ...any) error {
			if strings.HasPrefix(query, "SELECT") {
				return pgx.ErrNoRows
			}
			*dest[0].(*string) = args[1].(string)
			return nil
		})
	}}
	objects := &assetTestObjects{testPrivateObjects: &testPrivateObjects{data: map[string][]byte{}}}
	service := newAssetService(db, "profile", objects)
	calls := map[string]int{}
	client := imageClient(validCollectedHost)
	client.Transport = copyImageTransportFunc(func(r *http.Request) (*http.Response, error) {
		raw := r.URL.String()
		calls[raw]++
		if r.Method != "GET" || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Fatal("unexpected request")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(data[raw]))}, nil
	})
	got, err := service.importCollected(context.Background(), owner, map[string][]string{"": {a, b}, "sku1": {b, a}, "sku2": {b}}, client)
	want := map[string][]string{"": {ids[a], ids[b]}, "sku1": {ids[b], ids[a]}, "sku2": {ids[b]}}
	if err != nil || !reflect.DeepEqual(got, want) || !reflect.DeepEqual(calls, map[string]int{a: 1, b: 1}) || objects.creates != 2 {
		t.Fatalf("import: %v groups=%v requests=%v creates=%d", err, got, calls, objects.creates)
	}
}

func TestImportCollectedRejectsWholeBatchBeforeDownload(t *testing.T) {
	const owner = "11111111-1111-1111-1111-111111111111"
	const a = "https://m.media-amazon.com/images/I/a.png"
	if validateCopyImageURL(a) == nil {
		t.Fatal("Amazon collection host allowed for copy worker")
	}
	client := imageClient(validCollectedHost)
	client.Transport = copyImageTransportFunc(func(*http.Request) (*http.Response, error) {
		t.Fatal("download started before batch validation")
		return nil, errCopyImageSource
	})
	service := newAssetService(assetTestDB{}, "profile", nil)
	tooMany := make([]string, 120)
	for i := range tooMany {
		tooMany[i] = fmt.Sprintf("%s?i=%d", a, i)
	}
	for _, sources := range [][]string{
		{a, "https://m.media-amazon.com.evil.test/img.png"},
		{a, "https://user@m.media-amazon.com/img.png"},
		{a, "http://http2.mlstatic.com/img.png"},
		{a, "https://127.0.0.1/internal"},
		tooMany,
	} {
		got, err := service.importCollected(context.Background(), owner, map[string][]string{"": {a}, "sku": sources}, client)
		if got != nil || !errors.Is(err, ErrInvalidOriginal) {
			t.Fatalf("invalid batch: %v %v", got, err)
		}
	}
}
