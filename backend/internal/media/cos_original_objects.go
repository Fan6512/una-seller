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

	cos "github.com/tencentyun/cos-go-sdk-v5"
)

// COS uses its native conditional PUT and signature. Product data cannot
// supply a host, credentials, object name, ACL or signing lifetime.
type COSConfig struct {
	Endpoint, Region, Bucket   string
	SecretID, SecretKey, Token string
	AcceptedBucket             string
}

type cosObjects struct {
	cfg    COSConfig
	client *http.Client
	signer *cos.Client
}

var emptyCOSVersion = regexp.MustCompile(`^\s*(<Status>\s*</Status>|<Status\s*/>)?\s*$`)
var cosBucket = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*-[1-9][0-9]+$`)

func NewCOSAssetService(db AssetDB, c COSConfig) (*AssetService, error) {
	return newCOSAssetService(db, c, http.DefaultTransport)
}

func newCOSAssetService(db AssetDB, c COSConfig, transport http.RoundTripper) (*AssetService, error) {
	if db == nil || transport == nil || !cosBucket.MatchString(c.Bucket) || len(c.Bucket) > 63 || !s3RegionPattern.MatchString(c.Region) ||
		c.Endpoint != "https://"+c.Bucket+".cos."+c.Region+".myqcloud.com" || c.AcceptedBucket != c.Endpoint ||
		c.SecretID == "" || c.SecretKey == "" || strings.ContainsAny(c.SecretID+c.SecretKey+c.Token, " \t\r\n") {
		return nil, ErrInvalidStorageConfig
	}
	endpoint, err := url.Parse(c.Endpoint)
	if err != nil {
		return nil, ErrInvalidStorageConfig
	}
	client := &http.Client{Transport: transport, Timeout: s3RequestTimeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	objects := &cosObjects{cfg: c, client: client, signer: cos.NewClient(&cos.BaseURL{BucketURL: endpoint}, client)}
	profile := sha256.Sum256([]byte("cos-v1\x00" + c.Endpoint))
	return newAssetService(db, hex.EncodeToString(profile[:]), objects), nil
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
func (o *cosObjects) requirePrivate(ctx context.Context, key string) error {
	req, err := http.NewRequestWithContext(ctx, "GET", o.cfg.Endpoint+"/"+key, nil)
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
	if err := o.requirePrivate(ctx, key); err != nil {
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
	if err := o.requirePrivate(ctx, key); err != nil {
		return "", err
	}
	query := url.Values{}
	if o.cfg.Token != "" {
		query.Set("x-cos-security-token", o.cfg.Token)
	}
	signed, err := o.signer.Object.GetPresignedURL(ctx, "GET", key, o.cfg.SecretID, o.cfg.SecretKey, ttl, &cos.PresignedURLOptions{Query: &query}, true)
	if err != nil || signed == nil || signed.Scheme != "https" || "https://"+signed.Host != o.cfg.Endpoint || signed.Path != "/"+key || signed.Query().Get("q-signature") == "" {
		return "", ErrOriginalStorage
	}
	return signed.String(), nil
}
