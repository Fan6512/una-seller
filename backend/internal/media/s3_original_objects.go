package media

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"
)

var ErrInvalidStorageConfig = errors.New("invalid private S3 storage configuration")

const s3RequestTimeout = 30 * time.Second

var (
	s3RegionPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
	s3BucketPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)
)

// S3OriginalConfig is trusted server configuration only. An explicit endpoint
// and credential provider are mandatory; there is no implicit cloud default.
type S3OriginalConfig struct {
	Endpoint       string
	Region         string
	Bucket         string
	ForcePathStyle bool
}

// S3OriginalObjects implements one private, independently accepted storage
// profile. A successful constructor is not proof of provider capabilities.
type S3OriginalObjects struct {
	client  *s3.Client
	bucket  string
	profile string
}

var _ PrivateOriginalObjects = (*S3OriginalObjects)(nil)

func NewS3OriginalObjects(cfg S3OriginalConfig, credentials aws.CredentialsProvider) (*S3OriginalObjects, error) {
	return newS3OriginalObjects(cfg, credentials, nil)
}

// transport is injectable only for isolated TLS tests.
func newS3OriginalObjects(cfg S3OriginalConfig, credentials aws.CredentialsProvider, transport http.RoundTripper) (*S3OriginalObjects, error) {
	endpoint, err := url.Parse(cfg.Endpoint)
	if err != nil || endpoint.Scheme != "https" || endpoint.Hostname() == "" ||
		endpoint.User != nil || endpoint.Opaque != "" || endpoint.RawQuery != "" ||
		endpoint.ForceQuery || endpoint.Fragment != "" || endpoint.RawFragment != "" ||
		endpoint.RawPath != "" || (endpoint.Path != "" && endpoint.Path != "/") ||
		strings.Contains(cfg.Endpoint, "#") || strings.ContainsAny(cfg.Endpoint, "\\ \t\r\n") ||
		!s3RegionPattern.MatchString(cfg.Region) || !s3BucketPattern.MatchString(cfg.Bucket) ||
		strings.Contains(cfg.Bucket, "..") || net.ParseIP(cfg.Bucket) != nil || credentials == nil {
		return nil, ErrInvalidStorageConfig
	}
	// COS must use native signed create-only requests and bucket checks.
	host := strings.TrimRight(strings.ToLower(endpoint.Hostname()), ".")
	if strings.HasSuffix(host, ".myqcloud.com") || strings.HasSuffix(host, ".tencentcos.cn") {
		return nil, ErrInvalidStorageConfig
	}
	if transport == nil {
		transport = http.DefaultTransport
	}
	httpClient := &http.Client{
		Transport: s3ConditionalTransport{base: transport},
		Timeout:   s3RequestTimeout,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	// Never fall back to anonymous requests or the machine's default AWS chain.
	checkedCredentials := aws.CredentialsProviderFunc(func(ctx context.Context) (aws.Credentials, error) {
		value, err := credentials.Retrieve(ctx)
		if err != nil || !value.HasKeys() {
			return aws.Credentials{}, ErrOriginalStorage
		}
		return value, nil
	})
	client := s3.NewFromConfig(aws.Config{
		Region:      cfg.Region,
		Credentials: aws.NewCredentialsCache(checkedCredentials),
		HTTPClient:  httpClient,
		Retryer:     func() aws.Retryer { return aws.NopRetryer{} },
	}, func(o *s3.Options) {
		o.BaseEndpoint = aws.String(strings.TrimSuffix(cfg.Endpoint, "/"))
		o.UsePathStyle = cfg.ForcePathStyle
		// Avoid optional SDK-specific checksum requirements on compatible
		// endpoints. StoreVerifiedOriginal independently verifies SHA-256.
		o.RequestChecksumCalculation = aws.RequestChecksumCalculationWhenRequired
		o.ResponseChecksumValidation = aws.ResponseChecksumValidationWhenRequired
	})
	return &S3OriginalObjects{client: client, bucket: cfg.Bucket, profile: S3StorageProfile(cfg)}, nil
}

func validOriginalStorageKey(key string) bool {
	parts := strings.Split(key, "/")
	return len(parts) == 3 && parts[0] == "originals" &&
		ownerIDPattern.MatchString(parts[1]) && digestPattern.MatchString(parts[2])
}

func (s *S3OriginalObjects) Create(ctx context.Context, key, contentType string, body []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !validOriginalStorageKey(key) || len(body) == 0 || len(body) > MaxOriginalBytes ||
		(contentType != "image/jpeg" && contentType != "image/png") {
		return ErrInvalidOriginal
	}
	digest := sha256.Sum256(body)
	if !strings.HasSuffix(key, "/"+hex.EncodeToString(digest[:])) {
		return ErrInvalidOriginal
	}
	// At most three explicit conditional PUTs within one shared budget.
	// Every attempt gets a fresh reader and the same immutable digest key.
	// A lost response never authorizes overwrite or a successful DB row.
	putCtx, cancel := context.WithTimeout(ctx, s3RequestTimeout)
	defer cancel()
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		_, err = s.client.PutObject(putCtx, &s3.PutObjectInput{
			Bucket:        aws.String(s.bucket),
			Key:           aws.String(key),
			Body:          bytes.NewReader(body),
			ContentType:   aws.String(contentType),
			ContentLength: aws.Int64(int64(len(body))),
			IfNoneMatch:   aws.String("*"),
		})
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var retry *s3RetryableTransportError
		if !errors.As(err, &retry) || attempt == 2 || putCtx.Err() != nil {
			break
		}
		timer := time.NewTimer(time.Duration(attempt+1) * 100 * time.Millisecond)
		select {
		case <-putCtx.Done():
			timer.Stop()
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return ErrOriginalStorage
		case <-timer.C:
		}
	}
	var apiErr smithy.APIError
	var status interface{ HTTPStatusCode() int }
	if errors.As(err, &apiErr) && errors.As(err, &status) {
		switch {
		case status.HTTPStatusCode() == http.StatusPreconditionFailed && apiErr.ErrorCode() == "PreconditionFailed":
			return ErrOriginalAlreadyExists
		case status.HTTPStatusCode() == http.StatusConflict && apiErr.ErrorCode() == "ConditionalRequestConflict":
			return ErrOriginalConflict
		}
	}
	// Never include a provider response, URL, or credentials in caller errors.
	return ErrOriginalStorage
}

