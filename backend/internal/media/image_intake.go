package media

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"image"
	"image/png"
	"io"

	"github.com/jackc/pgx/v5"
)

var ErrIntakeBusy = errors.New("image intake busy")

// Bound user intake separately from the existing worker. No queue or DB
// connection is held while waiting for a slot.
func (s *AssetService) acquireIntake() (func(), error) {
	select {
	case s.intake <- struct{}{}:
		return func() { <-s.intake }, nil
	default:
		return nil, ErrIntakeBusy
	}
}

// UploadOriginal optionally binds the declared digest to the actual bytes,
// before any storage operation. Existing callers may omit the digest.
func (s *AssetService) UploadOriginal(ctx context.Context, owner, expected string, source io.Reader) (string, error) {
	if expected != "" && !digestPattern.MatchString(expected) {
		return "", ErrInvalidOriginal
	}
	release, err := s.acquireIntake()
	if err != nil {
		return "", err
	}
	defer release()
	return s.saveOriginal(ctx, owner, source, expected)
}

// FindVerifiedOriginal exposes only a committed asset from this owner and
// storage profile. A hit must still independently verify current object bytes.
// A missing metadata row is a miss even if an orphan object exists.
func (s *AssetService) FindVerifiedOriginal(ctx context.Context, owner, digest string) (string, error) {
	release, err := s.acquireIntake()
	if err != nil {
		return "", err
	}
	defer release()
	return s.findVerifiedOriginal(ctx, owner, digest)
}
func (s *AssetService) findVerifiedOriginal(ctx context.Context, owner, digest string) (string, error) {
	key, err := OriginalObjectKey(owner, digest)
	if err != nil {
		return "", err
	}
	var id, storedKey string
	var size int64
	err = s.db.QueryRow(ctx, `SELECT id::text, object_key, byte_size FROM app.media_assets
 WHERE owner_user_id=$1::uuid AND sha256=$2 AND storage_profile=$3`, owner, digest, s.profile).Scan(&id, &storedKey, &size)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrAssetNotFound
	}
	if err != nil || storedKey != key || size < 1 || size > MaxOriginalBytes {
		return "", ErrOriginalStorage
	}
	body, err := s.objects.Get(ctx, key)
	if err != nil || body == nil {
		if body != nil {
			_ = body.Close()
		}
		return "", ErrOriginalStorage
	}
	h := sha256.New()
	n, readErr := io.Copy(h, io.LimitReader(body, size+1))
	closeErr := body.Close()
	if readErr != nil || closeErr != nil || ctx.Err() != nil {
		return "", ErrOriginalStorage
	}
	if n != size || hex.EncodeToString(h.Sum(nil)) != digest {
		return "", ErrOriginalMismatch
	}
	return id, nil
}

const ThumbnailEdge = 240

// OriginalThumbnail creates a bounded PNG preview from actual validated bytes.
// No original mutation, no stored derivative or implicit upload. PNG preserves
// alpha and avoids adding an encoder dependency; WebP client cache is separate.
func OriginalThumbnail(source io.Reader) ([]byte, error) {
	original, data, err := InspectOriginal(source)
	if err != nil {
		return nil, err
	}
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, ErrInvalidOriginal
	}
	w, h := original.Width, original.Height
	if w >= h && w > ThumbnailEdge {
		h = max(1, h*ThumbnailEdge/w)
		w = ThumbnailEdge
	} else if h > w && h > ThumbnailEdge {
		w = max(1, w*ThumbnailEdge/h)
		h = ThumbnailEdge
	}
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	bounds := src.Bounds()
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			dst.Set(x, y, src.At(bounds.Min.X+x*original.Width/w, bounds.Min.Y+y*original.Height/h))
		}
	}
	var out bytes.Buffer
	if err := png.Encode(&out, dst); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}
