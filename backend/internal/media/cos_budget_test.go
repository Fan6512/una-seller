package media

import (
	"bytes"
	"context"
	"errors"
	"github.com/Fan6512/una-seller/backend/migrations"
	"github.com/jackc/pgx/v5/pgxpool"
	"net/http"
	"os"
	"sync/atomic"
	"testing"
	"time"
)

type cosCounted struct {
	calls atomic.Int64
	send  func(*http.Request) (*http.Response, error)
}

func (c *cosCounted) RoundTrip(r *http.Request) (*http.Response, error) {
	c.calls.Add(1)
	return c.send(r)
}

// Cross-connection test uses the actual production constructor and SQL.
// Both transports are replaced before any call; there is no remote COS.
func TestCOSDailyBudgetPG17(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		if os.Getenv("CI") != "" {
			t.Fatal("TEST_DATABASE_URL missing in CI")
		}
		t.Skip("requires disposable PG17")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	other, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if err = migrations.Apply(ctx, pool); err != nil {
		t.Fatal(err)
	}
	var owner, owner2 string
	for _, id := range []*string{&owner, &owner2} {
		if err := pool.QueryRow(ctx, "INSERT INTO app.users(id) VALUES (gen_random_uuid()) RETURNING id::text").Scan(id); err != nil {
			t.Fatal(err)
		}
	}
	defer func() {
		if _, err := pool.Exec(ctx, "DELETE FROM app.media_cos_daily_usage WHERE owner_user_id=$1 OR owner_user_id=$2", owner, owner2); err != nil {
			t.Error(err)
		}
		if _, err := pool.Exec(ctx, "DELETE FROM app.users WHERE id=$1 OR id=$2", owner, owner2); err != nil {
			t.Error(err)
		}
	}()
	data := testStorePNG(t)
	meta, _, _ := InspectOriginal(bytes.NewReader(data))
	key, _ := OriginalObjectKey(owner, meta.SHA256)
	key2, _ := OriginalObjectKey(owner2, meta.SHA256)
	wire := &cosCounted{send: func(*http.Request) (*http.Response, error) { return nil, errors.New("unknown provider outcome") }}
	makeService := func(pool *pgxpool.Pool) *AssetService {
		s, err := NewCOSAssetService(pool, testCOSConfig())
		if err != nil {
			t.Fatal(err)
		}
		wrapped, ok := s.objects.(*budgetedCOS)
		if !ok {
			t.Fatal("production COS bypassed reservation")
		}
		wrapped.raw.(*cosObjects).client.Transport = wire
		return s
	}
	a, b := makeService(pool), makeService(other)
	if _, err := a.UploadOriginal(ctx, owner, "", bytes.NewReader(data)); err == nil || wire.calls.Load() != 0 {
		t.Fatal("unprovisioned owner dispatched")
	}
	if signed, err := a.objects.SignRead(ctx, key, time.Minute); err == nil || signed != "" || wire.calls.Load() != 0 {
		t.Fatal("unmetered bearer preview")
	}
	readBytes := int64(cosControlBytes + MaxOriginalBytes + 1)
	if _, err := pool.Exec(ctx, `INSERT INTO app.media_cos_daily_usage(owner_user_id,request_limit,byte_limit) VALUES($1,4,$3),($2,2,$4)`, owner, owner2, readBytes*2, readBytes-1); err != nil {
		t.Fatal(err)
	}
	complete := make(chan error, 16)
	for i := range 16 {
		go func(i int) { _, err := []*AssetService{a, b}[i%2].objects.Get(ctx, key); complete <- err }(i)
	}
	for range 16 {
		if <-complete == nil {
			t.Fatal("unknown response accepted")
		}
	}
	checkUsage := func(id string, req, size int64) {
		t.Helper()
		var r, n int64
		if err := pool.QueryRow(ctx, `SELECT reserved_requests,reserved_bytes FROM app.media_cos_daily_usage WHERE owner_user_id=$1`, id).Scan(&r, &n); err != nil || r != req || n != size {
			t.Fatalf("usage got %d/%d expected %d/%d: %v", r, n, req, size, err)
		}
	}
	if wire.calls.Load() != 2 {
		t.Fatal("exceeded request cap or refunded unknown", wire.calls.Load())
	}
	checkUsage(owner, 4, readBytes*2)
	if _, err := b.objects.Get(ctx, key2); err == nil || wire.calls.Load() != 2 {
		t.Fatal("independent owner byte cap bypassed")
	}
	checkUsage(owner2, 0, 0)
	if _, err := pool.Exec(ctx, `UPDATE app.media_cos_daily_usage SET usage_day=usage_day-1 WHERE owner_user_id=$1`, owner); err != nil {
		t.Fatal(err)
	}
	_, _ = b.objects.Get(ctx, key)
	checkUsage(owner, 2, readBytes)
	if _, err := pool.Exec(ctx, `UPDATE app.media_cos_daily_usage SET usage_day=usage_day+1 WHERE owner_user_id=$1`, owner); err != nil {
		t.Fatal(err)
	}
	_, _ = b.objects.Get(ctx, key)
	checkUsage(owner, 2, readBytes)
	if wire.calls.Load() != 3 {
		t.Fatal("future usage day reset")
	}
	// A successful write path includes version/ACL, PUT, denied probe and signed GET.
	writeBytes := int64(len(data)) + 3*cosControlBytes
	for _, cap := range [][2]int64{{3, writeBytes + readBytes}, {4, writeBytes + readBytes}, {5, writeBytes + readBytes - 1}} {
		if _, err := pool.Exec(ctx, `UPDATE app.media_cos_daily_usage SET request_limit=$2,byte_limit=$3 WHERE owner_user_id=$1`, owner2, cap[0], cap[1]); err != nil {
			t.Fatal(err)
		}
		if _, err := b.UploadOriginal(ctx, owner2, "", bytes.NewReader(data)); err == nil || wire.calls.Load() != 3 {
			t.Fatal("incomplete write budget created an orphan", cap, wire.calls.Load())
		}
		checkUsage(owner2, 0, 0)
	}
	if _, err := pool.Exec(ctx, `UPDATE app.media_cos_daily_usage SET request_limit=5,byte_limit=$2 WHERE owner_user_id=$1`, owner2, writeBytes+readBytes); err != nil {
		t.Fatal(err)
	}
	f := newCOSFixture(t)
	wire.send = f.RoundTrip
	if err := b.objects.Create(ctx, key2, "image/png", data); err == nil || wire.calls.Load() != 3 {
		t.Fatal("naked PUT escaped verified-write reservation")
	}
	// Two instances competing for exactly one verified write. One wins all
	// five requests; the second cannot use up the winner's readback capacity.
	for _, service := range []*AssetService{a, b} {
		go func(service *AssetService) {
			_, err := StoreVerifiedOriginal(ctx, service.objects, owner2, bytes.NewReader(data))
			complete <- err
		}(service)
	}
	passed := 0
	for range 2 {
		if <-complete == nil {
			passed++
		}
	}
	if passed != 1 {
		t.Fatal("verified write outcome", passed)
	}
	checkUsage(owner2, 5, writeBytes+readBytes)
	if wire.calls.Load() != 8 || f.puts != 1 {
		t.Fatal("dispatch amplification", wire.calls.Load(), f.puts)
	}
	if _, err := b.objects.Get(ctx, key2); err == nil || wire.calls.Load() != 8 {
		t.Fatal("spent reservation reused")
	}
}
