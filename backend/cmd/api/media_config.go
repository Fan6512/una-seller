package main

import (
	"context"
	"errors"
	"os"
	"strings"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/media"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/jackc/pgx/v5/pgxpool"
)

// An unset switch leaves media storage disabled. Partial configuration never
// activates it, and enabled storage requires the independently migrated schema.
func configuredMediaAssets(db *pgxpool.Pool) (*media.AssetService, error) {
	switch os.Getenv("UNA_SELLER_MEDIA_ENABLED") {
	case "", "0":
		return nil, nil
	case "1":
	default:
		return nil, media.ErrInvalidStorageConfig
	}
	driver := os.Getenv("UNA_SELLER_MEDIA_DRIVER")
	if db == nil || (driver != "s3" && driver != "cos") {
		return nil, media.ErrInvalidStorageConfig
	}
	cfg := media.S3OriginalConfig{
		Endpoint: os.Getenv("UNA_SELLER_MEDIA_ENDPOINT"),
		Region:   os.Getenv("UNA_SELLER_MEDIA_REGION"),
		Bucket:   os.Getenv("UNA_SELLER_MEDIA_BUCKET"),
	}
	switch os.Getenv("UNA_SELLER_MEDIA_PATH_STYLE") {
	case "1":
		cfg.ForcePathStyle = true
	case "", "0":
	default:
		return nil, media.ErrInvalidStorageConfig
	}
	id := os.Getenv("UNA_SELLER_MEDIA_ACCESS_KEY_ID")
	secret := os.Getenv("UNA_SELLER_MEDIA_SECRET_ACCESS_KEY")
	if strings.TrimSpace(id) == "" || strings.TrimSpace(secret) == "" || strings.ContainsAny(id+secret, "\r\n") {
		return nil, media.ErrInvalidStorageConfig
	}
	session := os.Getenv("UNA_SELLER_MEDIA_SESSION_TOKEN")
	if strings.ContainsAny(session, "\r\n") {
		return nil, media.ErrInvalidStorageConfig
	}
	var service *media.AssetService
	var err error
	if driver == "cos" {
		if cfg.ForcePathStyle {
			return nil, media.ErrInvalidStorageConfig
		}
		service, err = media.NewCOSAssetService(db, media.COSConfig{
			Endpoint: cfg.Endpoint, Region: cfg.Region, Bucket: cfg.Bucket,
			SecretID: id, SecretKey: secret, Token: session,
			AcceptedBucket: os.Getenv("UNA_SELLER_MEDIA_COS_ACCEPTED_ENDPOINT"),
			PreviewOrigin:  os.Getenv("UNA_SELLER_MEDIA_COS_PREVIEW_ORIGIN"),
		})
	} else {
		objects, initErr := media.NewS3OriginalObjects(cfg, aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
			return aws.Credentials{AccessKeyID: id, SecretAccessKey: secret, SessionToken: session, Source: "una-seller-media-env"}, nil
		}))
		if initErr != nil {
			return nil, media.ErrInvalidStorageConfig
		}

		service, err = media.NewAssetService(db, objects)
	}
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var ready bool
	if err := db.QueryRow(ctx, `SELECT to_regclass('app.media_assets') IS NOT NULL
		AND to_regclass('app.media_refs') IS NOT NULL AND ($1::text <> 'cos' OR to_regclass('app.media_cos_daily_usage') IS NOT NULL)`, driver).Scan(&ready); err != nil {
		return nil, errors.New("media schema preflight unavailable")
	}
	if !ready {
		return nil, errors.New("required media storage schema is missing")
	}
	return service, nil
}
