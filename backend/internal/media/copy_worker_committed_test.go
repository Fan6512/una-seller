package media

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"regexp"
	"sync"
	"testing"
	"time"

	"github.com/Fan6512/una-seller/backend/migrations"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const committedImageOwner = "3b1c0000-0000-4000-8000-0000000000f1"
const committedImageProfile = "test-copy-image-committed"

var imageTestDatabasePattern = regexp.MustCompile(`^una_seller_test_media_[0-9a-f]{16}$`)

// Only the existing CI loopback PG17 service is eligible. Fresh random
// databases isolate the global queue from the other packages' fixtures.
// Never drop/recreate a database; CI disposes of the entire service.
func imageTestConfig(t *testing.T) *pgxpool.Config {
	t.Helper()
	cfg, err := pgxpool.ParseConfig(os.Getenv("TEST_DATABASE_URL"))
	if err != nil || cfg.ConnConfig.Host != "127.0.0.1" || cfg.ConnConfig.Port != 5432 ||
		cfg.ConnConfig.Database != "una_seller_test" || len(cfg.ConnConfig.Fallbacks) != 0 {
		t.Fatal("committed media tests require dedicated CI loopback PostgreSQL")
	}
	return cfg
}

func newImageTestDatabase(t *testing.T, ctx context.Context, cfg *pgxpool.Config) string {
	t.Helper()
	var nonce [8]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		t.Fatal(err)
	}
	name := "una_seller_test_media_" + hex.EncodeToString(nonce[:])
	admin, err := pgx.ConnectConfig(ctx, cfg.ConnConfig.Copy())
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close(ctx)
	var version int
	if err := admin.QueryRow(ctx, "SELECT current_setting('server_version_num')::int").Scan(&version); err != nil || version/10000 != 17 {
		t.Fatalf("expected PG17: %d %v", version, err)
	}
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{name}.Sanitize()); err != nil {
		t.Fatal(err)
	}
	return name
}

func openImageTestDatabase(t *testing.T, ctx context.Context, cfg *pgxpool.Config, name string) *pgxpool.Pool {
	t.Helper()
	if !imageTestDatabasePattern.MatchString(name) {
		t.Fatal("invalid isolated media database name")
	}
	isolated := cfg.Copy()
	isolated.ConnConfig.Database = name
	db, err := pgxpool.NewWithConfig(ctx, isolated)
	if err != nil {
		t.Fatal(err)
	}
	return db
}

func seedCommittedImageProduct(t *testing.T, ctx context.Context, db *pgxpool.Pool, slots int) string {
	t.Helper()
	if err := migrations.Apply(ctx, db); err != nil {
		t.Fatal(err)
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, "INSERT INTO app.users(id) VALUES ($1::uuid)", committedImageOwner); err != nil {
		t.Fatal(err)
	}
	product := seedCopyImageProduct(t, ctx, tx, committedImageOwner)
	for i := 0; i < slots; i++ {
		seedCopyImageRef(t, ctx, tx, committedImageOwner, product, i)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	return product
}

// The storage double is synchronized only around its own map and counters;
// database claims, persistence and finalization run on independent sessions.
type lockedImageTestObjects struct {
	*assetTestObjects
	mu sync.Mutex
}

func (s *lockedImageTestObjects) Create(ctx context.Context, key, kind string, data []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.assetTestObjects.Create(ctx, key, kind, data)
}

func (s *lockedImageTestObjects) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.assetTestObjects.Get(ctx, key)
}

func imageTestObjects() *lockedImageTestObjects {
	return &lockedImageTestObjects{assetTestObjects: &assetTestObjects{testPrivateObjects: &testPrivateObjects{data: map[string][]byte{}}}}
}

func assertCommittedImages(t *testing.T, ctx context.Context, db *pgxpool.Pool, product string, ready, attempts int) {
	t.Helper()
	var count, verified, totalAttempts, assets int
	var blocked bool
	err := db.QueryRow(ctx, `SELECT count(*),count(*) FILTER (WHERE r.state='ready' AND r.copy_lease_token IS NULL
 AND r.copy_lease_until IS NULL AND r.copy_error_code='' AND a.id IS NOT NULL),COALESCE(sum(r.copy_attempts),0),
 (SELECT count(*) FROM app.media_assets WHERE owner_user_id=$1::uuid),
 (SELECT publication_blocked FROM app.meli_copy_tasks WHERE owner_user_id=$1::uuid AND product_id=$2::uuid)
 FROM app.media_refs r LEFT JOIN app.media_assets a ON a.id=r.asset_id AND a.owner_user_id=r.owner_user_id
 WHERE r.owner_user_id=$1::uuid AND r.own_product_id=$2::uuid`, committedImageOwner, product).Scan(&count, &verified, &totalAttempts, &assets, &blocked)
	if err != nil || count != ready || verified != ready || totalAttempts != attempts || assets != 1 || !blocked {
		t.Fatalf("committed image state: refs=%d verified=%d attempts=%d assets=%d blocked=%t err=%v", count, verified, totalAttempts, assets, blocked, err)
	}
}

