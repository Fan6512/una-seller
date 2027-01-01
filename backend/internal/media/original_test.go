package media

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"github.com/Fan6512/una-seller/backend/internal/publication"
	"hash/crc32"
	"image"
	"image/jpeg"
	"image/png"
	"testing"
)

func TestInspectOriginal(t *testing.T) {
	im := image.NewRGBA(image.Rect(0, 0, 12, 20))
	for _, tc := range []struct {
		contentType string
		encode      func(*bytes.Buffer) error
	}{
		{"image/jpeg", func(b *bytes.Buffer) error { return jpeg.Encode(b, im, nil) }},
		{"image/png", func(b *bytes.Buffer) error { return png.Encode(b, im) }},
	} {
		t.Run(tc.contentType, func(t *testing.T) {
			var b bytes.Buffer
			if err := tc.encode(&b); err != nil {
				t.Fatal(err)
			}
			want := sha256.Sum256(b.Bytes())
			meta, raw, err := InspectOriginal(bytes.NewReader(b.Bytes()))
			if err != nil || meta.ContentType != tc.contentType || meta.Width != 12 || meta.Height != 20 ||
				meta.ByteSize != b.Len() || meta.SHA256 != hex.EncodeToString(want[:]) || !bytes.Equal(raw, b.Bytes()) {
				t.Fatalf("incorrect original: %+v %v", meta, err)
			}
			key, err := OriginalObjectKey("2a9c0000-0000-4000-8000-000000000011", meta.SHA256)
			if err != nil || key != "originals/2a9c0000-0000-4000-8000-000000000011/"+meta.SHA256 {
				t.Fatalf("incorrect key: %s %v", key, err)
			}
			other, err := OriginalObjectKey("2a9c0000-0000-4000-8000-000000000012", meta.SHA256)
			if err != nil || other == key {
				t.Fatalf("cross-owner key collision: %s %v", other, err)
			}
			if _, _, err := InspectOriginal(bytes.NewReader(b.Bytes()[:b.Len()/2])); !errors.Is(err, ErrInvalidOriginal) {
				t.Fatalf("truncated image accepted: %v", err)
			}
		})
	}
	for _, raw := range [][]byte{nil, []byte("<html>not an image</html>"), make([]byte, MaxOriginalBytes+1)} {
		if _, _, err := InspectOriginal(bytes.NewReader(raw)); !errors.Is(err, ErrInvalidOriginal) {
			t.Fatalf("invalid bytes accepted: %v", err)
		}
	}
	if _, err := OriginalObjectKey("../other", string(bytes.Repeat([]byte("a"), 64))); !errors.Is(err, ErrInvalidOriginal) {
		t.Fatalf("invalid owner accepted: %v", err)
	}
}

func TestPublicationPictureByteBoundary(t *testing.T) {
	var small bytes.Buffer
	if err := png.Encode(&small, image.NewRGBA(image.Rect(0, 0, 5, 5))); err != nil {
		t.Fatal(err)
	}
	for _, size := range []int{6 << 20, publication.MaxPictureBytes, publication.MaxPictureBytes + 1} {
		n := size - small.Len() - 12
		// Insert a well-formed, ignorable PNG ancillary chunk directly before IEND.
		chunk := make([]byte, n+12)
		binary.BigEndian.PutUint32(chunk[:4], uint32(n))
		copy(chunk[4:8], "prIv")
		binary.BigEndian.PutUint32(chunk[len(chunk)-4:], crc32.ChecksumIEEE(chunk[4:len(chunk)-4]))
		data := append([]byte(nil), small.Bytes()[:small.Len()-12]...)
		data = append(data, chunk...)
		data = append(data, small.Bytes()[small.Len()-12:]...)
		meta, raw, err := InspectPublicationOriginal(bytes.NewReader(data))
		if size > publication.MaxPictureBytes {
			if !errors.Is(err, publication.ErrPictureTooLarge) {
				t.Fatalf("publication: size=%d err=%v", size, err)
			}
			if _, _, err = InspectOriginal(bytes.NewReader(data)); err != nil {
				t.Fatalf("private original rejected: %v", err)
			}
		} else if err != nil || meta.ByteSize != size || !bytes.Equal(raw, data) {
			t.Fatalf("publication: size=%d err=%v", size, err)
		}
	}
}
