package media

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"strconv"
	"testing"
	"testing/synctest"

	"github.com/jackc/pgx/v5"
)

const thumbOwner = "11111111-1111-4111-8111-111111111111"
const thumbAsset = "22222222-2222-4222-8222-222222222222"

func thumbnailDB(t *testing.T, data []byte) (assetTestDB, string) {
	t.Helper()
	original, _, err := InspectOriginal(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	key, _ := OriginalObjectKey(thumbOwner, original.SHA256)
	return assetTestDB{row: func(_ string, args ...any) pgx.Row {
		return assetTestRow(func(dst ...any) error {
			if args[0] != thumbOwner || args[1] != thumbAsset {
				return pgx.ErrNoRows
			}
			*dst[0].(*string), *dst[1].(*string), *dst[2].(*string) = "fixture", key, original.SHA256
			return nil
		})
	}}, key
}

func TestThumbnailPrivateLifecycle(t *testing.T) {
	ctx := t.Context()
	src := image.NewNRGBA(image.Rect(0, 0, 400, 800))
	// Alternating transparent and solid columns must not alias to a single
	// column or darken the red edge when the pixels are averaged.
	for y := range 800 {
		for x := 0; x < 400; x += 2 {
			src.SetNRGBA(x, y, color.NRGBA{R: 255, A: 255})
		}
	}
	var raw bytes.Buffer
	if err := png.Encode(&raw, src); err != nil {
		t.Fatal(err)
	}
	db, key := thumbnailDB(t, raw.Bytes())
	objects := &assetTestObjects{testPrivateObjects: &testPrivateObjects{data: map[string][]byte{key: bytes.Clone(raw.Bytes())}}}
	s := newAssetService(db, "fixture", objects)
	if _, _, err := s.Thumbnail(ctx, thumbOwner, thumbAsset, 500); !errors.Is(err, ErrInvalidOriginal) || objects.reads != 0 {
		t.Fatal("unsupported size issued read", err)
	}
	objects.readOverride = testStorePNG(t)
	if _, _, err := s.Thumbnail(ctx, thumbOwner, thumbAsset, 200); !errors.Is(err, ErrOriginalMismatch) || !objects.lastBody.closed {
		t.Fatal("wrong original trusted", err)
	}
	objects.readOverride = nil
	for _, size := range []int{200, 600, 200} {
		data, mime, err := s.Thumbnail(ctx, thumbOwner, thumbAsset, size)
		if err != nil || mime != "image/png" {
			t.Fatal("transparent thumbnail", mime, err)
		}
		img, err := png.Decode(bytes.NewReader(data))
		if err != nil || img.Bounds() != image.Rect(0, 0, size/2, size) {
			t.Fatal("wrong dimensions", err)
		}
		if size == 200 {
			px := color.NRGBAModel.Convert(img.At(0, 0)).(color.NRGBA)
			if px.R != 255 || px.A != 128 {
				t.Fatal("alpha averaging", px)
			}
		}
		data[0] = 0 // consumer must not corrupt the next response
	}
	if _, _, err := s.Thumbnail(ctx, thumbAsset, thumbAsset, 200); !errors.Is(err, ErrAssetNotFound) {
		t.Fatal("cross-owner cache hit", err)
	}
	if _, _, err := s.Thumbnail(ctx, thumbOwner, thumbOwner, 600); !errors.Is(err, ErrAssetNotFound) {
		t.Fatal("wrong asset cache hit", err)
	}
	s.profile = "other"
	if _, _, err := s.Thumbnail(ctx, thumbOwner, thumbAsset, 600); !errors.Is(err, ErrOriginalStorage) {
		t.Fatal("wrong profile cache hit", err)
	}
	if objects.reads != 2 || objects.creates != 0 || objects.signs != 0 || !bytes.Equal(objects.data[key], raw.Bytes()) {
		t.Fatal("unexpected original access", objects.reads)
	}
}

func TestThumbnailJPEG(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 1200, 800))
	for y := range 800 {
		for x := range 1200 {
			src.SetRGBA(x, y, color.RGBA{R: byte(x), G: byte(y), B: byte(x + y), A: 255})
		}
	}
	var raw bytes.Buffer
	if err := jpeg.Encode(&raw, src, &jpeg.Options{Quality: 92}); err != nil {
		t.Fatal(err)
	}
	db, key := thumbnailDB(t, raw.Bytes())
	objects := &assetTestObjects{testPrivateObjects: &testPrivateObjects{data: map[string][]byte{key: raw.Bytes()}}}
	s := newAssetService(db, "fixture", objects)
	for _, size := range []int{200, 600} {
		data, mime, err := s.Thumbnail(t.Context(), thumbOwner, thumbAsset, size)
		if err != nil || mime != "image/jpeg" || len(data) >= raw.Len() {
			t.Fatal("opaque preview", mime, err)
		}
		img, err := jpeg.Decode(bytes.NewReader(data))
		if err != nil || img.Bounds() != image.Rect(0, 0, size, (size*2+1)/3) {
			t.Fatal("wrong dimensions", err)
		}
		t.Logf("fixture original=%d bytes, %d px=%d bytes", raw.Len(), size, len(data))
	}
}

type pausedThumbnailObjects struct {
	*assetTestObjects
	start, release chan struct{}
}

func (p *pausedThumbnailObjects) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	p.start <- struct{}{}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-p.release:
		return p.assetTestObjects.Get(ctx, key)
	}
}

func TestThumbnailSharedRead(t *testing.T) {
	data := testStorePNG(t)
	db, key := thumbnailDB(t, data)
	synctest.Test(t, func(t *testing.T) {
		objects := &pausedThumbnailObjects{
			assetTestObjects: &assetTestObjects{testPrivateObjects: &testPrivateObjects{data: map[string][]byte{key: data}}},
			start:            make(chan struct{}, 2), release: make(chan struct{}),
		}
		s := newAssetService(db, "fixture", objects)
		ctx, cancel := context.WithCancel(t.Context())
		first := make(chan error, 1)
		go func() { _, _, err := s.Thumbnail(ctx, thumbOwner, thumbAsset, 200); first <- err }()
		<-objects.start
		second := make(chan []byte, 1)
		go func() {
			b, _, err := s.Thumbnail(t.Context(), thumbOwner, thumbAsset, 600)
			if err != nil {
				t.Error(err)
			}
			second <- b
		}()
		synctest.Wait()
		cancel()
		if err := <-first; !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		close(objects.release)
		img, err := png.Decode(bytes.NewReader(<-second))
		if err != nil || img.Bounds() != image.Rect(0, 0, 2, 2) {
			t.Fatal("peer failed or tiny image upscaled", err)
		}
		if objects.reads != 1 || len(objects.start) != 0 {
			t.Fatal("duplicate requests")
		}
	})
}

func TestThumbnailCacheLimits(t *testing.T) {
	var cache thumbnailCache
	for i := 0; i <= thumbnailMaxEntries; i++ {
		cache.add(thumbnailPair{key: strconv.Itoa(i)})
	}
	if cache.entries["0"] != nil || len(cache.entries) != thumbnailMaxEntries {
		t.Fatal("entry bound")
	}
	segment := make([]byte, thumbnailMaxBytes/4)
	for i := 0; i < 5; i++ {
		cache.add(thumbnailPair{key: "large" + strconv.Itoa(i), small: thumbnail{data: segment}})
	}
	if len(cache.entries) != 4 || cache.used != thumbnailMaxBytes || cache.entries["large0"] != nil {
		t.Fatal("memory bound")
	}
}