func TestCopyImageWorkerIndependentClaims(t *testing.T) {
	if os.Getenv("TEST_MEDIA_WORKER_COMMITTED") != "1" {
		t.Skip("requires explicit committed-image CI fixture")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	cfg := imageTestConfig(t)
	db := openImageTestDatabase(t, ctx, cfg, newImageTestDatabase(t, ctx, cfg))
	defer db.Close()
	product := seedCommittedImageProduct(t, ctx, db, 1)
	a, err := db.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Release()
	b, err := db.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Release()
	if a.Conn().PgConn().PID() == b.Conn().PgConn().PID() {
		t.Fatal("claims must use independent PostgreSQL sessions")
	}
	objects := imageTestObjects()
	data := testStorePNG(t)
	workers := []*CopyImageWorker{
		{db: a, assets: newAssetService(a, committedImageProfile, objects)},
		{db: b, assets: newAssetService(b, committedImageProfile, objects)},
	}
	type result struct {
		index int
		claim copyImageClaim
		err   error
	}
	start := make(chan struct{})
	results := make(chan result, 2)
	for i, w := range workers {
		go func(i int, w *CopyImageWorker) {
			<-start
			c, err := w.claim(ctx)
			results <- result{i, c, err}
		}(i, w)
	}
	close(start)
	first, second := <-results, <-results
	if first.err != nil {
		first, second = second, first
	}
	if first.err != nil || !errors.Is(second.err, pgx.ErrNoRows) || first.claim.product != product || first.claim.owner != committedImageOwner ||
		first.claim.position != 0 || first.claim.attempts != 1 || first.claim.lease == "" || first.claim.closed {
		t.Fatalf("exactly one committed claim required: %+v %+v", first, second)
	}
	if _, err := workers[second.index].claim(ctx); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("live committed lease reclaimed: %v", err)
	}
	if _, err := db.Exec(ctx, "UPDATE app.media_refs SET copy_lease_until=clock_timestamp()-interval '1 second' WHERE own_product_id=$1::uuid AND position=0", product); err != nil {
		t.Fatal(err)
	}
	current, err := workers[second.index].claim(ctx)
	if err != nil || current.product != product || current.attempts != 2 || current.lease == first.claim.lease {
		t.Fatalf("expired lease not reclaimed: %+v %v", current, err)
	}
	asset, err := workers[second.index].assets.SaveOriginal(ctx, committedImageOwner, bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if err := workers[first.index].finish(ctx, first.claim, &asset, "", false); err == nil {
		t.Fatal("stale session attached an original")
	}
	if err := workers[second.index].finish(ctx, current, &asset, "", false); err != nil {
		t.Fatal(err)
	}
	assertCommittedImages(t, ctx, db, product, 1, 2)

	// Both sessions now execute real steps on distinct committed slots.
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	seedCopyImageRef(t, ctx, tx, committedImageOwner, product, 1)
	seedCopyImageRef(t, ctx, tx, committedImageOwner, product, 2)
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	entered := make(chan string, 2)
	release := make(chan struct{})
	done := make(chan error, 2)
	for _, w := range workers {
		w.download = func(ctx context.Context, raw string) ([]byte, error) {
			entered <- raw
			select {
			case <-release:
				return data, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		go func(w *CopyImageWorker) {
			worked, err := w.step(ctx)
			if !worked && err == nil {
				err = errors.New("expected a distinct claimed slot")
			}
			done <- err
		}(w)
	}
	seen := map[string]bool{}
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	var barrierErr error
	for i := 0; i < 2; i++ {
		select {
		case source := <-entered:
			seen[source] = true
		case <-timer.C:
			barrierErr = errors.New("both independent workers did not enter download")
		case <-ctx.Done():
			barrierErr = ctx.Err()
		}
		if barrierErr != nil {
			break
		}
	}
	var held int
	if barrierErr == nil {
		barrierErr = db.QueryRow(ctx, `SELECT count(*) FROM app.media_refs WHERE own_product_id=$1::uuid
 AND state='pending' AND copy_attempts=1 AND copy_lease_until>clock_timestamp()`, product).Scan(&held)
	}
	close(release)
	err1, err2 := <-done, <-done
	if barrierErr != nil || held != 2 || len(seen) != 2 || err1 != nil || err2 != nil {
		t.Fatalf("distinct concurrent steps: held=%d sources=%d errors=%v %v %v", held, len(seen), barrierErr, err1, err2)
	}
	assertCommittedImages(t, ctx, db, product, 3, 4)
	if _, err := workers[0].claim(ctx); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("ready slot reclaimed: %v", err)
	}
	t.Log("PASS: independent PostgreSQL sessions, single winner, committed lease fencing, two concurrent distinct downloads, one verified asset")
}

type imageRestartProof struct {
	Database string
	Started  time.Time
	Digest   [32]byte
}

func snapshotImageRestart(t *testing.T, ctx context.Context, db *pgxpool.Pool, name string) imageRestartProof {
	t.Helper()
	var raw []byte
	var started time.Time
	if err := db.QueryRow(ctx, `SELECT pg_postmaster_start_time(),jsonb_build_object(
 'tasks',(SELECT jsonb_agg(to_jsonb(t) ORDER BY t.id) FROM app.meli_copy_tasks t),
 'products',(SELECT jsonb_agg(to_jsonb(p) ORDER BY p.id) FROM app.own_products p),
 'refs',(SELECT jsonb_agg(to_jsonb(r) ORDER BY r.own_product_id,r.variant_key,r.position) FROM app.media_refs r),
 'assets',(SELECT jsonb_agg(to_jsonb(a) ORDER BY a.id) FROM app.media_assets a))`).Scan(&started, &raw); err != nil {
		t.Fatal(err)
	}
	return imageRestartProof{Database: name, Started: started, Digest: sha256.Sum256(raw)}
}

// The existing workflow actually stops/starts the same PG17 service.
// Source and storage bytes are synthetic; this proves database/worker
// recovery, not a storage-server restart (covered separately by S3 tests).
func TestCopyImageWorkerPostgresRestart(t *testing.T) {
	phase := os.Getenv("TEST_RESTART_PHASE")
	if phase == "" {
		t.Skip("requires actual PostgreSQL restart phases")
	}
	if phase != "before" && phase != "down" && phase != "after" {
		t.Fatal("invalid media restart phase")
	}
	evidence := os.Getenv("TEST_MEDIA_RESTART_EVIDENCE")
	if evidence == "" {
		t.Fatal("media restart evidence path missing")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	cfg := imageTestConfig(t)
	var proof imageRestartProof
	if phase == "before" {
		proof.Database = newImageTestDatabase(t, ctx, cfg)
	} else {
		raw, err := os.ReadFile(evidence)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, &proof); err != nil || proof.Started.IsZero() || proof.Digest == ([32]byte{}) {
			t.Fatal("invalid media restart evidence")
		}
	}
	db := openImageTestDatabase(t, ctx, cfg, proof.Database)
	defer db.Close()
	objects := imageTestObjects()
	data := testStorePNG(t)
	w := &CopyImageWorker{db: db, assets: newAssetService(db, committedImageProfile, objects)}
	calls := 0
	w.download = func(context.Context, string) ([]byte, error) {
		calls++
		return data, nil
	}
	if phase == "down" {
		offline, stop := context.WithTimeout(ctx, 3*time.Second)
		defer stop()
		if err := db.Ping(offline); err == nil {
			t.Fatal("media PostgreSQL still reachable")
		}
		offlineClaim, stopClaim := context.WithTimeout(ctx, 3*time.Second)
		defer stopClaim()
		if worked, err := w.step(offlineClaim); worked || err == nil || errors.Is(err, pgx.ErrNoRows) || calls != 0 {
			t.Fatalf("offline worker did not fail closed: %t %v calls=%d", worked, err, calls)
		}
		t.Log("PASS: image worker fails closed without downloading during actual PostgreSQL stop")
		return
	}
	step := func() {
		t.Helper()
		if worked, err := w.step(ctx); !worked || err != nil {
			t.Fatalf("image step: %t %v", worked, err)
		}
	}
	if phase == "before" {
		product := seedCommittedImageProduct(t, ctx, db, 3)
		step()
		w.download = func(context.Context, string) ([]byte, error) { return nil, errCopyImageDownload }
		step()
		held, err := w.claim(ctx)
		if err != nil || held.position != 2 || held.attempts != 1 || held.lease == "" {
			t.Fatalf("held image fixture: %+v %v", held, err)
		}
		var correct int
		if err := db.QueryRow(ctx, `SELECT count(*) FROM app.media_refs WHERE own_product_id=$1::uuid AND (
 (position=0 AND state='ready' AND asset_id IS NOT NULL AND copy_lease_token IS NULL)
 OR (position=1 AND state='pending' AND copy_error_code='download_retry' AND copy_next_due_at>clock_timestamp() AND copy_lease_token IS NULL)
 OR (position=2 AND state='pending' AND copy_lease_until>clock_timestamp()))
 AND copy_attempts=1`, product).Scan(&correct); err != nil || correct != 3 {
			t.Fatalf("invalid before-phase slots: %d %v", correct, err)
		}
		// Extend only synthetic due/lease deadlines so runner delays cannot
		// expire them before the after-phase exclusion check.
		if _, err := db.Exec(ctx, `UPDATE app.media_refs SET
 copy_next_due_at=CASE WHEN position=1 THEN clock_timestamp()+interval '10 minutes' ELSE copy_next_due_at END,
 copy_lease_until=CASE WHEN position=2 THEN clock_timestamp()+interval '10 minutes' ELSE copy_lease_until END
 WHERE own_product_id=$1::uuid AND position IN (1,2)`, product); err != nil {
			t.Fatal(err)
		}
		proof = snapshotImageRestart(t, ctx, db, proof.Database)
		raw, err := json.Marshal(proof)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(evidence, raw, 0600); err != nil {
			t.Fatal(err)
		}
		t.Log("PASS: image ready asset, retry cooldown and held lease committed before stop")
		return
	}

	after := snapshotImageRestart(t, ctx, db, proof.Database)
	if !after.Started.After(proof.Started) || after.Digest != proof.Digest {
		t.Fatal("new PostgreSQL postmaster or exact image snapshot not verified")
	}
	t.Log("PASS: new PostgreSQL postmaster and exact image task/product/ref/asset snapshot")
	var product, asset, key string
	if err := db.QueryRow(ctx, `SELECT r.own_product_id::text,a.id::text,a.object_key FROM app.media_refs r
 JOIN app.media_assets a ON a.id=r.asset_id AND a.owner_user_id=r.owner_user_id
 WHERE r.owner_user_id=$1::uuid AND r.position=0 AND r.state='ready'`, committedImageOwner).Scan(&product, &asset, &key); err != nil {
		t.Fatal(err)
	}
	// Reconstruct the known synthetic storage fixture independently of DB.
	objects.data[key] = bytes.Clone(data)
	var old copyImageClaim
	old.owner, old.product, old.position = committedImageOwner, product, 2
	if err := db.QueryRow(ctx, `SELECT variant_key,source_url,copy_lease_token::text,copy_attempts FROM app.media_refs
 WHERE own_product_id=$1::uuid AND position=2`, product).Scan(&old.variant, &old.source, &old.lease, &old.attempts); err != nil {
		t.Fatal(err)
	}
	if worked, err := w.step(ctx); worked || err != nil || calls != 0 {
		t.Fatalf("live lease/cooldown not respected after restart: %t %v calls=%d", worked, err, calls)
	}
	if _, err := db.Exec(ctx, `UPDATE app.media_refs SET copy_lease_until=clock_timestamp()-interval '1 second'
 WHERE own_product_id=$1::uuid AND position=2`, product); err != nil {
		t.Fatal(err)
	}
	staleRejected := false
	w.download = func(ctx context.Context, raw string) ([]byte, error) {
		calls++
		if raw != old.source {
			return nil, errors.New("wrong slot reclaimed")
		}
		staleRejected = w.finish(ctx, old, &asset, "", false) != nil
		return data, nil
	}
	step()
	if !staleRejected || calls != 1 {
		t.Fatal("stale lease not fenced after restart")
	}
	if _, err := db.Exec(ctx, `UPDATE app.media_refs SET copy_next_due_at=clock_timestamp()-interval '1 second'
 WHERE own_product_id=$1::uuid AND position=1`, product); err != nil {
		t.Fatal(err)
	}
	w.download = func(context.Context, string) ([]byte, error) {
		calls++
		return data, nil
	}
	step()
	assertCommittedImages(t, ctx, db, product, 3, 5)
	if worked, err := w.step(ctx); worked || err != nil || calls != 2 {
		t.Fatalf("completed slots reclaimed after restart: %t %v calls=%d", worked, err, calls)
	}
	t.Log("PASS: persisted cooldown/live lease, expired lease reclaim, stale fencing, two resumed downloads, one asset, publication blocked")
}
