package media

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	cos "github.com/tencentyun/cos-go-sdk-v5"
)

// COS uses its native conditional PUT and signature. Product data cannot
// supply a host, credentials, object name, ACL or signing lifetime.
type COSConfig struct {
	Endpoint, Region, Bucket      string
	SecretID, SecretKey, Token    string
	AcceptedBucket, PreviewOrigin string
}

type cosObjects struct {
	cfg    COSConfig
	client *http.Client
	signer *cos.Client
}

var emptyCOSVersion = regexp.MustCompile(`^\s*(<Status>\s*</Status>|<Status\s*/>)?\s*$`)
var cosPreviewOrigin = regexp.MustCompile(`^https://([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$`)
var cosBucket = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*-[1-9][0-9]+$`)

func NewCOSAssetService(db *pgxpool.Pool, c COSConfig) (*AssetService, error) {
	if db == nil {
		return nil, ErrInvalidStorageConfig
	}
	// Do not implicitly replay idempotent reads on a reused connection.
	transport := &http.Transport{Proxy: http.ProxyFromEnvironment, DisableCompression: true}
	transport.DisableKeepAlives = true
	transport.ForceAttemptHTTP2 = false
	transport.Protocols = new(http.Protocols)
	transport.Protocols.SetHTTP1(true)
	objects, err := newCOSObjects(c, transport)
	if err != nil {
		return nil, err
	}
	return newAssetService(db, cosStorageProfile(c), &budgetedCOS{raw: objects, db: db}), nil
}

func cosStorageProfile(c COSConfig) string {
	profile := sha256.Sum256([]byte("cos-v1\x00" + c.Endpoint))
	return hex.EncodeToString(profile[:])
}

func newCOSObjects(c COSConfig, transport http.RoundTripper) (*cosObjects, error) {
	if transport == nil || !cosBucket.MatchString(c.Bucket) || len(c.Bucket) > 63 || !s3RegionPattern.MatchString(c.Region) ||
		c.Endpoint != "https://"+c.Bucket+".cos."+c.Region+".myqcloud.com" || c.AcceptedBucket != c.Endpoint ||
		c.SecretID == "" || c.SecretKey == "" || strings.ContainsAny(c.SecretID+c.SecretKey+c.Token, " \t\r\n") {
		return nil, ErrInvalidStorageConfig
	}
	// Only presigning uses the alias. The immutable profile and every
	// authenticated storage request stay on the accepted bucket endpoint.
	if c.PreviewOrigin == "" {
		c.PreviewOrigin = c.Endpoint
	} else if len(c.PreviewOrigin) > len("https://")+253 || !cosPreviewOrigin.MatchString(c.PreviewOrigin) || strings.HasSuffix(c.PreviewOrigin, ".myqcloud.com") || strings.HasSuffix(c.PreviewOrigin, ".tencentcos.cn") {
		return nil, ErrInvalidStorageConfig
	}
	endpoint, err := url.Parse(c.PreviewOrigin)
	if err != nil {
		return nil, ErrInvalidStorageConfig
	}
	client := &http.Client{Transport: transport, Timeout: s3RequestTimeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	objects := &cosObjects{cfg: c, client: client, signer: cos.NewClient(&cos.BaseURL{BucketURL: endpoint}, client)}
	return objects, nil
}

func (o *cosObjects) request(ctx context.Context, method, path, mime string, data []byte) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, o.cfg.Endpoint+"/"+path, bytes.NewReader(data))
	if err != nil {
		return nil, ErrOriginalStorage
	}
	if method == http.MethodPut {
		req.Header.Set("Content-Type", mime)
		req.Header.Set("x-cos-forbid-overwrite", "true")
	}
	cos.AddAuthorizationHeader(o.cfg.SecretID, o.cfg.SecretKey, o.cfg.Token, req, cos.NewAuthTime(time.Minute))
	resp, err := o.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, ErrOriginalStorage
	}
	return resp, nil
}

func decodeCOS(resp *http.Response, dst any) bool {
	defer resp.Body.Close()
	const limit = 64 << 10
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	return err == nil && len(data) <= limit && xml.Unmarshal(data, dst) == nil
}

// A previously versioned bucket (including Suspended) cannot provide the
// conditional-create guarantee. Only accept the documented unset forms.
func (o *cosObjects) preflight(ctx context.Context) error {
	res, err := o.request(ctx, "GET", "?versioning", "", nil)
	if err != nil {
		return err
	}
	var version struct {
		XMLName xml.Name `xml:"VersioningConfiguration"`
		Content string   `xml:",innerxml"`
	}
	if !decodeCOS(res, &version) || res.StatusCode != 200 || !emptyCOSVersion.MatchString(version.Content) {
		return ErrOriginalStorage
	}
	res, err = o.request(ctx, "GET", "?acl", "", nil)
	if err != nil {
		return err
	}
	var acl struct {
		XMLName xml.Name `xml:"AccessControlPolicy"`
		Owner   string   `xml:"Owner>ID"`
		Grants  []struct {
			ID         string `xml:"Grantee>ID"`
			URI        string `xml:"Grantee>URI"`
			Permission string `xml:"Permission"`
		} `xml:"AccessControlList>Grant"`
	}
	if !decodeCOS(res, &acl) || res.StatusCode != 200 || acl.Owner == "" || len(acl.Grants) != 1 || acl.Grants[0].ID != acl.Owner || acl.Grants[0].URI != "" || acl.Grants[0].Permission != "FULL_CONTROL" {
		return ErrOriginalStorage
	}
	return nil
}

func (o *cosObjects) Create(ctx context.Context, key, mime string, data []byte) error {
	if !validOriginalStorageKey(key) || len(data) == 0 || len(data) > MaxOriginalBytes || (mime != "image/jpeg" && mime != "image/png") {
		return ErrInvalidOriginal
	}
	digest := sha256.Sum256(data)
	if !strings.HasSuffix(key, "/"+hex.EncodeToString(digest[:])) {
		return ErrInvalidOriginal
	}
	ctx, cancel := context.WithTimeout(ctx, s3RequestTimeout)
	defer cancel()
	if err := o.preflight(ctx); err != nil {
		return err
	}
	resp, err := o.request(ctx, "PUT", key, mime, data)
	if err != nil {
		return err
	}
	if resp.StatusCode == 409 {
		var conflict struct {
			XMLName xml.Name `xml:"Error"`
			Code    string   `xml:"Code"`
		}
		if decodeCOS(resp, &conflict) && conflict.Code == "FileAlreadyExists" {
			return ErrOriginalAlreadyExists
		}
		return ErrOriginalStorage
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || resp.Header.Get("x-cos-version-id") != "" {
		return ErrOriginalStorage
	}
	return nil
}

// A private bucket ACL alone cannot rule out a public object ACL or policy.
// Probe the exact object without credentials, including after deduplication.
func (o *cosObjects) requirePrivate(ctx context.Context, origin, key string) error {
	req, err := http.NewRequestWithContext(ctx, "GET", origin+"/"+key, nil)
	if err != nil {
		return ErrOriginalStorage
	}
	req.Header.Set("Cache-Control", "no-cache")
	resp, err := o.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return ErrOriginalStorage
	}
	if resp.StatusCode != http.StatusForbidden {
		resp.Body.Close()
		return ErrOriginalStorage
	}
	var denied struct {
		XMLName xml.Name `xml:"Error"`
		Code    string   `xml:"Code"`
	}
	if !decodeCOS(resp, &denied) || denied.Code != "AccessDenied" {
		return ErrOriginalStorage
	}
	return nil
}

func (o *cosObjects) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	if !validOriginalStorageKey(key) {
		return nil, ErrInvalidOriginal
	}
	if err := o.requirePrivate(ctx, o.cfg.Endpoint, key); err != nil {
		return nil, err
	}
	resp, err := o.request(ctx, "GET", key, "", nil)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != 200 || resp.ContentLength > MaxOriginalBytes || resp.Header.Get("x-cos-version-id") != "" {
		resp.Body.Close()
		return nil, ErrOriginalStorage
	}
	return resp.Body, nil
}

func (o *cosObjects) SignRead(ctx context.Context, key string, ttl time.Duration) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if !validOriginalStorageKey(key) || ttl < time.Second || ttl > MaxSignedReadTTL || ttl%time.Second != 0 {
		return "", ErrInvalidOriginal
	}
	if err := o.requirePrivate(ctx, o.cfg.Endpoint, key); err != nil {
		return "", err
	}
	if o.cfg.PreviewOrigin != o.cfg.Endpoint {
		// A custom website, accelerator or alias bound to a different bucket
		// must never receive a signed preview URL. Do not follow redirects.
		resp, err := o.request(ctx, "GET", "?domain", "", nil)
		if err != nil {
			return "", err
		}
		var domains cos.BucketGetDomainResult
		if !decodeCOS(resp, &domains) || resp.StatusCode != http.StatusOK {
			return "", ErrOriginalStorage
		}
		matched := false
		for _, rule := range domains.Rules {
			if "https://"+strings.ToLower(rule.Name) != o.cfg.PreviewOrigin {
				continue
			}
			if matched || rule.Status != "ENABLED" || rule.Type != "REST" {
				return "", ErrOriginalStorage
			}
			matched = true
		}
		if !matched {
			return "", ErrOriginalStorage
		}
		if err := o.requirePrivate(ctx, o.cfg.PreviewOrigin, key); err != nil {
			return "", err
		}
	}
	query := url.Values{}
	if o.cfg.Token != "" {
		query.Set("x-cos-security-token", o.cfg.Token)
	}
	signed, err := o.signer.Object.GetPresignedURL(ctx, "GET", key, o.cfg.SecretID, o.cfg.SecretKey, ttl, &cos.PresignedURLOptions{Query: &query}, true)
	if err != nil || signed == nil || signed.Scheme != "https" || "https://"+signed.Host != o.cfg.PreviewOrigin || signed.Path != "/"+key || signed.Query().Get("q-signature") == "" {
		return "", ErrOriginalStorage
	}
	return signed.String(), nil
}
