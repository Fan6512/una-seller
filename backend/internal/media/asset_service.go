package media

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/publication"
	"github.com/jackc/pgx/v5"
)

var ErrAssetNotFound = errors.New("media asset not found")

type AssetDB interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

type privateAssetObjects interface {
	PrivateOriginalObjects
	SignRead(context.Context, string, time.Duration) (string, error)
}

// S3StorageProfile identifies the storage namespace, not its credentials.
// Changes to endpoint/bucket/region/addressing cannot silently repoint old rows.
func S3StorageProfile(cfg S3OriginalConfig) string {
	identity, _ := json.Marshal([]any{"s3-v1", strings.TrimSuffix(cfg.Endpoint, "/"), cfg.Region, cfg.Bucket, cfg.ForcePathStyle})
	digest := sha256.Sum256(identity)
	return hex.EncodeToString(digest[:])
}

type AssetService struct {
	db            AssetDB
	profile       string
	objects       privateAssetObjects
	intake        chan struct{}
	collectMu     sync.Mutex
	collectOwners map[string]struct{}
	collectLane   chan struct{} // only one image in flight across imports; interactive intake retains one slot
	thumbnails    thumbnailCache
}

func NewAssetService(db AssetDB, objects *S3OriginalObjects) (*AssetService, error) {
	if db == nil || objects == nil || objects.profile == "" {
		return nil, ErrInvalidStorageConfig
	}
	return newAssetService(db, objects.profile, objects), nil
}

func newAssetService(db AssetDB, profile string, objects privateAssetObjects) *AssetService {
	return &AssetService{db: db, profile: profile, objects: objects, intake: make(chan struct{}, 2), collectOwners: make(map[string]struct{}), collectLane: make(chan struct{}, 1)}
}

// SaveOriginal is an internal entry point for the future asset worker, not a
// public upload endpoint. The owner must come from a trusted server context.
// Failed or ambiguous object writes never create an asset row.
func (s *AssetService) SaveOriginal(ctx context.Context, owner string, source io.Reader) (string, error) {
	return s.saveOriginal(ctx, owner, source, "")
}

func (s *AssetService) saveOriginal(ctx context.Context, owner string, source io.Reader, expected string) (string, error) {
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if source == nil || !ownerIDPattern.MatchString(owner) {
		return "", ErrInvalidOriginal
	}
	meta, data, err := InspectOriginal(source)
	if err != nil {
		return "", err
	}
	if expected != "" && expected != meta.SHA256 {
		return "", ErrInvalidOriginal
	}
	// A committed digest hit still requires a private read and byte verification.
	// An ambiguous read must not turn into a second write.
	if existing, e := s.findVerifiedOriginal(ctx, owner, meta.SHA256); !errors.Is(e, ErrAssetNotFound) {
		return existing, e
	}
	verified, err := storeInspectedOriginal(ctx, s.objects, owner, meta, data)
	if err != nil {
		return "", err
	}
	var id string
	err = s.db.QueryRow(ctx, `INSERT INTO app.media_assets
		(owner_user_id,sha256,storage_profile,object_key,byte_size,content_type,width,height)
		VALUES ($1::uuid,$2,$3,$4,$5,$6,$7,$8)
		ON CONFLICT (owner_user_id,sha256,storage_profile) DO NOTHING
		RETURNING id::text`, owner, verified.SHA256, s.profile, verified.ObjectKey,
		verified.ByteSize, verified.ContentType, verified.Width, verified.Height).Scan(&id)
	if err == nil {
		return id, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return "", ErrOriginalStorage
	}
	// Independent statement observes the committed winning insert under
	// READ COMMITTED. Never overwrite immutable metadata on a conflict.
	err = s.db.QueryRow(ctx, `SELECT id::text FROM app.media_assets
		WHERE owner_user_id=$1::uuid AND sha256=$2 AND storage_profile=$3 AND object_key=$4
		AND byte_size=$5 AND content_type=$6 AND width=$7 AND height=$8`,
		owner, verified.SHA256, s.profile, verified.ObjectKey, verified.ByteSize,
		verified.ContentType, verified.Width, verified.Height).Scan(&id)
	if err != nil {
		return "", ErrOriginalStorage
	}
	return id, nil
}

