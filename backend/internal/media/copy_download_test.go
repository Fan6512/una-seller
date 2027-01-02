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
	"testing/synctest"
	"time"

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
	const alias = "https://m.media-amazon.com/images/I/b-other-name.png"
	var second bytes.Buffer
	if err := png.Encode(&second, image.NewRGBA(image.Rect(0, 0, 3, 2))); err != nil {
		t.Fatal(err)
	}
	data := map[string][]byte{a: testStorePNG(t), b: second.Bytes(), alias: second.Bytes()}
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
	got, err := service.importCollected(context.Background(), owner, map[string][]string{"": {a, b}, "sku1": {b, a}, "sku2": {alias}}, client)
	want := map[string][]string{"": {ids[a], ids[b]}, "sku1": {ids[b], ids[a]}, "sku2": {ids[b]}}
	if err != nil || !reflect.DeepEqual(got, want) || !reflect.DeepEqual(calls, map[string]int{a: 1, b: 1, alias: 1}) || objects.creates != 2 {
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

func TestImportCollectedReservesInteractiveCapacity(t *testing.T) {
	const owner = "11111111-1111-1111-1111-111111111111"
	groups := map[string][]string{"": {"https://m.media-amazon.com/first.png"}}
	service := newAssetService(assetTestDB{}, "profile", nil)
	started := make(chan struct{})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	batch := &http.Client{Transport: copyImageTransportFunc(func(r *http.Request) (*http.Response, error) {
		close(started)
		<-r.Context().Done()
		return nil, r.Context().Err()
	})}
	done := make(chan error, 1)
	go func() {
		_, err := service.importCollected(ctx, owner, groups, batch)
		done <- err
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("first import never started")
	}
	calls := 0
	other := &http.Client{Transport: copyImageTransportFunc(func(*http.Request) (*http.Response, error) {
		calls++
		return nil, errCopyImageDownload
	})}
	if _, err := service.importCollected(ctx, owner, groups, other); !errors.Is(err, ErrIntakeBusy) || calls != 0 {
		t.Fatalf("duplicate owner reached source or wrong outcome: calls=%d err=%v", calls, err)
	}
	slot, err := service.acquireIntake()
	if err != nil {
		t.Fatal("interactive slot unavailable during import:", err)
	}
	if _, err := service.acquireIntake(); !errors.Is(err, ErrIntakeBusy) {
		t.Fatal("global two-slot bound not enforced:", err)
	}
	slot()
	cancel()
	if err := <-done; !errors.Is(err, errCopyImageDownload) {
		t.Fatal("expected cancelled download:", err)
	}
	if _, err := service.importCollected(context.Background(), owner, groups, other); !errors.Is(err, errCopyImageDownload) || calls != 1 {
		t.Fatalf("batch admission not released: calls=%d err=%v", calls, err)
	}
}

func TestImportCollectedFairOwnerAdmission(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const a, b, c = "11111111-1111-1111-1111-111111111111", "22222222-2222-2222-2222-222222222222", "33333333-3333-3333-3333-333333333333"
		service := newAssetService(assetTestDB{}, "profile", nil)
		groups := map[string][]string{"": {"https://m.media-amazon.com/image.png"}}
		// Hold A in source I/O. B may wait without holding the interactive lane;
		// a duplicate B or a third owner cannot allocate a new waiter.
		ctxA, cancelA := context.WithCancel(t.Context())
		defer cancelA()
		ctxB, cancelB := context.WithCancel(t.Context())
		defer cancelB()
		source := &http.Client{Transport: copyImageTransportFunc(func(r *http.Request) (*http.Response, error) {
			<-r.Context().Done()
			return nil, r.Context().Err()
		})}
		callsB := 0
		next := &http.Client{Transport: copyImageTransportFunc(func(*http.Request) (*http.Response, error) {
			callsB++
			return nil, errCopyImageDownload
		})}
		start := func(ctx context.Context, owner string, client *http.Client) <-chan error {
			done := make(chan error, 1)
			go func() { _, err := service.importCollected(ctx, owner, groups, client); done <- err }()
			synctest.Wait()
			return done
		}
		first := start(ctxA, a, source)
		waiter := start(ctxB, b, next)
		if callsB != 0 {
			t.Fatal("waiter used network")
		}
		for _, owner := range []string{b, c} {
			if _, err := service.importCollected(t.Context(), owner, groups, next); !errors.Is(err, ErrIntakeBusy) {
				t.Fatal("admission exceeded", err)
			}
		}
		slot, err := service.acquireIntake()
		if err != nil {
			t.Fatal("interactive intake unavailable", err)
		}
		slot()
		cancelB()
		if err := <-waiter; !errors.Is(err, context.Canceled) || callsB != 0 {
			t.Fatal("cancelled waiter leaked", err, callsB)
		}
		waiter = start(t.Context(), b, next)
		cancelA()
		if err := <-first; !errors.Is(err, errCopyImageDownload) {
			t.Fatal(err)
		}
		if err := <-waiter; !errors.Is(err, errCopyImageDownload) || callsB != 1 {
			t.Fatal("waiting owner not served", err, callsB)
		}
	})
}

func TestImportCollectedRemainingBodyLimit(t *testing.T) {
	for _, declared := range []int64{-1, 4} {
		calls := 0
		client := &http.Client{Transport: copyImageTransportFunc(func(*http.Request) (*http.Response, error) {
			calls++
			return &http.Response{StatusCode: 200, ContentLength: declared, Body: io.NopCloser(strings.NewReader("1234"))}, nil
		})}
		for _, limit := range []int{0, 3} {
			if _, err := fetchOriginal(context.Background(), client, "https://m.media-amazon.com/i", limit); !errors.Is(err, ErrInvalidOriginal) {
				t.Fatalf("declared=%d limit=%d: %v", declared, limit, err)
			}
		}
		if calls != 1 {
			t.Fatalf("request after exhaustion: %d", calls)
		}
	}
}
