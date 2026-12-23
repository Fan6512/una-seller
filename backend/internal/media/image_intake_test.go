package media

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

func TestImageIntakeVerifiedLookup(t *testing.T) {
	const owner = "11111111-1111-1111-1111-111111111111"
	const other = "22222222-2222-2222-2222-222222222222"
	data := testStorePNG(t)
	original, _, err := InspectOriginal(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	key, _ := OriginalObjectKey(owner, original.SHA256)
	objects := &assetTestObjects{testPrivateObjects: &testPrivateObjects{data: map[string][]byte{key: data}}}
	confirmed := false
	db := assetTestDB{row: func(query string, args ...any) pgx.Row {
		if !strings.Contains(query, "owner_user_id=$1::uuid AND sha256=$2 AND storage_profile=$3") || args[2] != "profile" {
			t.Fatal("missing lookup scope")
		}
		return assetTestRow(func(dst ...any) error {
			if !confirmed || args[0] != owner {
				return pgx.ErrNoRows
			}
			*dst[0].(*string) = "asset"
			*dst[1].(*string) = key
			*dst[2].(*int64) = int64(len(data))
			return nil
		})
	}}
	s := newAssetService(db, "profile", objects)
	if _, err := s.UploadOriginal(t.Context(), owner, strings.Repeat("f", 64), bytes.NewReader(data)); !errors.Is(err, ErrInvalidOriginal) || objects.creates != 0 {
		t.Fatal("forged digest reached storage", err)
	}
	if _, err := s.FindVerifiedOriginal(t.Context(), owner, original.SHA256); !errors.Is(err, ErrAssetNotFound) || objects.reads != 0 {
		t.Fatal("orphan considered verified", err)
	}
	confirmed = true
	if _, err := s.FindVerifiedOriginal(t.Context(), other, original.SHA256); !errors.Is(err, ErrAssetNotFound) || objects.reads != 0 {
		t.Fatal("cross-owner lookup", err)
	}
	if got, err := s.FindVerifiedOriginal(t.Context(), owner, original.SHA256); err != nil || got != "asset" || objects.reads != 1 {
		t.Fatal("verified lookup", got, err)
	}
	objects.readOverride = []byte("different")
	if got, err := s.FindVerifiedOriginal(t.Context(), owner, original.SHA256); !errors.Is(err, ErrOriginalMismatch) || got != "" {
		t.Fatal("changed object accepted", got, err)
	}
}

func TestImageIntakeBounded(t *testing.T) {
	s := newAssetService(nil, "profile", nil)
	done1, err := s.acquireIntake()
	if err != nil {
		t.Fatal(err)
	}
	defer done1()
	done2, err := s.acquireIntake()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.UploadOriginal(context.Background(), "11111111-1111-1111-1111-111111111111", "", bytes.NewReader(nil)); !errors.Is(err, ErrIntakeBusy) {
		t.Fatal(err)
	}
	done2()
	done3, err := s.acquireIntake()
	if err != nil {
		t.Fatal(err)
	}
	done3()
}

func TestOriginalThumbnail(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 720, 360))
	src.Set(0, 0, color.NRGBA{R: 255, A: 128})
	var raw bytes.Buffer
	if err := png.Encode(&raw, src); err != nil {
		t.Fatal(err)
	}
	before := bytes.Clone(raw.Bytes())
	thumb, err := OriginalThumbnail(bytes.NewReader(raw.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	out, err := png.Decode(bytes.NewReader(thumb))
	if err != nil || out.Bounds().Dx() != 240 || out.Bounds().Dy() != 120 {
		t.Fatal("wrong thumbnail dimensions", err)
	}
	if _, _, _, alpha := out.At(0, 0).RGBA(); alpha != 128*257 {
		t.Fatal("alpha not preserved")
	}
	if !bytes.Equal(raw.Bytes(), before) {
		t.Fatal("original changed")
	}
	if _, err := OriginalThumbnail(bytes.NewReader([]byte("invalid"))); !errors.Is(err, ErrInvalidOriginal) {
		t.Fatal("invalid source accepted")
	}
}