func (s *S3OriginalObjects) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !validOriginalStorageKey(key) {
		return nil, ErrInvalidOriginal
	}
	out, err := s.client.GetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(key),
	})
	if err != nil || out == nil || out.Body == nil {
		if out != nil && out.Body != nil {
			_ = out.Body.Close()
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, ErrOriginalStorage
	}
	return out.Body, nil
}

const MaxSignedReadTTL = 5 * time.Minute

// SignRead is a transport primitive. Only the owner-authorized asset service
// may expose its result. A URL is a short-lived bearer capability.
func (s *S3OriginalObjects) SignRead(ctx context.Context, key string, ttl time.Duration) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if !validOriginalStorageKey(key) || ttl < time.Second || ttl > MaxSignedReadTTL || ttl%time.Second != 0 {
		return "", ErrInvalidOriginal
	}
	out, err := s3.NewPresignClient(s.client).PresignGetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(key),
	}, s3.WithPresignExpires(ttl))
	if err != nil || out == nil || out.Method != http.MethodGet || out.URL == "" {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", ErrOriginalStorage
	}
	// The client receives a URL only, not additional required request headers.
	for header := range out.SignedHeader {
		if !strings.EqualFold(header, "host") {
			return "", ErrOriginalStorage
		}
	}
	u, err := url.Parse(out.URL)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
		return "", ErrOriginalStorage
	}
	return out.URL, nil
}
