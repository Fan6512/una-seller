package migrations

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestMigrationApplySerializesAndReleasesLock(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		if os.Getenv("CI") != "" {
			t.Fatal("TEST_DATABASE_URL missing in CI")
		}
		t.Skip("requires disposable PostgreSQL")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	db, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	held, err := db.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := held.Exec(ctx, "SELECT pg_advisory_lock($1::bigint)", migrationLockKey); err != nil {
		held.Release()
		t.Fatal(err)
	}
	waitCtx, stop := context.WithTimeout(ctx, 300*time.Millisecond)
	err = Apply(waitCtx, db)
	stop()
	var unlocked bool
	unlockErr := held.QueryRow(ctx, "SELECT pg_advisory_unlock($1::bigint)", migrationLockKey).Scan(&unlocked)
	held.Release()
	if unlockErr != nil || !unlocked {
		t.Fatalf("test lock release failed: %v", unlockErr)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("concurrent migration did not wait for lock: %v", err)
	}

	// Separate pools emulate independent runners, rather than relying on
	// a local mutex. Both complete, and a third repeat must also succeed.
	other, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	start := make(chan struct{})
	results := make(chan error, 2)
	for _, pool := range []*pgxpool.Pool{db, other} {
		go func(pool *pgxpool.Pool) {
			<-start
			results <- Apply(ctx, pool)
		}(pool)
	}
	close(start)
	for i := 0; i < 2; i++ {
		if err := <-results; err != nil {
			t.Fatalf("concurrent migration failed: %v", err)
		}
	}
	if err := Apply(ctx, db); err != nil {
		t.Fatalf("repeat after concurrent apply failed: %v", err)
	}
}
