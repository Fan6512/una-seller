package media

import (
	"bytes"
	"context"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/jackc/pgx/v5"
)

type assetTestDB struct {
	row func(string, ...any) pgx.Row
}

func (db assetTestDB) QueryRow(_ context.Context, query string, args ...any) pgx.Row {
	return db.row(query, args...)
}

type assetTestRow func(...any) error

func (r assetTestRow) Scan(dest ...any) error { return r(dest...) }

type assetTestObjects struct {
	*testPrivateObjects
	signs int
	key   string
}

func (s *assetTestObjects) SignRead(_ context.Context, key string, ttl time.Duration) (string, error) {
	s.signs++
	s.key = key
	if ttl != AssetReadTTL {
		return "", ErrOriginalStorage
	}
	return "https://example.invalid/signed", nil
}

func TestAssetSignedReadOwnerScope(t *testing.T) {
	const owner = "11111111-1111-1111-1111-111111111111"
	const other = "22222222-2222-2222-2222-222222222222"
	const asset = "33333333-3333-3333-3333-333333333333"
	digest := strings.Repeat("a", 64)
	key, _ := OriginalObjectKey(owner, digest)
	profile := "profile"
	db := assetTestDB{row: func(query string, args ...any) pgx.Row {
		if !strings.Contains(query, "owner_user_id=$1::uuid AND id=$2::uuid") || len(args) != 2 || args[1] != asset {
			t.Fatal("missing owner/asset predicate")
		}
		return assetTestRow(func(dest ...any) error {
			if args[0] != owner {
				return pgx.ErrNoRows
			}
			*dest[0].(*string), *dest[1].(*string), *dest[2].(*string) = profile, key, digest
			return nil
		})
	}}
	objects := &assetTestObjects{}
	service := newAssetService(db, "profile", objects)
	if _, err := service.SignedRead(context.Background(), other, asset); !errors.Is(err, ErrAssetNotFound) || objects.signs != 0 {
		t.Fatal("cross-owner signature issued")
	}
	result, err := service.SignedRead(context.Background(), owner, asset)
	if err != nil || result.ExpiresInSeconds != 60 || objects.signs != 1 || objects.key != key {
		t.Fatalf("owner read failed: %v", err)
	}
	data := testStorePNG(t)
	meta, _, err := InspectOriginal(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	digest = meta.SHA256
	key, _ = OriginalObjectKey(owner, digest)
	objects.testPrivateObjects = &testPrivateObjects{data: map[string][]byte{key: data}}
	if b, e := service.PublicationOriginal(context.Background(), owner, asset); e != nil || !bytes.Equal(b, data) {
		t.Fatal(e)
	}
	objects.readOverride = []byte("damaged")
	if _, e := service.PublicationOriginal(context.Background(), owner, asset); !errors.Is(e, ErrOriginalMismatch) {
		t.Fatal("digest mismatch accepted")
	}
	profile = "unconfigured"
	if _, err := service.SignedRead(context.Background(), owner, asset); !errors.Is(err, ErrOriginalStorage) || objects.signs != 1 {
		t.Fatal("asset profile silently remapped")
	}
}

func TestAssetSaveRequiresVerifiedBytes(t *testing.T) {
	const owner = "11111111-1111-1111-1111-111111111111"
	data := testStorePNG(t)
	objects := &assetTestObjects{testPrivateObjects: &testPrivateObjects{data: map[string][]byte{}, readOverride: []byte("wrong")}}
	calls := 0
	db := assetTestDB{row: func(query string, args ...any) pgx.Row {
		if strings.HasPrefix(query, "SELECT") {
			return assetTestRow(func(...any) error { return pgx.ErrNoRows })
		}
		calls++
		return assetTestRow(func(dest ...any) error {
			*dest[0].(*string) = "saved"
			return nil
		})
	}}
	service := newAssetService(db, "profile", objects)
	if _, err := service.SaveOriginal(context.Background(), owner, bytes.NewReader(data)); !errors.Is(err, ErrOriginalMismatch) || calls != 0 {
		t.Fatal("unverified asset persisted")
	}
	objects.readOverride = nil
	if id, err := service.SaveOriginal(context.Background(), owner, bytes.NewReader(data)); err != nil || id != "saved" || calls != 1 {
		t.Fatalf("verified asset not registered: %v", err)
	}
}

func TestS3StorageProfileNamespace(t *testing.T) {
	cfg := S3OriginalConfig{Endpoint: "https://example.invalid", Region: "auto", Bucket: "private-test", ForcePathStyle: true}
	id := S3StorageProfile(cfg)
	cfg.Endpoint += "/"
	if S3StorageProfile(cfg) != id {
		t.Fatal("trailing slash changed identity")
	}
	cfg.Bucket = "other-test"
	if S3StorageProfile(cfg) == id {
		t.Fatal("new bucket remapped old identity")
	}
}

func TestS3SignedReadURL(t *testing.T) {
	cfg := S3OriginalConfig{Endpoint: "https://example.invalid", Region: "auto", Bucket: "private-test", ForcePathStyle: true}
	adapter, err := NewS3OriginalObjects(cfg, aws.CredentialsProviderFunc(s3TestCredentials))
	if err != nil {
		t.Fatal(err)
	}
	key := s3TestKey(t, testStorePNG(t))
	link, err := adapter.SignRead(context.Background(), key, AssetReadTTL)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(link)
	if err != nil || u.Host != "example.invalid" || u.Path != "/private-test/"+key ||
		u.Query().Get("X-Amz-Expires") != "60" || u.Query().Get("X-Amz-Signature") == "" {
		t.Fatal("invalid signed read")
	}
	if _, err := adapter.SignRead(context.Background(), key, MaxSignedReadTTL+time.Second); !errors.Is(err, ErrInvalidOriginal) {
		t.Fatal("excessive expiration accepted")
	}
}
