package media

import (
	"bytes"
	"context"
	"errors"
	"github.com/aws/aws-sdk-go-v2/aws"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

const previewOrigin = "https://img.example.test"
const previewRule = "<DomainRule><Status>ENABLED</Status><Name>img.example.test</Name><Type>REST</Type></DomainRule>"
const cosOwner = "2a9c0000-0000-4000-8000-000000000091"
const privateACL = "<AccessControlPolicy><Owner><ID>owner</ID></Owner><AccessControlList><Grant><Grantee><ID>owner</ID></Grantee><Permission>FULL_CONTROL</Permission></Grant></AccessControlList></AccessControlPolicy>"

// Tests for the low-level COS wire contract do not model production quotas.
// The production constructor always wraps these primitives in budgetedCOS.
func newCOSAssetService(db AssetDB, c COSConfig, transport http.RoundTripper) (*AssetService, error) {
	o, err := newCOSObjects(c, transport)
	if err != nil {
		return nil, err
	}
	return newAssetService(db, cosStorageProfile(c), o), nil
}

func testCOSConfig() COSConfig {
	const endpoint = "https://fixture-1234567890.cos.ap-test.myqcloud.com"
	return COSConfig{Bucket: "fixture-1234567890", Region: "ap-test", Endpoint: endpoint, AcceptedBucket: endpoint, SecretID: "fixture", SecretKey: "test-secret", Token: "test/token+mock="}
}

type cosFixture struct {
	public                       bool
	rules                        string
	previewStatus, previewProbes int
	t                            *testing.T
	mu                           sync.Mutex
	data                         map[string][]byte
	version, acl                 string
	puts, created                int
}

func newCOSFixture(t *testing.T) *cosFixture {
	return &cosFixture{t: t, data: map[string][]byte{}, version: "<VersioningConfiguration/>", acl: privateACL}
}

func (f *cosFixture) RoundTrip(r *http.Request) (*http.Response, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Body != nil {
		defer r.Body.Close()
	}
	c := testCOSConfig()
	if r.Header.Get("Authorization") == "" && r.Method == "GET" && strings.HasPrefix(r.URL.Path, "/originals/") {
		if r.Header.Get("x-cos-security-token") != "" || r.URL.RawQuery != "" {
			f.t.Error("credential leaked to anonymous probe")
		}
		w := httptest.NewRecorder()
		origin := r.URL.Scheme + "://" + r.URL.Host
		if origin == previewOrigin {
			f.previewProbes++
			if f.previewStatus != 0 {
				w.Header().Set("Location", c.Endpoint+r.URL.Path)
				w.WriteHeader(f.previewStatus)
				return w.Result(), nil
			}
		} else if origin != c.Endpoint {
			f.t.Error("unexpected anonymous probe destination")
		}
		if f.public {
			w.Write([]byte("anonymous"))
		} else {
			w.WriteHeader(403)
			io.WriteString(w, "<Error><Code>AccessDenied</Code></Error>")
		}
		return w.Result(), nil
	}
	if r.URL.Scheme+"://"+r.URL.Host != c.Endpoint || !strings.Contains(r.Header.Get("Authorization"), "q-signature=") || r.Header.Get("x-cos-security-token") != c.Token {
		f.t.Error("unsigned or misrouted COS request")
	}
	w := httptest.NewRecorder()
	switch {
	case r.Method == "GET" && r.URL.Path == "/" && r.URL.RawQuery == "domain":
		io.WriteString(w, "<DomainConfiguration>"+f.rules+"</DomainConfiguration>")
	case r.Method == "GET" && r.URL.Path == "/" && r.URL.RawQuery == "versioning":
		io.WriteString(w, f.version)
	case r.Method == "GET" && r.URL.Path == "/" && r.URL.RawQuery == "acl":
		io.WriteString(w, f.acl)
	case r.Method == "PUT":
		f.puts++
		if r.Header.Get("x-cos-forbid-overwrite") != "true" || !strings.Contains(r.Header.Get("Authorization"), "x-cos-forbid-overwrite") || r.Header.Get("x-cos-acl") != "" || r.Header.Get("Content-Type") != "image/png" {
			f.t.Error("missing signed create-only header or unexpected ACL/content type")
		}
		if _, ok := f.data[r.URL.Path]; ok {
			w.WriteHeader(409)
			io.WriteString(w, "<Error><Code>FileAlreadyExists</Code></Error>")
		} else {
			data, err := io.ReadAll(r.Body)
			if err != nil {
				f.t.Error(err)
			}
			f.data[r.URL.Path] = data
			f.created++
		}
	case r.Method == "GET" && f.data[r.URL.Path] != nil:
		w.Write(f.data[r.URL.Path])
	default:
		f.t.Error("unexpected operation")
		w.WriteHeader(400)
	}
	return w.Result(), nil
}

func TestCOSPrivateOriginals(t *testing.T) {
	ctx := context.Background()
	f := newCOSFixture(t)
	s, err := newCOSAssetService(assetTestDB{}, testCOSConfig(), f)
	if err != nil {
		t.Fatal(err)
	}
	data := testStorePNG(t)
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := StoreVerifiedOriginal(ctx, s.objects, cosOwner, bytes.NewReader(data)); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if f.created != 1 || f.puts != 4 {
		t.Fatal("concurrent conditional create")
	}
	for path := range f.data {
		key := strings.TrimPrefix(path, "/")
		signed, err := s.objects.SignRead(ctx, key, time.Minute)
		u, parseErr := url.Parse(signed)
		if err != nil || parseErr != nil || u.Path != path || u.Query().Get("x-cos-security-token") != testCOSConfig().Token || !strings.Contains(u.Query().Get("q-header-list"), "host") || strings.Contains(signed, "test-secret") {
			t.Fatal("invalid private read signature")
		}
		if _, err = s.objects.SignRead(ctx, key, MaxSignedReadTTL+time.Second); err == nil {
			t.Fatal("unbounded signed read")
		}
		f.public = true
		if _, err = s.objects.SignRead(ctx, key, time.Minute); err == nil {
			t.Fatal("public object signed")
		}
		if _, err = StoreVerifiedOriginal(ctx, s.objects, cosOwner, bytes.NewReader(data)); err == nil {
			t.Fatal("public deduplicated object trusted")
		}
		f.public = false
		f.data[path] = []byte("different")
		if _, err = StoreVerifiedOriginal(ctx, s.objects, cosOwner, bytes.NewReader(data)); !errors.Is(err, ErrOriginalMismatch) {
			t.Fatal("conflicting original accepted", err)
		}
	}
}

func TestCOSRefusesUnsafeBucket(t *testing.T) {
	c := testCOSConfig()
	if _, err := NewS3OriginalObjects(S3OriginalConfig{Endpoint: c.Endpoint, Region: c.Region, Bucket: c.Bucket}, aws.AnonymousCredentials{}); err == nil {
		t.Fatal("COS accepted as generic S3")
	}

	for _, change := range []func(*COSConfig){
		func(c *COSConfig) { c.AcceptedBucket = "" },
		func(c *COSConfig) { c.Region = "ap-other" },
		func(c *COSConfig) { c.Endpoint += ".invalid"; c.AcceptedBucket = c.Endpoint },
		func(c *COSConfig) { c.Bucket = "fixture" },
		func(c *COSConfig) { c.SecretKey = "" },
	} {
		c := testCOSConfig()
		change(&c)
		if _, err := newCOSAssetService(assetTestDB{}, c, newCOSFixture(t)); err == nil {
			t.Fatal("invalid COS config accepted")
		}
	}
	for _, bad := range []string{"Enabled", "Suspended", "Unknown", "public", "missing", "malformed"} {
		t.Run(bad, func(t *testing.T) {
			f := newCOSFixture(t)
			switch bad {
			case "public":
				f.acl = strings.Replace(privateACL, "<ID>owner</ID></Grantee>", "<URI>AllUsers</URI></Grantee>", 1)
			case "missing":
				f.acl = "<AccessControlPolicy/>"
			case "malformed":
				f.version = "<Error/>"
			default:
				f.version = "<VersioningConfiguration><Status>" + bad + "</Status></VersioningConfiguration>"
			}
			s, err := newCOSAssetService(assetTestDB{}, testCOSConfig(), f)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := StoreVerifiedOriginal(context.Background(), s.objects, cosOwner, bytes.NewReader(testStorePNG(t))); err == nil || f.puts != 0 {
				t.Fatal("unsafe PUT")
			}
		})
	}
}

func TestCOSPreviewOrigin(t *testing.T) {
	ctx := context.Background()
	f := newCOSFixture(t)
	c := testCOSConfig()
	original, err := newCOSAssetService(assetTestDB{}, c, f)
	if err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []string{"http://img.example.test", "https://127.0.0.1", "https://user@img.example.test", previewOrigin + "/", previewOrigin + ":8443", previewOrigin + "?a=b", previewOrigin + "#x", c.Endpoint} {
		c.PreviewOrigin = invalid
		if _, err := newCOSAssetService(assetTestDB{}, c, f); err == nil {
			t.Fatalf("accepted origin %q", invalid)
		}
	}
	c.PreviewOrigin = previewOrigin
	s, err := newCOSAssetService(assetTestDB{}, c, f)
	if err != nil || s.profile != original.profile {
		t.Fatal("preview alias changed storage identity", err)
	}
	saved, err := StoreVerifiedOriginal(ctx, s.objects, cosOwner, bytes.NewReader(testStorePNG(t)))
	if err != nil || f.previewProbes != 0 {
		t.Fatal("original write or readback depends on preview", err)
	}
	for _, rules := range []string{"", previewRule + previewRule, strings.Replace(previewRule, "ENABLED", "DISABLED", 1), strings.Replace(previewRule, "REST", "WEBSITE", 1), strings.Replace(previewRule, "img.", "other.", 1)} {
		f.rules = rules
		if result, err := s.objects.SignRead(ctx, saved.ObjectKey, AssetReadTTL); err == nil || result != "" || f.previewProbes != 0 {
			t.Fatal("unverified domain used")
		}
	}
	f.rules = previewRule
	for _, status := range []int{200, 302, 403, 503} {
		f.previewStatus = status
		if result, err := s.objects.SignRead(ctx, saved.ObjectKey, AssetReadTTL); err == nil || result != "" {
			t.Fatal("unproven privacy accepted", status)
		}
	}
	f.previewStatus = 0
	signed, err := s.objects.SignRead(ctx, saved.ObjectKey, AssetReadTTL)
	u, parseErr := url.Parse(signed)
	if err != nil || parseErr != nil || "https://"+u.Host != previewOrigin || u.Path != "/"+saved.ObjectKey || u.Query().Get("q-header-list") != "host" || u.Query().Get("x-cos-security-token") != c.Token || f.previewProbes != 5 {
		t.Fatal("invalid signed custom preview", err)
	}
}
