package main

import (
	"errors"
	"testing"

	"github.com/Fan6512/una-seller/backend/internal/media"
)

func TestMediaConfigDisabledByDefault(t *testing.T) {
	t.Setenv("UNA_SELLER_MEDIA_ENABLED", "")
	t.Setenv("UNA_SELLER_MEDIA_DRIVER", "s3")
	service, err := configuredMediaAssets(nil)
	if err != nil || service != nil {
		t.Fatal("disabled storage must not require database or credentials")
	}
	t.Setenv("UNA_SELLER_MEDIA_ENABLED", "1")
	if _, err := configuredMediaAssets(nil); !errors.Is(err, media.ErrInvalidStorageConfig) {
		t.Fatal("enabled storage without database accepted")
	}
	t.Setenv("UNA_SELLER_MEDIA_ENABLED", "maybe")
	if _, err := configuredMediaAssets(nil); !errors.Is(err, media.ErrInvalidStorageConfig) {
		t.Fatal("invalid activation flag accepted")
	}
}
