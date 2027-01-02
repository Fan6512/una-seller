// Package media defines the independent original-image boundary.
package media

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"regexp"

	"github.com/Fan6512/una-seller/backend/internal/publication"
)

const (
	MaxOriginalBytes  = 16 * 1024 * 1024
	MaxOriginalEdge   = 8192
	MaxOriginalPixels = 16000000
)

var ErrInvalidOriginal = errors.New("unsupported, oversized or invalid original image")

type Original struct {
	SHA256      string
	ContentType string
	ByteSize    int
	Width       int
	Height      int
}

// InspectOriginal validates bounded bytes, checks dimensions before decoding,
// and returns the original bytes unchanged. No MIME inference from URLs.
func InspectOriginal(r io.Reader) (Original, []byte, error) {
	meta, data, _, err := decodeOriginal(r)
	return meta, data, err
}

// Derivatives use the very pixels validated here, without a second full decode.
func decodeOriginal(r io.Reader) (Original, []byte, image.Image, error) {
	data, err := io.ReadAll(io.LimitReader(r, MaxOriginalBytes+1))
	if err != nil {
		return Original{}, nil, nil, err
	}
	return inspectOriginalBytes(data)
}

// InspectPublicationOriginal stops at the platform limit without changing stored originals.
func InspectPublicationOriginal(r io.Reader) (Original, []byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, publication.MaxPictureBytes+1))
	if err != nil {
		return Original{}, nil, err
	}
	if len(data) > publication.MaxPictureBytes {
		return Original{}, nil, publication.ErrPictureTooLarge
	}
	meta, raw, _, err := inspectOriginalBytes(data)
	return meta, raw, err
}

func inspectOriginalBytes(data []byte) (Original, []byte, image.Image, error) {
	if len(data) == 0 || len(data) > MaxOriginalBytes {
		return Original{}, nil, nil, ErrInvalidOriginal
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > MaxOriginalEdge ||
		cfg.Height > MaxOriginalEdge || int64(cfg.Width)*int64(cfg.Height) > MaxOriginalPixels {
		return Original{}, nil, nil, ErrInvalidOriginal
	}
	var contentType string
	switch format {
	case "jpeg":
		contentType = "image/jpeg"
	case "png":
		contentType = "image/png"
	default:
		return Original{}, nil, nil, ErrInvalidOriginal
	}
	decoded, actual, err := image.Decode(bytes.NewReader(data))
	if err != nil || actual != format || decoded.Bounds().Dx() != cfg.Width || decoded.Bounds().Dy() != cfg.Height {
		return Original{}, nil, nil, ErrInvalidOriginal
	}
	digest := sha256.Sum256(data)
	return Original{
		SHA256: hex.EncodeToString(digest[:]), ContentType: contentType,
		ByteSize: len(data), Width: cfg.Width, Height: cfg.Height,
	}, data, decoded, nil
}

var (
	ownerIDPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	digestPattern  = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// OriginalObjectKey is owner-scoped and content-addressed.
func OriginalObjectKey(owner, digest string) (string, error) {
	if !ownerIDPattern.MatchString(owner) || !digestPattern.MatchString(digest) {
		return "", ErrInvalidOriginal
	}
	return "originals/" + owner + "/" + digest, nil
}