type SignedAssetRead struct {
	URL              string `json:"url"`
	ExpiresInSeconds int    `json:"expires_in_seconds"`
}

const AssetReadTTL = time.Minute

// SignedRead resolves only the authenticated owner's asset ID. No object key,
// provider, profile, or expiry is accepted from the request.
func (s *AssetService) SignedRead(ctx context.Context, owner, assetID string) (SignedAssetRead, error) {
	key, _, err := s.originalKey(ctx, owner, assetID)
	if err != nil {
		return SignedAssetRead{}, err
	}
	signed, err := s.objects.SignRead(ctx, key, AssetReadTTL)
	if err != nil || signed == "" {
		return SignedAssetRead{}, ErrOriginalStorage
	}
	return SignedAssetRead{URL: signed, ExpiresInSeconds: int(AssetReadTTL / time.Second)}, nil
}

func (s *AssetService) PublicationOriginal(ctx context.Context, owner, assetID string) ([]byte, error) {
	key, digest, err := s.originalKey(ctx, owner, assetID)
	if err != nil {
		return nil, err
	}
	body, err := s.objects.Get(ctx, key)
	if err != nil {
		return nil, ErrOriginalStorage
	}
	defer body.Close()
	meta, data, err := InspectPublicationOriginal(body)
	if errors.Is(err, publication.ErrPictureTooLarge) {
		return nil, err
	}
	if err != nil || meta.SHA256 != digest {
		return nil, ErrOriginalMismatch
	}
	return data, nil
}

func (s *AssetService) originalKey(ctx context.Context, owner, assetID string) (string, string, error) {
	if !ownerIDPattern.MatchString(owner) || !ownerIDPattern.MatchString(assetID) {
		return "", "", ErrAssetNotFound
	}
	var profile, key, digest string
	err := s.db.QueryRow(ctx, `SELECT storage_profile,object_key,sha256 FROM app.media_assets
		WHERE owner_user_id=$1::uuid AND id=$2::uuid`, owner, assetID).Scan(&profile, &key, &digest)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", ErrAssetNotFound
	}
	if err != nil || profile != s.profile {
		return "", "", ErrOriginalStorage
	}
	expected, err := OriginalObjectKey(owner, digest)
	if err != nil || expected != key {
		return "", "", ErrOriginalStorage
	}
	return key, digest, nil
}

// Usage counts immutable originals, including unattached uploads. It does
// not estimate cloud billing or count another owner's or profile's bytes.
type Usage struct {
	Assets           int64 `json:"assets"`
	Bytes            int64 `json:"bytes"`
	Refs             int64 `json:"refs"`
	ReferencedAssets int64 `json:"referenced_assets"`
	ReferencedBytes  int64 `json:"referenced_bytes"`
}

func (s *AssetService) Usage(ctx context.Context, owner string) (Usage, error) {
	var u Usage
	if !ownerIDPattern.MatchString(owner) {
		return u, ErrAssetNotFound
	}
	err := s.db.QueryRow(ctx, `SELECT count(*),COALESCE(sum(byte_size),0),COALESCE(sum(n),0),
 count(*) FILTER (WHERE n>0),COALESCE(sum(byte_size) FILTER (WHERE n>0),0)
 FROM (SELECT a.id,a.byte_size,count(r.asset_id) AS n FROM app.media_assets a
 LEFT JOIN app.media_refs r ON r.owner_user_id=a.owner_user_id AND r.asset_id=a.id
 WHERE a.owner_user_id=$1::uuid AND a.storage_profile=$2 GROUP BY a.id) inventory`, owner, s.profile).Scan(&u.Assets, &u.Bytes, &u.Refs, &u.ReferencedAssets, &u.ReferencedBytes)
	if err != nil {
		return Usage{}, ErrOriginalStorage
	}
	return u, nil
}
